package kube

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
)

// Export are the cluster files chalkctl cluster export writes of one cluster's objects: Files by
// their path under the export's directory, and Values, the values the Secret documents'
// kubernetes:// sources named, as the JSON of the values file:
// {"<file>": {"<document>": {"<key>": "<value>"}}}. MachineConfigs and Secrets name the objects
// the files were written from, the Secrets those the values were read from. Images are the
// pinned references of the images by their names.
type Export struct {
	Files          map[string][]byte
	Values         map[string]map[string]map[string]string
	MachineConfigs []string
	Secrets        []string
	Images         map[string]string
}

// EndpointsFile is the file under the cluster's directory that holds the Endpoint objects.
const EndpointsFile = "endpoints.yaml"

// Files are the cluster files of the objects. chalkos.yaml holds the Cluster, its pools with their
// inline machines and the Machines no pool owns, each files entry the path of the file written
// for its MachineConfig, each image pinned to the digest the controller resolved, and the secrets
// file secrets. <cluster>/<name>.yaml holds the documents of each MachineConfig the cluster names,
// <name> its name without the cluster's prefix, and <cluster>/endpoints.yaml the Endpoint objects,
// named first in the Cluster's files. Each kubernetes:// source of a Secret document becomes
// valuesURI#/<file>/<document>/<key>, as age://values.age#/router/bgp/password, which resolves
// against the config file's directory, and its value, read through values, goes into Values.
func (o Objects) Files(secrets, valuesURI string, values secretsource.Resolver) (Export, error) {
	cluster := o.Cluster.Name
	ex := Export{Files: map[string][]byte{}, Values: map[string]map[string]map[string]string{}, Images: map[string]string{}}
	l := linker{paths: map[string]string{}, names: map[string]string{}, clash: map[string]error{}}
	endpoints := path.Join(cluster, EndpointsFile)
	if len(o.Endpoints) > 0 {
		var docs []string
		for _, e := range o.Endpoints {
			docs = append(docs, endpointDocument(e))
			l.paths[EndpointName(e.Name)] = endpoints
		}
		l.names[endpoints] = "the Endpoint objects"
		ex.Files[endpoints] = []byte(strings.Join(docs, "\n---\n") + "\n")
	}
	located, err := o.Documents()
	if err != nil {
		return Export{}, err
	}
	// Only the MachineConfigs the cluster names get a path, so another one cannot take it.
	named := map[string]bool{}
	for _, d := range located {
		spec := d.Doc.Object["spec"].(map[string]any)
		filesNames(spec, named)
		machines, _ := spec["machines"].(map[string]any)
		for _, m := range machines {
			filesNames(m.(map[string]any), named)
		}
	}
	for _, mc := range o.MachineConfigs {
		if !named[ConfigName(mc.Name)] {
			continue
		}
		p := path.Join(cluster, strings.TrimPrefix(mc.Name, cluster+"-")+".yaml")
		if other, taken := l.names[p]; taken {
			l.clash[ConfigName(mc.Name)] = fmt.Errorf("MachineConfig %s would be written to %s, as %s are; rename it", mc.Name, p, other)
			continue
		}
		l.paths[ConfigName(mc.Name)], l.names[p] = p, "MachineConfig "+mc.Name
	}
	var out bytes.Buffer
	for i, d := range located {
		spec := d.Doc.Object["spec"].(map[string]any)
		if err := l.relink(spec); err != nil {
			return Export{}, fmt.Errorf("%s: %w", d.From, err)
		}
		machines, _ := spec["machines"].(map[string]any)
		for _, m := range machines {
			if err := l.relink(m.(map[string]any)); err != nil {
				return Export{}, fmt.Errorf("%s: %w", d.From, err)
			}
		}
		if d.Doc.Kind == fleet.KindCluster {
			if err := o.pinImages(spec, ex.Images); err != nil {
				return Export{}, err
			}
			spec["secrets"] = map[string]any{"file": map[string]any{"path": secrets}}
		}
		raw, err := json.MarshalIndent(d.Doc.Object, "", "  ")
		if err != nil {
			return Export{}, err
		}
		if i > 0 {
			out.WriteString("---\n")
		}
		out.Write(raw)
		out.WriteByte('\n')
	}
	ex.Files[fleet.DefaultFile] = out.Bytes()
	for _, mc := range o.MachineConfigs {
		p, ok := l.paths[ConfigName(mc.Name)]
		if !ok {
			continue
		}
		file := strings.TrimSuffix(path.Base(p), ".yaml")
		text, err := ex.documents(mc.Spec.Documents, file, valuesURI, values)
		if err != nil {
			return Export{}, fmt.Errorf("MachineConfig %s: %w", mc.Name, err)
		}
		ex.Files[p] = []byte(text)
		ex.MachineConfigs = append(ex.MachineConfigs, mc.Name)
	}
	return ex, nil
}

// linker turns the names of MachineConfigs and Endpoints in files into the paths export writes.
type linker struct {
	// paths is the path of each name; names says what each path holds, for messages.
	paths, names map[string]string
	// clash is the error of a name whose path another one took.
	clash map[string]error
}

// filesNames adds the names in m's files to named.
func filesNames(m map[string]any, named map[string]bool) {
	list, _ := m["files"].([]any)
	for _, f := range list {
		if n, ok := f.(string); ok {
			named[n] = true
		}
	}
}

// relink replaces the names in m's files with their paths, each path once, in the order first
// named: the Endpoint names, which come first, collapse into one entry.
func (l *linker) relink(m map[string]any) error {
	list, _ := m["files"].([]any)
	if len(list) == 0 {
		return nil
	}
	var out []any
	for _, f := range list {
		n, _ := f.(string)
		if err := l.clash[n]; err != nil {
			return err
		}
		p, ok := l.paths[n]
		if !ok {
			return fmt.Errorf("files names %v, which names no MachineConfig of the namespace", f)
		}
		if !slices.Contains(out, any(p)) {
			out = append(out, p)
		}
	}
	m["files"] = out
	return nil
}

// pinImages replaces each image of the Cluster's spec with the reference pinned to the digest
// the controller resolved it to, which it also puts into pinned. An image the controller has not resolved, or resolved from
// another reference than the spec names now, is an error.
func (o Objects) pinImages(spec map[string]any, pinned map[string]string) error {
	images, _ := spec["images"].(map[string]any)
	for _, n := range slices.Sorted(maps.Keys(images)) {
		ref := o.Cluster.Spec.Images[n].Source.OCI
		resolved, ok := o.Cluster.Status.Images[n]
		if !ok || resolved.Digest == "" || resolved.Reference != ref {
			return fmt.Errorf("Cluster %s: the controller has not resolved the image %s, %s, to a digest yet; wait until status.images names it", o.Cluster.Name, n, ref)
		}
		r, err := name.ParseReference(ref)
		if err != nil {
			return fmt.Errorf("Cluster %s: image %s: %w", o.Cluster.Name, n, err)
		}
		pinned[n] = r.Context().Digest(resolved.Digest).String()
		images[n] = map[string]any{"source": map[string]any{"oci": pinned[n]}}
	}
	return nil
}

// documents are the documents of a MachineConfig as export writes them to the file named file.
// Without a kubernetes:// source they are text as it is, comments kept. Otherwise each
// kubernetes:// source of a Secret document becomes valuesURI#/<file>/<document>/<key>, its value
// read through values into ex.Values, and the documents are written as JSON, as FromCluster
// writes them.
func (ex *Export) documents(text, file, valuesURI string, values secretsource.Resolver) (string, error) {
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(docs, kubernetesSources) {
		return text, nil
	}
	parts := make([]string, 0, len(docs))
	for _, d := range docs {
		if kubernetesSources(d) {
			sources := d.Object["spec"].(map[string]any)["sources"].(map[string]any)
			for _, k := range slices.Sorted(maps.Keys(sources)) {
				uri, _ := sources[k].(string)
				if !strings.HasPrefix(uri, "kubernetes://") {
					continue
				}
				v, err := values.Value(uri, "")
				if err != nil {
					return "", fmt.Errorf("Secret %s: key %s: %w", d.Name, k, err)
				}
				if ex.Values[file] == nil {
					ex.Values[file] = map[string]map[string]string{}
				}
				if ex.Values[file][d.Name] == nil {
					ex.Values[file][d.Name] = map[string]string{}
				}
				ex.Values[file][d.Name][k] = v
				if secret, _, _ := strings.Cut(strings.TrimPrefix(uri, "kubernetes://"), "/"); !slices.Contains(ex.Secrets, secret) {
					ex.Secrets = append(ex.Secrets, secret)
				}
				sources[k] = valuesURI + "#/" + pointerToken(file) + "/" + pointerToken(d.Name) + "/" + pointerToken(k)
			}
		}
		raw, err := json.MarshalIndent(d.Object, "", "  ")
		if err != nil {
			return "", err
		}
		parts = append(parts, string(raw))
	}
	return strings.Join(parts, "\n---\n") + "\n", nil
}

// kubernetesSources reports whether d is a Secret document with a kubernetes:// source.
func kubernetesSources(d config.Document) bool {
	if !d.IsSecret() {
		return false
	}
	spec, _ := d.Object["spec"].(map[string]any)
	sources, _ := spec["sources"].(map[string]any)
	for _, s := range sources {
		if uri, _ := s.(string); strings.HasPrefix(uri, "kubernetes://") {
			return true
		}
	}
	return false
}

// pointerToken escapes s as a reference token of a JSON Pointer.
func pointerToken(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

// Value resolves a source the export wrote, <values file>#/<file>/<document>/<key>, from Values,
// whatever file it names: the written files' config resolves without reading the values file.
func (ex Export) Value(uri, _ string) (string, error) {
	_, pointer, _ := strings.Cut(uri, "#")
	tokens := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	if len(tokens) != 3 {
		return "", fmt.Errorf("%s names no value of the export", uri)
	}
	for i, t := range tokens {
		tokens[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	v, ok := ex.Values[tokens[0]][tokens[1]][tokens[2]]
	if !ok {
		return "", fmt.Errorf("%s names no value of the export", uri)
	}
	return v, nil
}

// Placeholder is false: Value reads every source the export wrote.
func (Export) Placeholder(string) bool { return false }
