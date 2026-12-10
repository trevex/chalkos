package fleet

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// schemaFiles are the JSON Schemas of the kinds, which docgen documents as well.
//
//go:embed schemas/*.json
var schemaFiles embed.FS

// schemas compiles schemaFiles once.
var schemas = sync.OnceValues(func() (*schema.Schemas, error) {
	entries, err := schemaFiles.ReadDir("schemas")
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, e := range entries {
		data, err := schemaFiles.ReadFile(path.Join("schemas", e.Name()))
		if err != nil {
			return nil, err
		}
		files[e.Name()] = data
	}
	return schema.LoadFiles(files)
})

// Load reads cluster files: the file at path, whose documents are separated by ---, or the
// *.yaml and *.yml files of the folder at path, not recursively. A file may start with the guard.
// It checks them as Read does, with paths and globs relative to the file that names them, and
// reads the config files that files names from the file system. Each node's documents pass
// through opts.Filters in order.
func Load(ctx context.Context, path string, opts Options) (*Documents, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	files, dir, err := documentFiles(abs)
	if err != nil {
		return nil, err
	}
	s := newDocuments(ctx, opts)
	s.Path, s.dir, s.files, s.fs = abs, dir, files, fileSource{dir: dir}
	s.display[abs] = path
	var docs []Located
	for _, f := range files {
		s.display[f] = displayPath(path, abs, f)
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		data, _, err = StripGuard(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.display[f], err)
		}
		parsed, err := config.Parse(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.display[f], err)
		}
		for _, d := range parsed {
			docs = append(docs, Located{From: f, Doc: d})
		}
	}
	if err := s.build(docs); err != nil {
		return nil, err
	}
	return s, nil
}

// Located is a cluster document and the name of what holds it: a file's path for chalkctl, an
// object such as "MachinePool/prod-workers" for the controller.
type Located struct {
	From string
	Doc  config.Document
}

// Options are how Load and Read read what the documents name.
type Options struct {
	// Filters take each node's documents, in order.
	Filters []Filter
	// Endpoints are documents every node of every cluster gets first, such as those of the
	// chalkos controller's Endpoint objects.
	Endpoints []config.Document
	// Registry is who reads images in registries. It is called once, at the first read, so a
	// caller may load its credentials then. nil reads with the default keychain, the system's
	// roots and no client certificate.
	Registry func() (ociimage.Reader, error)
	// Sources, when set, gives the sources of each image read in a registry, in place of the
	// Mirror and Registry documents and Registry: for a tool on the operator's machine, such as
	// chalklab, that reads images as its own flags say rather than as the cluster's nodes pull them.
	Sources func(ref string) ([]ociimage.Source, error)
}

// Read checks cluster documents together, as Load does for files: unique names, references that
// exist, images each pool's Cluster defines, and no document that only the chalkos controller
// reads or that belongs in a node's config. It reads the documents as chalkctl does, so it refuses
// the fields only the controller reads: the controller strips them before it calls Read. It also
// refuses what only the file system holds: config files, an image of a directory and a secrets
// file. MachineConfigs come among the documents. Messages name each document by what holds it.
// Reads of images in registries run under ctx.
func Read(ctx context.Context, docs []Located, opts Options) (*Documents, error) {
	for _, l := range docs {
		if err := filesOnly(l.Doc); err != nil {
			return nil, fmt.Errorf("%s: %w", l.From, err)
		}
	}
	s := newDocuments(ctx, opts)
	if err := s.build(docs); err != nil {
		return nil, err
	}
	return s, nil
}

// filesOnly refuses what a document can name only on the file system: config files, an image of
// a directory and a secrets file.
func filesOnly(d config.Document) error {
	spec, _ := d.Object["spec"].(map[string]any)
	if _, ok := spec["files"]; ok {
		return fmt.Errorf("%s %s: spec.files names config files, which chalkctl reads; the chalkos controller reads the MachineConfigs that configs names", d.Kind, d.Name)
	}
	machines, _ := spec["machines"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(machines)) {
		if m, _ := machines[name].(map[string]any); m["files"] != nil {
			return fmt.Errorf("%s %s: spec.machines.%s.files names config files, which chalkctl reads; the chalkos controller reads the MachineConfigs that configs names", d.Kind, d.Name, name)
		}
	}
	if d.Kind != KindCluster {
		return nil
	}
	images, _ := spec["images"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(images)) {
		im, _ := images[name].(map[string]any)
		src, _ := im["source"].(map[string]any)
		if _, ok := src["directory"]; ok {
			return fmt.Errorf("%s %s: the image %s names a directory as its source; the chalkos controller reads images from registries, so name its oci reference", d.Kind, d.Name, name)
		}
	}
	secrets, _ := spec["secrets"].(map[string]any)
	if _, ok := secrets["file"]; ok {
		return fmt.Errorf("%s %s: spec.secrets.file names a file; the chalkos controller reads secrets from secretRef", d.Kind, d.Name)
	}
	return nil
}

// newDocuments are empty documents that read as opts say.
func newDocuments(ctx context.Context, opts Options) *Documents {
	registry := opts.Registry
	if registry == nil {
		registry = func() (ociimage.Reader, error) { return ociimage.Reader{Keychain: authn.DefaultKeychain}, nil }
	}
	return &Documents{
		filters: opts.Filters, endpoints: opts.Endpoints, registry: sync.OnceValues(registry), sourcesOf: opts.Sources, ctx: ctx,
		parsed: map[string][]config.Document{}, display: map[string]string{}, configs: map[string]*MachineConfig{},
	}
}

// documentFiles are the files of path: the file itself, or the *.yaml and *.yml files of a folder
// in name order, not those of its subfolders, which hold the config files Clusters name. The
// folder is what paths in messages are relative to.
func documentFiles(path string) (files []string, dir string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return []string{path}, filepath.Dir(path), nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, "", err
	}
	for _, e := range entries {
		if ext := filepath.Ext(e.Name()); ext != ".yaml" && ext != ".yml" {
			continue
		}
		f := filepath.Join(path, e.Name())
		// A file that cannot be inspected, such as a link whose target is gone, stays for the read
		// to report.
		if info, err := os.Stat(f); err == nil && info.IsDir() {
			continue
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		return nil, "", fmt.Errorf("%s holds no *.yaml or *.yml file of cluster files", path)
	}
	return files, path, nil
}

// displayPath names a file of the documents in messages: as given, joined to the directory given.
func displayPath(given, abs, file string) string {
	if file == abs {
		return given
	}
	return filepath.Join(given, filepath.Base(file))
}

// build checks the documents and fills them.
func (s *Documents) build(docs []Located) error {
	sch, err := schemas()
	if err != nil {
		return err
	}
	var (
		clusters = map[string]*Cluster{}
		pools    = map[string]*Pool{}
		order    []*Pool
		// listed is the pool of each machine.
		listed = map[string]*Pool{}
		// standalone are the Machine documents, merged into their pools once every pool is read.
		standalone []Located
	)
	for _, l := range docs {
		in := func(err error) error { return fmt.Errorf("%s: %w", s.Display(l.From), err) }
		if err := refuse(l.Doc); err != nil {
			return in(err)
		}
		if err := oneSource(l.Doc); err != nil {
			return in(err)
		}
		if err := sch.Validate(l.Doc.Object); err != nil {
			return in(err)
		}
		switch l.Doc.Kind {
		case KindCluster:
			var d Document[ClusterSpec]
			if err := decode(l.Doc, &d); err != nil {
				return in(err)
			}
			if other, ok := clusters[d.Metadata.Name]; ok {
				return fmt.Errorf("Cluster %s is declared twice: %s and %s", d.Metadata.Name, s.Display(other.Path), s.Display(l.From))
			}
			if err := checkRollout(d.Spec.Rollout); err != nil {
				return in(fmt.Errorf("Cluster %s: %w", d.Metadata.Name, err))
			}
			if err := s.cluster(l.From, &d.Spec); err != nil {
				return in(fmt.Errorf("Cluster %s: %w", d.Metadata.Name, err))
			}
			clusters[d.Metadata.Name] = &Cluster{name: d.Metadata.Name, Path: l.From, Spec: d.Spec, docs: s}
		case KindMachinePool:
			var d Document[PoolSpec]
			if err := decode(l.Doc, &d); err != nil {
				return in(err)
			}
			name := d.Metadata.Name
			if other, ok := pools[name]; ok {
				return fmt.Errorf("MachinePool %s is declared twice: %s and %s", name, s.Display(other.Path), s.Display(l.From))
			}
			if err := checkRollout(d.Spec.Rollout); err != nil {
				return in(fmt.Errorf("MachinePool %s: %w", name, err))
			}
			d.Spec.Files = s.resolve(l.From, d.Spec.Files)
			// The template and the facts are read from the document as parsed, whose numbers are
			// exact.
			spec, _ := l.Doc.Object["spec"].(map[string]any)
			listedRaw, _ := spec["machines"].(map[string]any)
			machines := map[string]Machine{}
			for _, n := range slices.Sorted(maps.Keys(d.Spec.Machines)) {
				if other, ok := listed[n]; ok {
					return in(fmt.Errorf("MachinePool %s: %s is listed in MachinePool %s too (%s); a machine belongs to one pool", name, n, other.Name, s.Display(other.Path)))
				}
				m := d.Spec.Machines[n]
				m.Files = s.resolve(l.From, m.Files)
				raw, _ := listedRaw[n].(map[string]any)
				m.Facts = facts(raw["facts"])
				machines[n] = m
			}
			d.Spec.Machines = machines
			p := &Pool{Name: name, Path: l.From, Spec: d.Spec, declared: map[string]string{}}
			if raw, ok := spec["nodeTemplate"].([]any); ok {
				if p.template, err = compileTemplate(fmt.Sprintf("%s %s", KindMachinePool, name), raw); err != nil {
					return in(err)
				}
			}
			for n := range machines {
				listed[n] = p
			}
			pools[name] = p
			order = append(order, p)
		case KindMachine:
			standalone = append(standalone, l)
		case KindMachineConfig:
			mc, err := s.machineConfig(l)
			if err != nil {
				return in(err)
			}
			if other, ok := s.configs[mc.Name]; ok {
				return fmt.Errorf("MachineConfig %s is declared twice: %s and %s", mc.Name, s.Display(other.Path), s.Display(l.From))
			}
			s.configs[mc.Name] = mc
		}
	}
	for _, p := range order {
		in := func(err error) error {
			return fmt.Errorf("%s: MachinePool %s: %w", s.Display(p.Path), p.Name, err)
		}
		c, ok := clusters[p.Spec.ClusterRef.Name]
		if !ok {
			return in(fmt.Errorf("clusterRef names the cluster %s, which the documents do not declare", p.Spec.ClusterRef.Name))
		}
		if _, ok := c.Spec.Images[p.Spec.ImageName]; !ok {
			return in(fmt.Errorf("imageName names %s, which the images of Cluster %s do not define", p.Spec.ImageName, c.Name()))
		}
		c.Pools = append(c.Pools, p)
	}
	for _, l := range standalone {
		var d Document[MachineSpec]
		if err := decode(l.Doc, &d); err != nil {
			return fmt.Errorf("%s: %w", s.Display(l.From), err)
		}
		name := d.Metadata.Name
		in := func(err error) error { return fmt.Errorf("%s: Machine %s: %w", s.Display(l.From), name, err) }
		p, ok := pools[d.Spec.PoolRef.Name]
		if !ok {
			return in(fmt.Errorf("poolRef names the pool %s, which the documents do not declare", d.Spec.PoolRef.Name))
		}
		if _, ok := clusters[d.Spec.ClusterRef.Name]; !ok {
			return in(fmt.Errorf("clusterRef names the cluster %s, which the documents do not declare", d.Spec.ClusterRef.Name))
		}
		if d.Spec.ClusterRef.Name != p.Spec.ClusterRef.Name {
			return in(fmt.Errorf("clusterRef names the cluster %s, but its pool %s is of cluster %s", d.Spec.ClusterRef.Name, p.Name, p.Spec.ClusterRef.Name))
		}
		if other, ok := listed[name]; ok {
			return in(fmt.Errorf("%s is declared twice: here and in %s", name, s.Display(cmp.Or(other.declared[name], other.Path))))
		}
		m := d.Spec.Machine
		m.Files = s.resolve(l.From, m.Files)
		spec, _ := l.Doc.Object["spec"].(map[string]any)
		m.Facts = facts(spec["facts"])
		p.Spec.Machines[name] = m
		p.declared[name] = l.From
		listed[name] = p
	}
	for _, c := range clusters {
		slices.SortFunc(c.Pools, func(a, b *Pool) int { return strings.Compare(a.Name, b.Name) })
	}
	if err := s.checkConfigs(clusters); err != nil {
		return err
	}
	s.clusters = clusters
	return nil
}

// machineConfig reads a MachineConfig document: its documents, none of them a cluster document.
func (s *Documents) machineConfig(l Located) (*MachineConfig, error) {
	var d Document[MachineConfigSpec]
	if err := decode(l.Doc, &d); err != nil {
		return nil, err
	}
	mc := &MachineConfig{Name: d.Metadata.Name, Path: l.From, label: l.From}
	if s.Path != "" {
		mc.label = fmt.Sprintf("%s %s (%s)", KindMachineConfig, mc.Name, s.Display(l.From))
	}
	// The documents are read from the document as parsed, whose numbers are exact.
	spec, _ := l.Doc.Object["spec"].(map[string]any)
	items, _ := spec["documents"].([]any)
	for i, item := range items {
		obj, _ := item.(map[string]any)
		doc := config.FromObject(schema.DeepCopy(obj).(map[string]any))
		if group, _, _ := strings.Cut(doc.APIVersion, "/"); group == apiGroup {
			return nil, fmt.Errorf("%s %s: documents[%d] is a %s, a cluster document; declare it at the top level", KindMachineConfig, mc.Name, i, doc.Kind)
		}
		mc.Documents = append(mc.Documents, doc)
	}
	return mc, nil
}

// checkConfigs checks that the configs of every Cluster, pool and machine name MachineConfigs of
// the documents.
func (s *Documents) checkConfigs(clusters map[string]*Cluster) error {
	missing := "which the cluster files do not declare"
	if s.Path == "" {
		missing = "which does not exist"
	}
	check := func(where string, field string, refs []Ref) error {
		for i, r := range refs {
			if _, ok := s.configs[r.Name]; !ok {
				return fmt.Errorf("%s: %s[%d] names the MachineConfig %s, %s", where, field, i, r.Name, missing)
			}
		}
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(clusters)) {
		c := clusters[name]
		if err := check(fmt.Sprintf("%s: %s %s", s.Display(c.Path), KindCluster, name), "configs", c.Spec.Configs); err != nil {
			return err
		}
		for _, p := range c.Pools {
			if err := check(fmt.Sprintf("%s: %s %s", s.Display(p.Path), KindMachinePool, p.Name), "configs", p.Spec.Configs); err != nil {
				return err
			}
			for _, n := range slices.Sorted(maps.Keys(p.Spec.Machines)) {
				where, field := fmt.Sprintf("%s: %s %s", s.Display(p.Path), KindMachinePool, p.Name), "machines."+n+".configs"
				if file, ok := p.declared[n]; ok {
					where, field = fmt.Sprintf("%s: %s %s", s.Display(file), KindMachine, n), "configs"
				}
				if err := check(where, field, p.Spec.Machines[n].Configs); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// cluster checks a Cluster's images and makes its paths absolute: its files as the file system
// resolves them, its images' directories, its secrets file and its bootstrap clients' files against
// the directory of from.
func (s *Documents) cluster(from string, spec *ClusterSpec) error {
	dir := filepath.Dir(from)
	images := map[string]Image{}
	// Sorted, so that of several bad references the first error is always the same.
	for _, name := range slices.Sorted(maps.Keys(spec.Images)) {
		src := spec.Images[name].Source
		if src.OCI != "" {
			if _, err := ociimage.ParseReference(src.OCI); err != nil {
				return fmt.Errorf("the image %s: %w", name, err)
			}
		}
		images[name] = Image{Source: ImageSource{Directory: absolute(dir, src.Directory), OCI: src.OCI}}
	}
	spec.Images = images
	spec.Files = s.resolve(from, spec.Files)
	if sec := spec.Secrets; sec != nil && sec.File != nil {
		sec.File.Path = absolute(dir, sec.File.Path)
	}
	for _, b := range spec.BootstrapClients {
		if b.File != nil {
			b.File.Path = absolute(dir, b.File.Path)
		}
	}
	return nil
}

// facts are a machine's facts as parsed, for its pool's nodeTemplate: each integer an int64 and
// each other number a float64, so that CEL reads 2 as an integer; nil without facts.
func facts(raw any) map[string]any {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	return schema.MapJSON(m, func(x any) any {
		n, ok := x.(json.Number)
		if !ok {
			return x
		}
		if i, err := strconv.ParseInt(string(config.Integral(n).(json.Number)), 10, 64); err == nil {
			return i
		}
		f, _ := n.Float64()
		return f
	}).(map[string]any)
}

// decode reads a document into d.
func decode(doc config.Document, d any) error {
	raw, err := json.Marshal(doc.Object)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, d)
}

// checkRollout refuses a trial that is no duration and a run that would go on after a failure.
func checkRollout(r *Rollout) error {
	if r == nil {
		return nil
	}
	if r.Trial != "" {
		if _, err := time.ParseDuration(r.Trial); err != nil {
			return fmt.Errorf("rollout.trial %q is no duration, such as 10m", r.Trial)
		}
	}
	if r.StopOnFailure != nil && !*r.StopOnFailure {
		return fmt.Errorf("rollout.stopOnFailure: chalkctl stops a run at its first failure, so false is refused")
	}
	return nil
}

// refuse refuses a document chalkctl does not read: one of another API, which is no cluster
// document, a kind that is gone, or a kind or a field that only the chalkos controller reads.
func refuse(d config.Document) error {
	const read = "chalkctl reads Cluster, MachinePool, Machine and MachineConfig documents"
	switch {
	case d.APIVersion != APIVersion && strings.HasPrefix(d.APIVersion, apiGroup+"/"):
		return fmt.Errorf("%s of %s: chalkctl reads %s", d, d.APIVersion, APIVersion)
	case d.APIVersion != APIVersion:
		return fmt.Errorf("%s of %s is a config document; reference it from files", d, d.APIVersion)
	case slices.Contains(controllerKinds, d.Kind):
		return fmt.Errorf("%s is read by the chalkos controller; %s", d, read)
	case d.Kind == "Fleet":
		return fmt.Errorf("%s %s: the Fleet kind is gone; move spec.images and spec.secrets onto each Cluster and name shared files in each Cluster's spec.files", d.Kind, d.Name)
	}
	spec, _ := d.Object["spec"].(map[string]any)
	for _, field := range []string{"paused", "management"} {
		if _, ok := spec[field]; ok {
			return fmt.Errorf("%s %s: spec.%s is read by the chalkos controller; chalkctl refuses it", d.Kind, d.Name, field)
		}
	}
	if _, ok := spec["dependsOn"]; ok && d.Kind == KindCluster {
		return fmt.Errorf("%s %s: spec.dependsOn is gone: chalkctl runs each command on one cluster; run the clusters' commands in the order they need", d.Kind, d.Name)
	}
	if err := machineConfigRefs(d, "spec.", spec); err != nil {
		return err
	}
	machines, _ := spec["machines"].(map[string]any)
	for _, n := range slices.Sorted(maps.Keys(machines)) {
		if m, ok := machines[n].(map[string]any); ok {
			if err := machineConfigRefs(d, "spec.machines."+n+".", m); err != nil {
				return err
			}
		}
	}
	return nil
}

// machineConfigRefs refuses a files entry of m that names a MachineConfig, as the chalkos
// controller's objects did before configs.
func machineConfigRefs(d config.Document, prefix string, m map[string]any) error {
	files, _ := m["files"].([]any)
	for i, f := range files {
		entry, _ := f.(map[string]any)
		ref, _ := entry["machineConfigRef"].(map[string]any)
		if entry != nil && entry["machineConfigRef"] != nil {
			name, _ := ref["name"].(string)
			return fmt.Errorf("%s %s: %sfiles[%d] names a MachineConfig; name it in configs: [{name: %s}]", d.Kind, d.Name, prefix, i, name)
		}
	}
	return nil
}

// oneSource refuses an image of a Cluster that names both a directory and an OCI reference as its
// source. The schema's oneOf would refuse it too, but in its own words.
func oneSource(d config.Document) error {
	if d.Kind != KindCluster {
		return nil
	}
	spec, _ := d.Object["spec"].(map[string]any)
	images, _ := spec["images"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(images)) {
		im, _ := images[name].(map[string]any)
		src, _ := im["source"].(map[string]any)
		_, dir := src["directory"]
		_, oci := src["oci"]
		if dir && oci {
			return fmt.Errorf("the image %s names both directory and oci as its source; name exactly one", name)
		}
	}
	return nil
}

// absolute resolves a path of the cluster files against the directory of the file that names
// it; empty stays empty.
func absolute(dir, p string) string {
	switch {
	case p == "":
		return ""
	case filepath.IsAbs(p):
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

// resolve gives paths and globs as the file system resolves them from the document that holds
// them.
func (s *Documents) resolve(from string, patterns []string) []string {
	var out []string
	for _, p := range patterns {
		out = append(out, s.fs.Resolve(from, p))
	}
	return out
}

// escapeGlob escapes the characters filepath.Match reads as a pattern's.
func escapeGlob(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`*?[\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
