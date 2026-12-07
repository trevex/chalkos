package fleet

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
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

// Load reads fleet documents: the file at path, whose documents are separated by ---, or every
// *.yaml file of the directory at path, not recursively. It builds them as Build does, with paths
// and globs relative to the file that names them. Each node's documents pass through the filters in
// order.
func Load(ctx context.Context, path string, filters ...Filter) (*Set, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	files, dir, err := fleetFiles(abs)
	if err != nil {
		return nil, err
	}
	s := newSet(ctx, Options{Filters: filters, Source: fileSource{dir: dir}})
	s.Path, s.dir = abs, dir
	s.display[abs] = path
	var docs []Located
	for _, f := range files {
		s.display[f] = displayPath(path, abs, f)
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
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

// Located is a fleet document and the name of what holds it: a file's path for chalkctl, an
// object such as "MachinePool/prod-workers" for the controller.
type Located struct {
	From string
	Doc  config.Document
}

// Options are how Build reads what the documents name.
type Options struct {
	// Filters take each node's documents, in order.
	Filters []Filter
	// Source reads the config files the documents name.
	Source Source
	// Keychain gives the credentials for images in registries; nil is authn.DefaultKeychain.
	Keychain authn.Keychain
}

// Build checks fleet documents as a set and fills it, as Load does for files: one Fleet, unique
// names, references that exist, no dependsOn cycle, images the Fleet defines, and no document that
// only the chalkos controller reads or that belongs in a node's files. It reads the documents as
// chalkctl does, so it refuses machineConfigRef entries and the fields only the controller reads:
// the controller turns each machineConfigRef into a name its Source reads and strips those fields
// before it calls Build. It refuses an image of a directory and a secrets file too, which only
// the file system holds. Messages name each document by what holds it. Reads of images in
// registries run under ctx.
func Build(ctx context.Context, docs []Located, opts Options) (*Set, error) {
	if opts.Source == nil {
		return nil, errors.New("fleet.Build needs a Source of the config files the documents name")
	}
	for _, l := range docs {
		if err := filesOnly(l.Doc); err != nil {
			return nil, fmt.Errorf("%s: %w", l.From, err)
		}
	}
	s := newSet(ctx, opts)
	if err := s.build(docs); err != nil {
		return nil, err
	}
	return s, nil
}

// filesOnly refuses what a Fleet can name only on the file system: an image of a directory and a
// secrets file.
func filesOnly(d config.Document) error {
	if d.Kind != KindFleet {
		return nil
	}
	spec, _ := d.Object["spec"].(map[string]any)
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

// newSet is an empty set that reads as opts say.
func newSet(ctx context.Context, opts Options) *Set {
	return &Set{
		filters: opts.Filters, source: opts.Source, keychain: opts.Keychain, ctx: ctx,
		parsed: map[string][]config.Document{}, display: map[string]string{},
	}
}

// fleetFiles are the files of path, the file itself or a directory's *.yaml files in name order,
// and the directory paths in messages are relative to.
func fleetFiles(path string) (files []string, dir string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return []string{path}, filepath.Dir(path), nil
	}
	files, err = filepath.Glob(filepath.Join(escapeGlob(path), "*.yaml"))
	if err != nil {
		return nil, "", err
	}
	// A file that cannot be inspected, such as a link whose target is gone, stays for the read to
	// report.
	files = slices.DeleteFunc(files, func(f string) bool {
		info, err := os.Stat(f)
		return err == nil && info.IsDir()
	})
	if len(files) == 0 {
		return nil, "", fmt.Errorf("%s holds no *.yaml file of fleet documents", path)
	}
	return files, path, nil
}

// displayPath names a file of the set in messages: as given, joined to the directory given.
func displayPath(given, abs, file string) string {
	if file == abs {
		return given
	}
	return filepath.Join(given, filepath.Base(file))
}

// build checks the documents of the set and fills it.
func (s *Set) build(docs []Located) error {
	sch, err := schemas()
	if err != nil {
		return err
	}
	var (
		fleets   []Located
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
		case KindFleet:
			fleets = append(fleets, l)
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
			d.Spec.Files = s.resolve(l.From, d.Spec.Files)
			clusters[d.Metadata.Name] = &Cluster{name: d.Metadata.Name, Path: l.From, Spec: d.Spec, set: s}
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
		}
	}
	for _, l := range standalone {
		var d Document[MachineSpec]
		if err := decode(l.Doc, &d); err != nil {
			return fmt.Errorf("%s: %w", s.Display(l.From), err)
		}
		name := d.Metadata.Name
		p, ok := pools[d.Spec.PoolRef.Name]
		if !ok {
			return fmt.Errorf("%s: Machine %s: poolRef names the pool %s, which the fleet does not declare", s.Display(l.From), name, d.Spec.PoolRef.Name)
		}
		if other, ok := listed[name]; ok {
			return fmt.Errorf("%s: Machine %s: %s is declared twice: here and in %s", s.Display(l.From), name, name, s.Display(cmp.Or(other.declared[name], other.Path)))
		}
		m := d.Spec.Machine
		m.Files = s.resolve(l.From, m.Files)
		spec, _ := l.Doc.Object["spec"].(map[string]any)
		m.Facts = facts(spec["facts"])
		p.Spec.Machines[name] = m
		p.declared[name] = l.From
		listed[name] = p
	}
	switch len(fleets) {
	case 0:
		if s.Path == "" {
			return errors.New("the documents hold no Fleet; fleet documents hold exactly one")
		}
		return fmt.Errorf("%s holds no Fleet; fleet documents hold exactly one", s.Display(s.Path))
	case 1:
	default:
		return fmt.Errorf("%s and %s both hold a Fleet; fleet documents hold exactly one", s.Display(fleets[0].From), s.Display(fleets[1].From))
	}
	f, err := s.fleet(fleets[0])
	if err != nil {
		return fmt.Errorf("%s: %w", s.Display(fleets[0].From), err)
	}
	s.Fleet = f
	for _, p := range order {
		in := func(err error) error {
			return fmt.Errorf("%s: MachinePool %s: %w", s.Display(p.Path), p.Name, err)
		}
		c, ok := clusters[p.Spec.ClusterRef.Name]
		if !ok {
			return in(fmt.Errorf("clusterRef names the cluster %s, which the fleet does not declare", p.Spec.ClusterRef.Name))
		}
		if _, ok := f.Spec.Images[p.Spec.ImageName]; !ok {
			return in(fmt.Errorf("imageName names %s, which the Fleet's images do not define", p.Spec.ImageName))
		}
		c.Pools = append(c.Pools, p)
	}
	for _, name := range slices.Sorted(maps.Keys(clusters)) {
		c := clusters[name]
		for _, d := range c.Spec.DependsOn {
			if _, ok := clusters[d.Name]; !ok {
				return fmt.Errorf("%s: Cluster %s: dependsOn names the cluster %s, which the fleet does not declare", s.Display(c.Path), name, d.Name)
			}
		}
		slices.SortFunc(c.Pools, func(a, b *Pool) int { return strings.Compare(a.Name, b.Name) })
	}
	ordered, err := dependsOnOrder(clusters)
	if err != nil {
		return err
	}
	s.Clusters = ordered
	return nil
}

// fleet reads the set's Fleet, its files as its source resolves them and its other paths absolute
// against its file's directory.
func (s *Set) fleet(l Located) (*Fleet, error) {
	var d Document[FleetSpec]
	if err := decode(l.Doc, &d); err != nil {
		return nil, err
	}
	dir := filepath.Dir(l.From)
	images := map[string]Image{}
	// Sorted, so that of several bad references the first error is always the same.
	for _, name := range slices.Sorted(maps.Keys(d.Spec.Images)) {
		src := d.Spec.Images[name].Source
		if src.OCI != "" {
			if _, err := ociimage.ParseReference(src.OCI); err != nil {
				return nil, fmt.Errorf("the image %s: %w", name, err)
			}
		}
		images[name] = Image{Source: ImageSource{Directory: absolute(dir, src.Directory), OCI: src.OCI}}
	}
	d.Spec.Images = images
	d.Spec.Files = s.resolve(l.From, d.Spec.Files)
	if sec := d.Spec.Secrets; sec != nil && sec.File != nil {
		sec.File.Path = absolute(dir, sec.File.Path)
	}
	return &Fleet{Name: d.Metadata.Name, Path: l.From, Spec: d.Spec}, nil
}

// dependsOnOrder orders the clusters so that each comes after those it depends on, of the
// clusters ready at a time the first by name. It refuses a cycle, naming its clusters.
func dependsOnOrder(clusters map[string]*Cluster) ([]*Cluster, error) {
	names := slices.Sorted(maps.Keys(clusters))
	done := map[string]bool{}
	var out []*Cluster
	for len(out) < len(names) {
		next := slices.IndexFunc(names, func(n string) bool {
			return !done[n] && !slices.ContainsFunc(clusters[n].Spec.DependsOn, func(d Ref) bool { return !done[d.Name] })
		})
		if next < 0 {
			return nil, cycle(clusters, names, done)
		}
		done[names[next]] = true
		out = append(out, clusters[names[next]])
	}
	return out, nil
}

// cycle reports a cycle among the clusters dependsOnOrder could not order: it walks dependsOn from
// the first of them until a cluster repeats.
func cycle(clusters map[string]*Cluster, names []string, done map[string]bool) error {
	start := names[slices.IndexFunc(names, func(n string) bool { return !done[n] })]
	var path []string
	at := start
	for !slices.Contains(path, at) {
		path = append(path, at)
		deps := clusters[at].Spec.DependsOn
		at = deps[slices.IndexFunc(deps, func(d Ref) bool { return !done[d.Name] })].Name
	}
	path = append(path[slices.Index(path, at):], at)
	c := clusters[path[0]]
	return fmt.Errorf("%s: Cluster %s: dependsOn forms a cycle: %s", c.set.Display(c.Path), path[0], strings.Join(path, " → "))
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

// refuse refuses a document chalkctl does not read: one of another API, which is no fleet
// document, a kind or a field that only the chalkos controller reads.
func refuse(d config.Document) error {
	const read = "chalkctl reads Fleet, Cluster, MachinePool and Machine documents"
	switch {
	case d.APIVersion != APIVersion && strings.HasPrefix(d.APIVersion, "fleet.chalkos.dev/"):
		return fmt.Errorf("%s of %s: chalkctl reads %s", d, d.APIVersion, APIVersion)
	case d.APIVersion != APIVersion:
		return fmt.Errorf("%s of %s is a config document; reference it from files", d, d.APIVersion)
	case slices.Contains(controllerKinds, d.Kind):
		return fmt.Errorf("%s is read by the chalkos controller; %s", d, read)
	}
	spec, _ := d.Object["spec"].(map[string]any)
	for _, field := range []string{"paused", "management"} {
		if _, ok := spec[field]; ok {
			return fmt.Errorf("%s %s: spec.%s is read by the chalkos controller; chalkctl refuses it", d.Kind, d.Name, field)
		}
	}
	if _, ok := spec["fleetRef"]; ok && d.Kind == KindCluster {
		return fmt.Errorf("%s %s: spec.fleetRef: a fleet's documents hold one Fleet, so a Cluster names none", d.Kind, d.Name)
	}
	files, _ := spec["files"].([]any)
	for i, f := range files {
		if m, ok := f.(map[string]any); ok && m["machineConfigRef"] != nil {
			return fmt.Errorf("%s %s: spec.files[%d] names a MachineConfig, which the chalkos controller reads; give chalkctl a path or glob", d.Kind, d.Name, i)
		}
	}
	return nil
}

// oneSource refuses an image of a Fleet that names both a directory and an OCI reference as its
// source. The schema's oneOf would refuse it too, but in its own words.
func oneSource(d config.Document) error {
	if d.Kind != KindFleet {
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

// absolute resolves a path of the fleet documents against the directory of the file that names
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

// resolve gives paths and globs as the set's source resolves them from the document that holds
// them.
func (s *Set) resolve(from string, patterns []string) []string {
	var out []string
	for _, p := range patterns {
		out = append(out, s.source.Resolve(from, p))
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
