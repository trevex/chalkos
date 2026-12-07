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
// *.yaml file of the directory at path, not recursively. It checks them as a set: one Fleet,
// unique names, references that exist, no dependsOn cycle, images the Fleet defines, and no
// document that only the chalkos controller reads or that belongs in a node's files. Reads of
// images in registries run under ctx. Each node's documents pass through the filters in order.
func Load(ctx context.Context, path string, filters ...Filter) (*Set, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	files, dir, err := fleetFiles(abs)
	if err != nil {
		return nil, err
	}
	s := &Set{Path: abs, dir: dir, filters: filters, ctx: ctx, parsed: map[string][]config.Document{}, display: map[string]string{}}
	s.display[abs] = path
	var docs []located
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
			docs = append(docs, located{file: f, doc: d})
		}
	}
	if err := s.build(docs); err != nil {
		return nil, err
	}
	return s, nil
}

// located is a document and the file that holds it.
type located struct {
	file string
	doc  config.Document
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
func (s *Set) build(docs []located) error {
	sch, err := schemas()
	if err != nil {
		return err
	}
	var (
		fleets   []located
		clusters = map[string]*Cluster{}
		pools    = map[string]*Pool{}
		order    []*Pool
		// listed is the pool of each machine.
		listed = map[string]*Pool{}
		// standalone are the Machine documents, merged into their pools once every pool is read.
		standalone []located
	)
	for _, l := range docs {
		in := func(err error) error { return fmt.Errorf("%s: %w", s.display[l.file], err) }
		if err := refuse(l.doc); err != nil {
			return in(err)
		}
		if err := oneSource(l.doc); err != nil {
			return in(err)
		}
		if err := sch.Validate(l.doc.Object); err != nil {
			return in(err)
		}
		dir := filepath.Dir(l.file)
		switch l.doc.Kind {
		case KindFleet:
			fleets = append(fleets, l)
		case KindCluster:
			var d Document[ClusterSpec]
			if err := decode(l.doc, &d); err != nil {
				return in(err)
			}
			if other, ok := clusters[d.Metadata.Name]; ok {
				return fmt.Errorf("Cluster %s is declared twice: %s and %s", d.Metadata.Name, s.display[other.Path], s.display[l.file])
			}
			if err := checkRollout(d.Spec.Rollout); err != nil {
				return in(fmt.Errorf("Cluster %s: %w", d.Metadata.Name, err))
			}
			d.Spec.Files = absoluteAll(dir, d.Spec.Files)
			clusters[d.Metadata.Name] = &Cluster{name: d.Metadata.Name, Path: l.file, Spec: d.Spec, set: s}
		case KindMachinePool:
			var d Document[PoolSpec]
			if err := decode(l.doc, &d); err != nil {
				return in(err)
			}
			name := d.Metadata.Name
			if other, ok := pools[name]; ok {
				return fmt.Errorf("MachinePool %s is declared twice: %s and %s", name, s.display[other.Path], s.display[l.file])
			}
			if err := checkRollout(d.Spec.Rollout); err != nil {
				return in(fmt.Errorf("MachinePool %s: %w", name, err))
			}
			d.Spec.Files = absoluteAll(dir, d.Spec.Files)
			// The template and the facts are read from the document as parsed, whose numbers are
			// exact.
			spec, _ := l.doc.Object["spec"].(map[string]any)
			listedRaw, _ := spec["machines"].(map[string]any)
			machines := map[string]Machine{}
			for _, n := range slices.Sorted(maps.Keys(d.Spec.Machines)) {
				if other, ok := listed[n]; ok {
					return in(fmt.Errorf("MachinePool %s: %s is listed in MachinePool %s too (%s); a machine belongs to one pool", name, n, other.Name, s.display[other.Path]))
				}
				m := d.Spec.Machines[n]
				m.Files = absoluteAll(dir, m.Files)
				raw, _ := listedRaw[n].(map[string]any)
				m.Facts = facts(raw["facts"])
				machines[n] = m
			}
			d.Spec.Machines = machines
			p := &Pool{Name: name, Path: l.file, Spec: d.Spec, declared: map[string]string{}}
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
		if err := decode(l.doc, &d); err != nil {
			return fmt.Errorf("%s: %w", s.display[l.file], err)
		}
		name := d.Metadata.Name
		p, ok := pools[d.Spec.PoolRef.Name]
		if !ok {
			return fmt.Errorf("%s: Machine %s: poolRef names the pool %s, which the fleet does not declare", s.display[l.file], name, d.Spec.PoolRef.Name)
		}
		if other, ok := listed[name]; ok {
			return fmt.Errorf("%s: Machine %s: %s is declared twice: here and in %s", s.display[l.file], name, name, s.display[cmp.Or(other.declared[name], other.Path)])
		}
		m := d.Spec.Machine
		m.Files = absoluteAll(filepath.Dir(l.file), m.Files)
		spec, _ := l.doc.Object["spec"].(map[string]any)
		m.Facts = facts(spec["facts"])
		p.Spec.Machines[name] = m
		p.declared[name] = l.file
		listed[name] = p
	}
	switch len(fleets) {
	case 0:
		return fmt.Errorf("%s holds no Fleet; fleet documents hold exactly one", s.display[s.Path])
	case 1:
	default:
		return fmt.Errorf("%s and %s both hold a Fleet; fleet documents hold exactly one", s.display[fleets[0].file], s.display[fleets[1].file])
	}
	f, err := s.fleet(fleets[0])
	if err != nil {
		return fmt.Errorf("%s: %w", s.display[fleets[0].file], err)
	}
	s.Fleet = f
	for _, p := range order {
		in := func(err error) error {
			return fmt.Errorf("%s: MachinePool %s: %w", s.display[p.Path], p.Name, err)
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
				return fmt.Errorf("%s: Cluster %s: dependsOn names the cluster %s, which the fleet does not declare", s.display[c.Path], name, d.Name)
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

// fleet reads the set's Fleet, its paths absolute against its file's directory.
func (s *Set) fleet(l located) (*Fleet, error) {
	var d Document[FleetSpec]
	if err := decode(l.doc, &d); err != nil {
		return nil, err
	}
	dir := filepath.Dir(l.file)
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
	d.Spec.Files = absoluteAll(dir, d.Spec.Files)
	if sec := d.Spec.Secrets; sec != nil && sec.File != nil {
		sec.File.Path = absolute(dir, sec.File.Path)
	}
	return &Fleet{Name: d.Metadata.Name, Path: l.file, Spec: d.Spec}, nil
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
	return fmt.Errorf("%s: Cluster %s: dependsOn forms a cycle: %s", c.set.display[c.Path], path[0], strings.Join(path, " → "))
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
	case d.APIVersion == "chalkctl.chalkos.dev/v1alpha1" && d.Kind == "Inventory":
		return fmt.Errorf("%s is no fleet document; %s of %s", d, read, APIVersion)
	case d.APIVersion != APIVersion && strings.HasPrefix(d.APIVersion, "fleet.chalkos.dev/"):
		return fmt.Errorf("%s of %s: chalkctl reads %s", d, d.APIVersion, APIVersion)
	case d.APIVersion != APIVersion:
		return fmt.Errorf("%s of %s is a config document; reference it from files", d, d.APIVersion)
	case d.Kind == "StaticMachinePool":
		return fmt.Errorf("%s: StaticMachinePool is now MachinePool, and its nodes are its machines", d)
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

// absoluteAll resolves paths and globs against the directory of the file that names them. The
// directory joins them escaped, so that a directory such as lab[1] stays a literal part of each
// glob; a glob written absolute stays as written.
func absoluteAll(dir string, patterns []string) []string {
	var out []string
	for _, p := range patterns {
		out = append(out, absolute(escapeGlob(dir), p))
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
