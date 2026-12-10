package kube

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
	secretsourcekube "github.com/chalkos-dev/chalkos/pkg/sdk/secretsource/kube"
)

func TestConfigObjectName(t *testing.T) {
	dir := "/lab"
	for _, c := range []struct{ cluster, file, want, err string }{
		{"edge", "/lab/router/router.yaml", "edge-router-router", ""},
		{"lab", "/lab/nodes/node1.yaml", "lab-nodes-node1", ""},
		{"lab", "/lab/cluster/cluster.yaml", "lab-cluster-cluster", ""},
		{"lab", "/lab/BGP_Fabric.v2.yml", "lab-bgp-fabric-v2", ""},
		{"lab", "/shared/time.yaml", "lab-shared-time", ""},
		// Export writes <cluster>/<name without its prefix>.yaml: a round trip keeps the name.
		{"edge", "/lab/edge/router-router.yaml", "edge-router-router", ""},
		{"lab", "/lab/" + strings.Repeat("a", 260) + ".yaml", "", "object name"},
	} {
		got, err := ConfigObjectName(c.cluster, dir, filepath.FromSlash(c.file))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: err %v", c.file, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.file, got, err, c.want)
		}
	}
}

// fileValues resolves the file:// sources of the fixture, relative to the file that names them.
type fileValues struct{}

func (fileValues) Value(uri, file string) (string, error) {
	p, ok := strings.CutPrefix(uri, "file://")
	if !ok {
		return "", fmt.Errorf("fileValues reads file:// alone, not %s", uri)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), p))
	return string(data), err
}

func (fileValues) Placeholder(string) bool { return false }

// importFixture loads the cluster lab of testdata/import.
func importFixture(t *testing.T) *fleet.Cluster {
	t.Helper()
	return loadLab(t, "testdata/import/chalkos.yaml")
}

// loadLab loads the cluster lab of the cluster files path.
func loadLab(t *testing.T, path string) *fleet.Cluster {
	t.Helper()
	docs, err := fleet.Load(t.Context(), path, fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := docs.Cluster("lab")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// nodeVersion is the version of the config of the node of c, its Secret sources resolved by r, as
// chalkctl and the controller compute it.
func nodeVersion(t *testing.T, c *fleet.Cluster, node string, r secretsource.Resolver) string {
	t.Helper()
	nc, err := c.Node(node)
	if err != nil {
		t.Fatal(err)
	}
	resolved, _, err := secretsource.Resolve(nc, r, false)
	if err != nil {
		t.Fatal(err)
	}
	e, err := config.Encode(resolved.Documents)
	if err != nil {
		t.Fatal(err)
	}
	return e.Version
}

// The objects FromCluster makes build every node's config with the version the files give it, the
// Secret values read from the Secrets it makes: the config version does not change.
func TestFromClusterKeepsEveryNodesConfigVersion(t *testing.T) {
	fc := importFixture(t)
	im, err := FromCluster(fc, "chalkos", fileValues{})
	if err != nil {
		t.Fatal(err)
	}
	var objs []client.Object
	for i := range im.Secrets {
		objs = append(objs, &im.Secrets[i])
	}
	reader := fake.NewClientBuilder().WithScheme(Scheme()).WithObjects(objs...).Build()
	built, err := im.Objects.Build(t.Context(), fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := built.NodeNames(), fc.NodeNames(); !slices.Equal(got, want) {
		t.Fatalf("nodes %v, want %v", got, want)
	}
	for _, n := range fc.NodeNames() {
		want := nodeVersion(t, fc, n, fileValues{})
		if got := nodeVersion(t, built, n, secretsourcekube.New(t.Context(), reader, "chalkos")); got != want {
			t.Errorf("%s: version %s, want %s", n, got, want)
		}
	}
}

// FromCluster makes a paused Cluster that names its secrets store and its MachineConfigs, those of
// the files after its own, a pool with its inline machines, a Machine for the standalone one, a
// MachineConfig per file and per MachineConfig of the files, and a values Secret per MachineConfig
// with values, every object labelled with the cluster.
func TestFromClusterObjects(t *testing.T) {
	im, err := FromCluster(importFixture(t), "chalkos", fileValues{})
	if err != nil {
		t.Fatal(err)
	}
	c := im.Cluster
	if !c.Spec.Paused || c.Namespace != "chalkos" || c.Spec.Secrets == nil || c.Spec.Secrets.SecretRef.Name != "lab-secrets" {
		t.Errorf("Cluster %+v", c)
	}
	if got := refNames(c.Spec.Configs); !slices.Equal(got, []string{"lab-registry", "lab-cluster", "lab-bgp-secrets", "lab-nodes-common-time"}) {
		t.Errorf("Cluster configs %v", got)
	}
	if c.Spec.Files != nil {
		t.Errorf("Cluster files %v", c.Spec.Files)
	}
	if len(im.MachinePools) != 1 || len(im.MachinePools[0].Spec.Machines) != 1 || len(im.MachinePools[0].Spec.NodeTemplate) != 1 {
		t.Errorf("pools %+v", im.MachinePools)
	}
	if got := refNames(im.MachinePools[0].Spec.Machines["n1"].Configs); !slices.Equal(got, []string{"lab-nodes-n1"}) {
		t.Errorf("n1 configs %v", got)
	}
	if len(im.Machines) != 1 || im.Machines[0].Name != "n2" || !im.Machines[0].Spec.Locked || im.Machines[0].Spec.PoolRef.Name != "lab" {
		t.Errorf("Machines %+v", im.Machines)
	}
	byName := map[string]string{}
	for _, mc := range im.MachineConfigs {
		raw, err := json.Marshal(mc.Spec.Documents)
		if err != nil {
			t.Fatal(err)
		}
		byName[mc.Name] = string(raw)
	}
	if got := slices.Sorted(maps.Keys(byName)); !slices.Equal(got, []string{"lab-bgp-secrets", "lab-cluster", "lab-nodes-common-time", "lab-nodes-n1", "lab-nodes-n2", "lab-registry"}) {
		t.Errorf("MachineConfigs %v", got)
	}
	for name, want := range map[string][]string{
		"lab-bgp-secrets": {`"kubernetes://lab-bgp-secrets-values/bgp.password"`, `"kubernetes://lab-bgp-secrets-values/wireguard.private"`},
		"lab-registry":    {`"kubernetes://lab-registry-values/registry.token"`, `"host":"registry.example"`},
	} {
		for _, w := range want {
			if !strings.Contains(byName[name], w) {
				t.Errorf("%s has no %s:\n%s", name, w, byName[name])
			}
		}
	}
	for _, value := range []string{"example-password", "uBjWXU2B", "example-token"} {
		for name, docs := range byName {
			if strings.Contains(docs, value) {
				t.Errorf("a Secret value is in the MachineConfig %s:\n%s", name, docs)
			}
		}
	}
	secrets := map[string]map[string][]byte{}
	for _, s := range im.Secrets {
		secrets[s.Name] = s.Data
	}
	if want := map[string]map[string][]byte{
		"lab-bgp-secrets-values": {"bgp.password": []byte("example-password"), "wireguard.private": []byte("uBjWXU2Bu/LvLVRo+dtAte3VHt75d9W7DPxsEhZrm24=")},
		"lab-registry-values":    {"registry.token": []byte("example-token")},
	}; !reflect.DeepEqual(secrets, want) {
		t.Errorf("Secrets %v", secrets)
	}
	for _, o := range im.Create() {
		if o.GetLabels()[v1.LabelCluster] != "lab" || o.GetNamespace() != "chalkos" {
			t.Errorf("%T %s: labels %v, namespace %s", o, o.GetName(), o.GetLabels(), o.GetNamespace())
		}
	}
}

func refNames(refs []v1.ConfigRef) []string {
	var out []string
	for _, r := range refs {
		out = append(out, r.Name)
	}
	return out
}

func TestFromClusterRefuses(t *testing.T) {
	for _, c := range []struct {
		name, edit string
		setup      func(t *testing.T, dir string)
		err        string
	}{
		{name: "a directory image", edit: `s|oci: "registry.example/node-metal@sha256:[0-9a-f]*"|directory: images/node-metal|`, err: "names a directory"},
		{
			name: "two files of one name", edit: `s|files: \[cluster.yaml, |files: [cluster.yaml, Cluster.yaml, |`,
			setup: func(t *testing.T, dir string) {
				copyFile(t, filepath.Join(dir, "cluster.yaml"), filepath.Join(dir, "Cluster.yaml"))
			},
			err: "cluster.yaml and Cluster.yaml both give the MachineConfig name lab-cluster; rename one of them",
		},
		{
			name: "a file named like a MachineConfig", edit: `s|lab-registry|lab-cluster|`,
			err: "the MachineConfig lab-cluster (chalkos.yaml) and cluster.yaml both give the MachineConfig name lab-cluster; rename one of them",
		},
		{name: "a Secret in a nodeTemplate", edit: `s|kind: Network|kind: Secret|;s|networkd.chalkos.dev/v1alpha1|chalkos.dev/v1alpha1|`, err: "nodeTemplate"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := copyFixture(t)
			sedFile(t, filepath.Join(dir, "chalkos.yaml"), c.edit)
			if c.setup != nil {
				c.setup(t, dir)
			}
			fc := loadLab(t, filepath.Join(dir, "chalkos.yaml"))
			if _, err := FromCluster(fc, "chalkos", fileValues{}); err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err %v, want one naming %q", err, c.err)
			}
		})
	}
}

// copyFixture copies testdata/import into a directory of the test.
func copyFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/import")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// sedFile applies each s|re|repl| of edit, split on ";", to the file.
func sedFile(t *testing.T, file, edit string) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, e := range strings.Split(edit, ";") {
		parts := strings.Split(e, "|")
		if len(parts) != 4 || parts[0] != "s" {
			t.Fatalf("edit %q is no s|re|repl|", e)
		}
		text = regexp.MustCompile(parts[1]).ReplaceAllString(text, parts[2])
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A bootstrap client of a file becomes a kubernetes.io/tls Secret of its certificate and key,
// which the Cluster names in its place; one of a Secret stays as it is.
func TestFromClusterBootstrapClientFile(t *testing.T) {
	dir := copyFixture(t)
	sedFile(t, filepath.Join(dir, "chalkos.yaml"), "s|  rotationPolicy: \\{auto: true\\}|  rotationPolicy: {auto: true}\n  bootstrapClients: [{file: {path: bootstrap.pem}}, {secretRef: {name: lab-ops}}]|")
	certPEM, keyPEM := bootstrapPEM(t)
	if err := os.WriteFile(filepath.Join(dir, "bootstrap.pem"), append(slices.Clone(certPEM), keyPEM...), 0o600); err != nil {
		t.Fatal(err)
	}
	im, err := FromCluster(loadLab(t, filepath.Join(dir, "chalkos.yaml")), "chalkos", fileValues{})
	if err != nil {
		t.Fatal(err)
	}
	want := []v1.BootstrapClient{{SecretRef: &v1.LocalRef{Name: "lab-bootstrap-0"}}, {SecretRef: &v1.LocalRef{Name: "lab-ops"}}}
	if got := im.Cluster.Spec.BootstrapClients; !reflect.DeepEqual(got, want) {
		t.Fatalf("bootstrapClients %+v, want %+v", got, want)
	}
	i := slices.IndexFunc(im.Secrets, func(s corev1.Secret) bool { return s.Name == "lab-bootstrap-0" })
	if i < 0 {
		t.Fatalf("no Secret lab-bootstrap-0 among %d", len(im.Secrets))
	}
	s := im.Secrets[i]
	if s.Type != corev1.SecretTypeTLS || !bytes.Equal(s.Data[corev1.TLSCertKey], certPEM) || !bytes.Equal(s.Data[corev1.TLSPrivateKeyKey], keyPEM) ||
		s.Namespace != "chalkos" || s.Labels[v1.LabelCluster] != "lab" {
		t.Fatalf("Secret %s: type %s, labels %v, keys %v", s.Name, s.Type, s.Labels, slices.Sorted(maps.Keys(s.Data)))
	}

	// A file without a key is refused, naming it.
	if err := os.WriteFile(filepath.Join(dir, "bootstrap.pem"), certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := FromCluster(loadLab(t, filepath.Join(dir, "chalkos.yaml")), "chalkos", fileValues{}); err == nil || !strings.Contains(err.Error(), "bootstrap.pem holds no certificate and private key") {
		t.Fatalf("err %v", err)
	}
}

// bootstrapPEM is a self-signed client certificate and its key, in PEM.
func bootstrapPEM(t *testing.T) (cert, key []byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "bootstrap"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}
