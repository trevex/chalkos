package kube

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
)

// Export are the cluster files chalkctl cluster export writes of one cluster's objects: File, the
// chalkos.yaml, and Values, the values the Secret documents' kubernetes:// sources named, as the
// JSON of the values file: {"<machineconfig>": {"<document>": {"<key>": "<value>"}}}.
// MachineConfigs and Secrets name the objects the file was written from, the Secrets those the
// values were read from. Images are the pinned references of the images by their names.
type Export struct {
	File           []byte
	Values         map[string]map[string]map[string]string
	MachineConfigs []string
	Secrets        []string
	Images         map[string]string
}

// EndpointsConfigName is the name of the MachineConfig export writes the Endpoint objects of the
// cluster into, first in the Cluster's configs.
func EndpointsConfigName(cluster string) string { return cluster + "-endpoints" }

// Files are the cluster files of the objects, one chalkos.yaml: the guard; the Cluster, its pools
// with their inline machines and the Machines no pool owns, their configs as the objects hold them,
// each image pinned to the digest the controller resolved and the secrets file secrets; then the
// MachineConfigs the cluster names, with their documents. The Endpoint objects become the
// MachineConfig EndpointsConfigName gives, first in the Cluster's configs. Each kubernetes://
// source of a Secret document becomes valuesURI#/<machineconfig>/<document>/<key>, as
// age://values.age#/lab-bgp/bgp/password, which resolves against the directory of chalkos.yaml,
// and its value, read through values, goes into Values.
func (o Objects) Files(secrets, valuesURI string, values secretsource.Resolver) (Export, error) {
	cluster := o.Cluster.Name
	ex := Export{Values: map[string]map[string]map[string]string{}, Images: map[string]string{}}
	located, err := o.Documents()
	if err != nil {
		return Export{}, err
	}
	var objects, configs []any
	if len(o.Endpoints) > 0 {
		name := EndpointsConfigName(cluster)
		for _, l := range located {
			if l.Doc.Kind == fleet.KindMachineConfig && l.Doc.Name == name {
				return Export{}, fmt.Errorf("the cluster names the MachineConfig %s, the name export gives the MachineConfig of its Endpoint objects; rename it", name)
			}
		}
		endpoints, err := o.EndpointDocuments()
		if err != nil {
			return Export{}, err
		}
		var docs []any
		for _, d := range endpoints {
			docs = append(docs, d.Object)
		}
		configs = append(configs, machineConfigObject(name, docs))
		spec := located[0].Doc.Object["spec"].(map[string]any)
		refs, _ := spec["configs"].([]any)
		spec["configs"] = append([]any{map[string]any{"name": name}}, refs...)
	}
	for _, l := range located {
		spec := l.Doc.Object["spec"].(map[string]any)
		switch l.Doc.Kind {
		case fleet.KindCluster:
			if err := o.pinImages(spec, ex.Images); err != nil {
				return Export{}, err
			}
			spec["secrets"] = map[string]any{"file": map[string]any{"path": secrets}}
		case fleet.KindMachineConfig:
			docs, _ := spec["documents"].([]any)
			for _, item := range docs {
				if err := ex.sources(l.Doc.Name, item.(map[string]any), valuesURI, values); err != nil {
					return Export{}, fmt.Errorf("MachineConfig %s: %w", l.Doc.Name, err)
				}
			}
			ex.MachineConfigs = append(ex.MachineConfigs, l.Doc.Name)
			configs = append(configs, l.Doc.Object)
			continue
		}
		objects = append(objects, l.Doc.Object)
	}
	out := bytes.NewBufferString(fleet.Guard + "\n---\n")
	if err := config.DumpYAML(out, append(objects, configs...)...); err != nil {
		return Export{}, err
	}
	ex.File = out.Bytes()
	return ex, nil
}

// machineConfigObject is the cluster document of a MachineConfig of the name and documents.
func machineConfigObject(name string, docs []any) map[string]any {
	return map[string]any{
		"apiVersion": fleet.APIVersion, "kind": fleet.KindMachineConfig,
		"metadata": map[string]any{"name": name}, "spec": map[string]any{"documents": docs},
	}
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

// sources turns each kubernetes:// source of the document d of the MachineConfig mc, when it is a
// Secret document, into valuesURI#/<mc>/<document>/<key>, its value read through values into
// ex.Values.
func (ex *Export) sources(mc string, d map[string]any, valuesURI string, values secretsource.Resolver) error {
	doc := config.FromObject(d)
	if !doc.IsSecret() {
		return nil
	}
	spec, _ := d["spec"].(map[string]any)
	sources, _ := spec["sources"].(map[string]any)
	for _, k := range slices.Sorted(maps.Keys(sources)) {
		uri, _ := sources[k].(string)
		if !strings.HasPrefix(uri, "kubernetes://") {
			continue
		}
		v, err := values.Value(uri, "")
		if err != nil {
			return fmt.Errorf("Secret %s: key %s: %w", doc.Name, k, err)
		}
		if ex.Values[mc] == nil {
			ex.Values[mc] = map[string]map[string]string{}
		}
		if ex.Values[mc][doc.Name] == nil {
			ex.Values[mc][doc.Name] = map[string]string{}
		}
		ex.Values[mc][doc.Name][k] = v
		if secret, _, _ := strings.Cut(strings.TrimPrefix(uri, "kubernetes://"), "/"); !slices.Contains(ex.Secrets, secret) {
			ex.Secrets = append(ex.Secrets, secret)
		}
		sources[k] = valuesURI + "#/" + pointerToken(mc) + "/" + pointerToken(doc.Name) + "/" + pointerToken(k)
	}
	return nil
}

// pointerToken escapes s as a reference token of a JSON Pointer.
func pointerToken(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

// Value resolves a source the export wrote, <values file>#/<machineconfig>/<document>/<key>, from
// Values, whatever file it names: the written files' config resolves without reading the values
// file.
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
