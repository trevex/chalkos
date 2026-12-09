package kube

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
)

// nonName matches the runs of characters an object name does not take.
var nonName = regexp.MustCompile(`[^a-z0-9]+`)

// ConfigObjectName is the name of the MachineConfig, and of the Secret of its values, that hold a
// config file of the cluster: the file's path relative to dir, the directory of the file that
// declares the Cluster, without its extension, lowercased, each run of characters outside
// [a-z0-9] a "-", after the cluster's name and "-". A path whose name starts with the cluster's
// name and "-" already, as chalkctl cluster export writes it, is not prefixed again.
func ConfigObjectName(cluster, dir, file string) (string, error) {
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return "", err
	}
	slug := strings.Trim(nonName.ReplaceAllString(strings.ToLower(strings.TrimSuffix(rel, filepath.Ext(rel))), "-"), "-")
	name := slug
	if !strings.HasPrefix(slug, cluster+"-") {
		name = cluster + "-" + slug
	}
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		return "", fmt.Errorf("%s gives the object name %s, which Kubernetes refuses: %s", rel, name, strings.Join(errs, "; "))
	}
	return name, nil
}

// Import are the objects that hold a cluster of cluster files: the Cluster, paused, its
// MachinePools and standalone Machines, one MachineConfig per config file, and the Secrets of the
// values of its Secret documents and of its bootstrap clients' files. The secrets store is not
// among them: secretsourcekube.ImportStore creates it.
type Import struct {
	Objects
	Secrets []corev1.Secret
}

// StoreSecretName is the name of the Secret that holds an imported cluster's secrets store.
func StoreSecretName(cluster string) string { return cluster + "-secrets" }

// FromCluster are the objects that hold the cluster c of cluster files in namespace, each labelled
// with the cluster: the objects chalkctl cluster import creates. values resolves the sources of
// the Secret documents of c's config files; their values move into a Secret per file, named like
// its MachineConfig, under the keys <document>.<key>, and the documents name them as
// kubernetes://<secret>/<document>.<key> sources, so every node's config keeps its version. A file
// without Secret values keeps its text; one with them is written again as JSON documents. It
// refuses an image of a directory, two files that give one name, a file of Secret values that
// gives the secrets store's name, and a nodeTemplate that renders a Secret document.
func FromCluster(c *fleet.Cluster, namespace string, values secretsource.Resolver) (Import, error) {
	in := &importer{c: c, dir: filepath.Dir(c.Path), namespace: namespace, values: values, names: map[string]string{}, files: map[string]string{}}
	im := Import{}
	spec, err := in.clusterSpec()
	if err != nil {
		return Import{}, fmt.Errorf("Cluster %s: %w", c.Name(), err)
	}
	im.Cluster = v1.Cluster{ObjectMeta: in.meta(c.Name()), Spec: spec}
	for _, p := range c.Pools {
		pool, err := in.pool(p)
		if err != nil {
			return Import{}, fmt.Errorf("MachinePool %s: %w", p.Name, err)
		}
		im.MachinePools = append(im.MachinePools, pool)
		for _, name := range slices.Sorted(maps.Keys(p.Spec.Machines)) {
			if !c.OwnDocument(name) {
				continue
			}
			settings, err := in.machine(p.Spec.Machines[name])
			if err != nil {
				return Import{}, fmt.Errorf("Machine %s: %w", name, err)
			}
			im.Machines = append(im.Machines, v1.Machine{ObjectMeta: in.meta(name), Spec: v1.MachineSpec{
				ClusterRef: v1.LocalRef{Name: c.Name()}, PoolRef: v1.LocalRef{Name: p.Name}, MachineSettings: settings,
			}})
		}
	}
	im.MachineConfigs, im.Secrets = in.configs, in.secrets
	return im, nil
}

// Create are the import's objects in the order chalkctl creates them: the Secrets of values,
// the MachineConfigs, the Cluster, its pools and its Machines. The secrets store is not among them.
func (im *Import) Create() []client.Object {
	var out []client.Object
	for i := range im.Secrets {
		out = append(out, &im.Secrets[i])
	}
	for i := range im.MachineConfigs {
		out = append(out, &im.MachineConfigs[i])
	}
	out = append(out, &im.Cluster)
	for i := range im.MachinePools {
		out = append(out, &im.MachinePools[i])
	}
	for i := range im.Machines {
		out = append(out, &im.Machines[i])
	}
	return out
}

// importer converts one cluster, collecting a MachineConfig, and a Secret of its values, per file.
type importer struct {
	c         *fleet.Cluster
	dir       string
	namespace string
	values    secretsource.Resolver
	// names holds the object name of each file converted; files the file of each name.
	names, files map[string]string
	configs      []v1.MachineConfig
	secrets      []corev1.Secret
}

func (in *importer) meta(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: in.namespace, Labels: map[string]string{v1.LabelCluster: in.c.Name()}}
}

func (in *importer) clusterSpec() (v1.ClusterSpec, error) {
	s := in.c.Spec
	spec := v1.ClusterSpec{Flavor: s.Flavor, Paused: true, Rollout: rollout(s.Rollout),
		Secrets: &v1.SecretsSource{SecretRef: v1.LocalRef{Name: StoreSecretName(in.c.Name())}}}
	if s.RotationPolicy != nil {
		spec.RotationPolicy = &v1.RotationPolicy{Auto: s.RotationPolicy.Auto}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Images)) {
		src := s.Images[name].Source
		if src.OCI == "" {
			return v1.ClusterSpec{}, fmt.Errorf("the image %s names a directory, %s; the chalkos controller reads images from registries: push it with chalkbuild oci and chalkbuild push and name its oci reference", name, rel(in.dir, src.Directory))
		}
		if spec.Images == nil {
			spec.Images = map[string]v1.Image{}
		}
		spec.Images[name] = v1.Image{Source: v1.ImageSource{OCI: src.OCI}}
	}
	files, err := in.refs(s.Files)
	if err != nil {
		return v1.ClusterSpec{}, err
	}
	spec.Files = files
	for i, b := range s.BootstrapClients {
		switch {
		case b.SecretRef != nil:
			spec.BootstrapClients = append(spec.BootstrapClients, v1.BootstrapClient{SecretRef: &v1.LocalRef{Name: b.SecretRef.Name}})
		case b.File != nil:
			sec, err := in.bootstrapSecret(fmt.Sprintf("%s-bootstrap-%d", in.c.Name(), i), b.File.Path)
			if err != nil {
				return v1.ClusterSpec{}, fmt.Errorf("spec.bootstrapClients[%d]: %w", i, err)
			}
			in.secrets = append(in.secrets, sec)
			spec.BootstrapClients = append(spec.BootstrapClients, v1.BootstrapClient{SecretRef: &v1.LocalRef{Name: sec.Name}})
		}
	}
	return spec, nil
}

func (in *importer) pool(p *fleet.Pool) (v1.MachinePool, error) {
	spec := v1.MachinePoolSpec{ClusterRef: v1.LocalRef{Name: in.c.Name()}, ImageName: p.Spec.ImageName, Rollout: rollout(p.Spec.Rollout)}
	files, err := in.refs(p.Spec.Files)
	if err != nil {
		return v1.MachinePool{}, err
	}
	spec.Files = files
	for i, d := range p.Spec.NodeTemplate {
		if d["apiVersion"] == config.CoreAPI && d["kind"] == "Secret" {
			return v1.MachinePool{}, fmt.Errorf("nodeTemplate[%d] renders a Secret document, whose values would be in the MachinePool in plaintext; move it into a config file", i)
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return v1.MachinePool{}, err
		}
		var td v1.TemplateDocument
		if err := json.Unmarshal(raw, &td); err != nil {
			return v1.MachinePool{}, err
		}
		spec.NodeTemplate = append(spec.NodeTemplate, td)
	}
	for _, name := range slices.Sorted(maps.Keys(p.Spec.Machines)) {
		if in.c.OwnDocument(name) {
			continue
		}
		settings, err := in.machine(p.Spec.Machines[name])
		if err != nil {
			return v1.MachinePool{}, fmt.Errorf("machine %s: %w", name, err)
		}
		if spec.Machines == nil {
			spec.Machines = map[string]v1.MachineSettings{}
		}
		spec.Machines[name] = settings
	}
	return v1.MachinePool{ObjectMeta: in.meta(p.Name), Spec: spec}, nil
}

func (in *importer) machine(m fleet.Machine) (v1.MachineSettings, error) {
	files, err := in.refs(m.Files)
	if err != nil {
		return v1.MachineSettings{}, err
	}
	s := v1.MachineSettings{Address: m.Address, Files: files, Locked: m.Locked}
	if m.Facts != nil {
		raw, err := json.Marshal(m.Facts)
		if err != nil {
			return v1.MachineSettings{}, err
		}
		s.Facts = &apiextensionsv1.JSON{Raw: raw}
	}
	return s, nil
}

// rollout is a rollout of the files as an object's.
func rollout(r *fleet.Rollout) *v1.Rollout {
	if r == nil {
		return nil
	}
	return &v1.Rollout{MaxUnavailable: int32(r.MaxUnavailable), StopOnFailure: r.StopOnFailure, Trial: r.Trial, AllowDisruption: r.AllowDisruption}
}

// refs expands the patterns, as the files hold them resolved, into the MachineConfigs of their
// files, converting each file once.
func (in *importer) refs(patterns []string) ([]v1.File, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	files, err := in.c.Expand(patterns)
	if err != nil {
		return nil, err
	}
	var out []v1.File
	for _, f := range files {
		name, err := in.config(f)
		if err != nil {
			return nil, err
		}
		out = append(out, v1.File{MachineConfigRef: v1.LocalRef{Name: name}})
	}
	return out, nil
}

// config converts the config file f into its MachineConfig, and its Secret values into a Secret,
// once, and returns their name.
func (in *importer) config(f string) (string, error) {
	if name, ok := in.names[f]; ok {
		return name, nil
	}
	name, err := ConfigObjectName(in.c.Name(), in.dir, f)
	if err != nil {
		return "", err
	}
	if other, ok := in.files[name]; ok {
		return "", fmt.Errorf("%s and %s both give the name %s; rename one of them", rel(in.dir, other), rel(in.dir, f), name)
	}
	in.names[f], in.files[name] = name, f
	docs, err := in.c.ReadConfig(f)
	if err != nil {
		return "", err
	}
	text, data, err := in.documents(name, f, docs)
	if err != nil {
		return "", fmt.Errorf("%s: %w", rel(in.dir, f), err)
	}
	if data == nil {
		raw, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		text = string(raw)
	} else {
		if name == StoreSecretName(in.c.Name()) {
			return "", fmt.Errorf("%s gives the name %s, the secrets store's name, to the Secret of its values; rename it", rel(in.dir, f), name)
		}
		in.secrets = append(in.secrets, corev1.Secret{ObjectMeta: in.meta(name), Type: corev1.SecretTypeOpaque, Data: data})
	}
	in.configs = append(in.configs, v1.MachineConfig{ObjectMeta: in.meta(name), Spec: v1.MachineConfigSpec{Documents: text}})
	return name, nil
}

// documents are the documents of the file f as the MachineConfig name holds them, and the values
// of their Secret documents by key; nil data when no Secret document has values, and the file's
// text is kept.
func (in *importer) documents(name, f string, docs []config.Document) (string, map[string][]byte, error) {
	var (
		data  map[string][]byte
		parts []string
	)
	for _, d := range docs {
		d.Object = schema.DeepCopy(d.Object).(map[string]any)
		if d.IsSecret() {
			moved, err := in.secretValues(name, f, d)
			if err != nil {
				return "", nil, err
			}
			if len(moved) > 0 && data == nil {
				data = map[string][]byte{}
			}
			maps.Copy(data, moved)
		}
		raw, err := json.MarshalIndent(d.Object, "", "  ")
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, string(raw))
	}
	return strings.Join(parts, "\n---\n") + "\n", data, nil
}

// secretValues moves the values of the Secret document d, inline or from its sources, into keys
// <document>.<key> of the Secret name and names them in d as kubernetes:// sources.
func (in *importer) secretValues(name, f string, d config.Document) (map[string][]byte, error) {
	spec, _ := d.Object["spec"].(map[string]any)
	inline, _ := spec["data"].(map[string]any)
	sources, _ := spec["sources"].(map[string]any)
	if len(inline) == 0 && len(sources) == 0 {
		return nil, nil
	}
	out := map[string][]byte{}
	refs := map[string]any{}
	for _, k := range slices.Sorted(maps.Keys(inline)) {
		v, ok := inline[k].(string)
		if !ok {
			return nil, fmt.Errorf("Secret %s: spec.data.%s is no string", d.Name, k)
		}
		out[d.Name+"."+k] = []byte(v)
	}
	for _, k := range slices.Sorted(maps.Keys(sources)) {
		if _, both := inline[k]; both {
			return nil, fmt.Errorf("Secret %s: key %s is in both spec.data and spec.sources", d.Name, k)
		}
		uri, ok := sources[k].(string)
		if !ok {
			return nil, fmt.Errorf("Secret %s: spec.sources.%s is no provider URI", d.Name, k)
		}
		if in.values == nil {
			return nil, secretsource.ErrNoResolver
		}
		v, err := in.values.Value(uri, f)
		if err != nil {
			return nil, fmt.Errorf("Secret %s: resolve key %s: %w", d.Name, k, err)
		}
		out[d.Name+"."+k] = []byte(v)
	}
	for key := range out {
		if errs := validation.IsConfigMapKey(key); len(errs) > 0 {
			return nil, fmt.Errorf("Secret %s: %s is no key of a Kubernetes Secret: %s", d.Name, key, strings.Join(errs, "; "))
		}
		refs[strings.TrimPrefix(key, d.Name+".")] = "kubernetes://" + name + "/" + key
	}
	delete(spec, "data")
	spec["sources"] = refs
	return out, nil
}

// bootstrapSecret is the kubernetes.io/tls Secret name of the PEM file of a bootstrap client's
// certificate and key.
func (in *importer) bootstrapSecret(name, file string) (corev1.Secret, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return corev1.Secret{}, err
	}
	var cert, key []byte
	for rest := raw; ; {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		switch {
		case b.Type == "CERTIFICATE":
			cert = append(cert, pem.EncodeToMemory(b)...)
		case strings.HasSuffix(b.Type, "PRIVATE KEY"):
			key = pem.EncodeToMemory(b)
		}
	}
	if cert == nil || key == nil {
		return corev1.Secret{}, errors.New(rel(in.dir, file) + " holds no certificate and private key in PEM")
	}
	return corev1.Secret{ObjectMeta: in.meta(name), Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{corev1.TLSCertKey: cert, corev1.TLSPrivateKeyKey: key}}, nil
}

// rel is a path relative to dir, for messages.
func rel(dir, p string) string {
	if r, err := filepath.Rel(dir, p); err == nil {
		return r
	}
	return p
}
