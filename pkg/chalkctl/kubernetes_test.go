package chalkctl

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	kubernetesplugin "github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	imagecontract "github.com/trevex/chalkos/pkg/contract"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/install"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/nodeconfig"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk/sdktest"
)

// withKind makes n1 a Kubernetes node of the kind, on an image with Kubernetes.
func withKind(t *testing.T, ta *testApp, kind string) {
	t.Helper()
	ta.writeNode(t, nodeDoc(kind), n1SystemDisk, n1Network)
	writeImageDir(t, filepath.Join(ta.dir, "images", "test-metal"), "test-metal", "metal", testRootHash, true)
	flavorCluster(t, ta.fleetFile, "kubernetes")
	ta.kind = kind
}

func installShare(t *testing.T, ta *testApp) (install.Request, error) {
	t.Helper()
	s := sdktest.Maintenance()
	var got install.Request
	s.InPlace = func(_ context.Context, req install.Request, _ []byte) error { got = req; return nil }
	if ta.kind != "" {
		kubernetesImage(t, s)
	}
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--insecure"}, addr))
	return got, err
}

// installedMaterials are the Kubernetes materials the writers of an install request leave on
// STATE, as the node reads them; ok is false when they leave none.
func installedMaterials(t *testing.T, writers []func(stateDir string) error) (_ kpki.Secrets, ok bool) {
	t.Helper()
	state := t.TempDir()
	for _, write := range writers {
		if err := write(state); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(state, "materials")
	s, err := kpki.ReadSecrets(func(name string) (materials.Files, error) { return materials.Read(dir, name) })
	if errors.Is(err, fs.ErrNotExist) {
		return kpki.Secrets{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return s, true
}

// holdMaterials gives the node n1 of the kind the materials the secrets cut for it.
func holdMaterials(t *testing.T, s *chalkd.Server, secrets clustersecrets.Secrets, kind string) {
	t.Helper()
	kubernetestest.WriteMaterials(t, kubernetesState(s).Paths, secretstest.KubernetesMaterials(t, kubeOf(t, secrets), secretstest.NodeCA(t, secrets), kind, "n1", time.Now()))
}

// declareMaterials has the image the node runs declare the Kubernetes materials.
func declareMaterials(t *testing.T, s *chalkd.Server) {
	t.Helper()
	declared, err := json.Marshal(secretstest.KubernetesDeclarations())
	if err != nil {
		t.Fatal(err)
	}
	sdktest.WriteContract(t, s, imagecontract.SecretsFile, string(declared))
}

func TestInstallSendsShareOfTheNodeKind(t *testing.T) {
	ta := newTestApp(t)
	got, err := installShare(t, ta)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := installedMaterials(t, got.State); ok {
		t.Error("a node whose image has no Kubernetes got materials")
	}

	withKind(t, ta, k8s.KindWorker)
	if got, err = installShare(t, ta); err != nil {
		t.Fatal(err)
	}
	share, ok := installedMaterials(t, got.State)
	if !ok || share.Kind() != "worker" || share.Node() != "n1" || share.CA.Key != "" || share.CA.Certificate != kubeOf(t, ta.secrets).CA.Certificate {
		t.Errorf("worker materials for %q of kind %s", share.Node(), share.Kind())
	}

	withKind(t, ta, k8s.KindControlPlane)
	if got, err = installShare(t, ta); err != nil {
		t.Fatal(err)
	}
	if share, ok = installedMaterials(t, got.State); !ok || share.Kind() != "controlplane" || share.CA != kubeOf(t, ta.secrets).CA {
		t.Errorf("control-plane materials: %v", ok)
	}
}

// kubernetesNode is an installed worker node whose Kubernetes side reports the node
// ready.
func kubernetesNode(t *testing.T, ta *testApp) (*chalkd.Server, *fakeRunner) {
	t.Helper()
	return kubernetesNodeWith(t, ta, kubernetesplugin.Options{})
}

// kubernetesNodeWith is kubernetesNode with the Kubernetes side o sets up. The paths and the
// hooks o leaves nil are kubernetesNode's.
func kubernetesNodeWith(t *testing.T, ta *testApp, o kubernetesplugin.Options) (*chalkd.Server, *fakeRunner) {
	t.Helper()
	s, r := installedNode(t, ta, nil)
	root := t.TempDir()
	o.Paths = knode.Paths{
		StateDir: filepath.Join(s.Paths.StateDir, "kubernetes"),
		Cluster:  filepath.Join(root, "cluster.json"),
		NodeFile: filepath.Join(root, "node.json"),
		RunDir:   filepath.Join(root, "run"),
	}
	if o.Hooks.Node == nil {
		o.Hooks.Node = func(context.Context) (*corev1.Node, error) {
			return &corev1.Node{Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}, nil
		}
	}
	if o.Hooks.Pods == nil {
		o.Hooks.Pods = kubernetestest.NoPods
	}
	if o.Hooks.APIClient == nil {
		// The API server keeps no objects.
		o.Hooks.APIClient = func(k8s.Cluster, kpki.Secrets) (kubernetes.Interface, error) { return fake.NewClientset(), nil }
	}
	if o.Hooks.CheckControlPlane == nil {
		// The control plane runs with the certificates the node holds.
		o.Hooks.CheckControlPlane = func(context.Context, k8s.Cluster, kpki.Secrets) error { return nil }
	}
	o.ImageFile = imageJSON(t)
	o.ClusterFile = o.Paths.Cluster
	k := kubernetesplugin.New(s, o)
	s.Plugins = chalkdtest.Plugins(t, s, imageflavor.Kubernetes, k)
	writeEffects(t, s)
	s.HookTable = kubernetestest.HookTable(t, filepath.Join("..", ".."))
	// The loops a test started would run on against its removed files until the test binary ends.
	t.Cleanup(k.Stop)
	// The loader has the Kubernetes flavor write the cluster file.
	s.Loader.Writer, _ = flavor.Active[nodeconfig.Writer](s.Plugins)
	// The cluster file chalkd writes from the node's config.
	writeFile(t, kubernetesState(s).Cluster, clusterFile(t, "worker"))
	// The facts the kubelet's restart rules read, as the image declares them.
	sdktest.WriteContract(t, s, imagecontract.FactsFile, `{"recorded": {"file": "`+filepath.Join(s.Paths.StateDir, "storage", "storage.json")+`"},
	  "materials": {"file": "`+kubernetesState(s).MaterialsFact()+`", "fields": ["kind", "materials"]},
	  "cluster": {"file": "`+kubernetesState(s).Cluster+`"}}`)
	return s, r
}

// config apply delivers a node's materials when it lacks them, and with --materials fresh leaves
// even when it holds them; otherwise the node keeps its own.
func TestApplyConfigDeliversMaterials(t *testing.T) {
	ta := newTestApp(t)
	withKind(t, ta, k8s.KindWorker)
	s, r := kubernetesNode(t, ta)
	declareMaterials(t, s)
	addr := ta.startNode(t, s)

	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	first, err := kubernetesState(s).ReadSecrets()
	if err != nil || first.Node() != "n1" {
		t.Fatalf("materials on the node: %v", err)
	}
	if !slices.Contains(r.calls, "systemctl restart chalkos-kubernetes.service kubelet.service") {
		t.Errorf("node ran %v", r.calls)
	}

	// The node holds them now, so they go again only with --materials.
	r.calls = nil
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(r.calls, "systemctl restart chalkos-kubernetes.service kubelet.service") {
		t.Error("config apply of materials the node holds restarted the kubelet")
	}
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--materials"}, addr)); err != nil {
		t.Fatal(err)
	}
	if fresh, err := kubernetesState(s).ReadSecrets(); err != nil || fresh.Kubelet.Certificate == first.Kubelet.Certificate {
		t.Errorf("--materials delivered no fresh kubelet certificate: %v", err)
	}
}

// config apply delivers the materials a node holds again while it reports granted units pending,
// which restarts them; it delivers nothing once none is.
func TestApplyConfigDeliversMaterialsToPendingUnits(t *testing.T) {
	ta := newTestApp(t)
	withKind(t, ta, k8s.KindWorker)
	s, r := kubernetesNode(t, ta)
	d := secretstest.KubernetesDeclarations()
	d.GrantTo = map[string][]string{"demo.service": {"kubeletClient"}}
	declared, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	sdktest.WriteContract(t, s, imagecontract.SecretsFile, string(declared))
	writeFile(t, filepath.Join(ta.dir, "images", "test-metal", materials.File), string(declared))
	addr := ta.startNode(t, s)
	r.setUnitStates("Names=demo.service\nActiveState=inactive\nInactiveExitTimestamp=\n")
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	certificate := func() string {
		sec, err := kubernetesState(s).ReadSecrets()
		if err != nil {
			t.Fatal(err)
		}
		return sec.Kubelet.Certificate
	}
	first := certificate()
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if certificate() != first {
		t.Fatal("config apply delivered materials to a node that holds them and reports no pending unit")
	}
	r.setUnitStates("Names=demo.service\nActiveState=failed\nInactiveExitTimestamp=\n")
	r.calls = nil
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if certificate() == first || !slices.Contains(r.calls, "systemctl restart demo.service") {
		t.Errorf("config apply to a node with demo.service pending ran %v, want its materials delivered and demo.service restarted", r.calls)
	}
}

// The kubeconfig's server is the cluster's endpoint: the Endpoint's host when it has one, its
// first address otherwise.
func TestKubeconfigServerFromEndpoint(t *testing.T) {
	for _, tc := range []struct{ host, want string }{
		{"", "https://10.0.0.10:6443"},
		{"host: k8s.example.com, ", "https://k8s.example.com:6443"},
	} {
		ta := newTestApp(t)
		flavorCluster(t, ta.fleetFile, "kubernetes")
		writeFile(t, filepath.Join(ta.dir, "cluster.yaml"), testClusterDoc+"---\n"+strings.Replace(testEndpointYAML, "spec: {", "spec: {"+tc.host, 1))
		out := filepath.Join(ta.dir, "kubeconfig")
		if err := ta.run(context.Background(), []string{"kubeconfig", "--fleet", ta.fleetFile, "--out", out, "--ttl", "1h"}); err != nil {
			t.Fatal(err)
		}
		if got := readKubeconfig(t, out).Clusters[0].Cluster.Server; got != tc.want {
			t.Errorf("server = %s, want %s", got, tc.want)
		}
	}
}

func TestKubeconfig(t *testing.T) {
	ta := newTestApp(t)
	flavorCluster(t, ta.fleetFile, "kubernetes")
	out := filepath.Join(ta.dir, "kubeconfig")
	args := []string{"kubeconfig", "--fleet", ta.fleetFile, "--out", out, "--server", "https://127.0.0.1:16443", "--ttl", "1h"}
	if err := ta.run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("kubeconfig: %v, %v", info, err)
	}
	kc := readKubeconfig(t, out)
	c := kc.Clusters[0]
	if c.Name != "lab" || c.Cluster.Server != "https://127.0.0.1:16443" || c.Cluster.ServerName != "10.0.0.10" {
		t.Errorf("cluster = %+v", c)
	}
	cert, err := pki.ParseCertificate(kc.Users[0].User.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := pki.ParseCertificate([]byte(kubeOf(t, ta.secrets).CA.Certificate))
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Errorf("admin certificate: %v", err)
	}
	if !slices.Equal(cert.Subject.Organization, []string{"chalkos:cluster-admins"}) || cert.NotAfter.Sub(cert.NotBefore).Hours() > 2 {
		t.Errorf("admin certificate %v until %v", cert.Subject, cert.NotAfter)
	}
	if err := ta.run(context.Background(), args); err == nil || !strings.Contains(err.Error(), "exists; pass --overwrite to replace it") {
		t.Errorf("an existing kubeconfig: %v, want a refusal naming --overwrite", err)
	}
	// --overwrite replaces the file with a new one of its owner alone.
	if err := os.Chmod(out, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ta.run(context.Background(), append(args, "--overwrite")); err != nil {
		t.Fatalf("--overwrite: %v", err)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("kubeconfig after --overwrite: %v, %v; want mode 0600", info, err)
	}
	if again := readKubeconfig(t, out).Users[0].User.Certificate; string(again) == string(kc.Users[0].User.Certificate) {
		t.Error("--overwrite kept the old admin certificate")
	}
	// A missing directory is created for the owner alone.
	nested := filepath.Join(ta.dir, "new", "kubeconfig")
	if err := ta.run(context.Background(), []string{"kubeconfig", "--fleet", ta.fleetFile, "--out", nested, "--overwrite"}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Dir(nested)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the new directory: %v, %v; want mode 0700", info, err)
	}
	// Without --ttl the certificate lasts a day.
	cert, err = pki.ParseCertificate(readKubeconfig(t, nested).Users[0].User.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Until(cert.NotAfter).Round(time.Hour); got != 24*time.Hour {
		t.Errorf("the default admin certificate lasts %v, want 24h", got)
	}
}

// TestKubeconfigContext names the kubeconfig's cluster, user and context as --context says; an
// empty --context is refused.
func TestKubeconfigContext(t *testing.T) {
	ta := newTestApp(t)
	flavorCluster(t, ta.fleetFile, "kubernetes")
	out := filepath.Join(ta.dir, "kubeconfig")
	if err := ta.run(context.Background(), []string{"kubeconfig", "--fleet", ta.fleetFile, "--out", out, "--context", "home"}); err != nil {
		t.Fatal(err)
	}
	const want = "home"
	kc := readKubeconfig(t, out)
	if len(kc.Clusters) != 1 || kc.Clusters[0].Name != want || len(kc.Users) != 1 || kc.Users[0].Name != want ||
		len(kc.Contexts) != 1 || kc.Contexts[0].Name != want || kc.Contexts[0].Context.Cluster != want ||
		kc.Contexts[0].Context.User != want || kc.Current != want {
		t.Errorf("kubeconfig names %+v, %+v, %+v, %q; want %s", kc.Clusters, kc.Users, kc.Contexts, kc.Current, want)
	}
	err := ta.run(context.Background(), []string{"kubeconfig", "--fleet", ta.fleetFile, "--out", "-", "--context", ""})
	if err == nil || !strings.Contains(err.Error(), "--context") {
		t.Errorf("kubeconfig --context '': %v", err)
	}
}

// TestKubeconfigNeedsAnEndpoint refuses a cluster whose nodes' Cluster documents name no
// endpoint, as there is none to point clients at, and a cluster without nodes, whose shared
// files' Cluster document no node holds.
func TestKubeconfigNeedsAnEndpoint(t *testing.T) {
	ta := newTestApp(t)
	flavorCluster(t, ta.fleetFile, "kubernetes")
	writeFile(t, filepath.Join(ta.dir, "cluster.yaml"), "")
	err := ta.run(context.Background(), []string{"kubeconfig", "--fleet", ta.fleetFile, "--out", "-"})
	if err == nil || !strings.Contains(err.Error(), "no Cluster document of the cluster lab names an endpoint") {
		t.Errorf("kubeconfig without an endpoint = %v", err)
	}
	ta = newTestApp(t)
	writeFile(t, ta.fleetFile, strings.SplitAfter(testFleetYAML, "files: [cluster.yaml]}\n")[0])
	flavorCluster(t, ta.fleetFile, "kubernetes")
	err = ta.run(context.Background(), []string{"kubeconfig", "--fleet", ta.fleetFile, "--out", "-"})
	if err == nil || !strings.Contains(err.Error(), "no Cluster document of the cluster lab names an endpoint") {
		t.Errorf("kubeconfig of a cluster without nodes = %v", err)
	}
}

func TestStatusShowsKubernetes(t *testing.T) {
	ta := newTestApp(t)
	withKind(t, ta, k8s.KindWorker)
	s, _ := kubernetesNode(t, ta)
	declareMaterials(t, s)
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "kubernetes worker: no materials") {
		t.Errorf("status without share = %q", ta.stdout)
	}
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--materials"}, addr)); err != nil {
		t.Fatal(err)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "kubernetes worker: preparing") {
		t.Errorf("status before the preparation = %q", ta.stdout)
	}
	ta.stdout.Reset()
	// The address the node's preparation picks once it has a share, and its marker.
	writeFile(t, kubernetesState(s).NodeIP(), "10.0.0.11\n")
	writeFile(t, kubernetesState(s).PreparedMarker(), "")
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "kubernetes worker: joined, node ready: True") {
		t.Errorf("status = %q", ta.stdout)
	}
}

func TestBootstrapNeedsControlPlane(t *testing.T) {
	ta := newTestApp(t)
	withKind(t, ta, k8s.KindWorker)
	s, _ := kubernetesNode(t, ta)
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"bootstrap", "n1"}, addr)); err == nil || !strings.Contains(err.Error(), "not a control-plane node") {
		t.Errorf("err = %v, want a refusal for a worker", err)
	}
	// A control-plane node whose image lacks the Kubernetes flavor: the node refuses.
	withKind(t, ta, k8s.KindControlPlane)
	plain, _ := installedNode(t, ta, []byte(`{}`))
	addr = ta.startNode(t, plain)
	if err := ta.run(context.Background(), ta.args([]string{"bootstrap", "n1"}, addr)); err == nil || !strings.Contains(err.Error(), "the kubernetes flavor is not in this image") {
		t.Errorf("err = %v, want the node's refusal", err)
	}
}

// TestKubeconfigTrustsBothCAs checks that a kubeconfig issued while the Kubernetes CAs rotate
// trusts both, so it keeps verifying the API server once the new CA issues its certificate, and
// that its client certificate comes from the new CA once every node accepts it, so the finish
// does not refuse it.
func TestKubeconfigTrustsBothCAs(t *testing.T) {
	ta := newTestApp(t)
	flavorCluster(t, ta.fleetFile, "kubernetes")
	ta.beginRotation(t, clustersecrets.Target{Cluster: "lab", Name: "cas"})
	issue := func() (ca []byte, client *x509.Certificate) {
		t.Helper()
		out := filepath.Join(t.TempDir(), "kubeconfig")
		if err := ta.run(context.Background(), []string{"kubeconfig", "--fleet", ta.fleetFile, "--out", out}); err != nil {
			t.Fatal(err)
		}
		kc := readKubeconfig(t, out)
		cert, err := pki.ParseCertificate(kc.Users[0].User.Certificate)
		if err != nil {
			t.Fatal(err)
		}
		return kc.Clusters[0].Cluster.CA, cert
	}
	old, _ := pki.ParseCertificate([]byte(kubeOf(t, ta.secrets).CA.Certificate))
	next, _ := pki.ParseCertificate([]byte(ta.secrets.Clusters["lab"].Materials["ca"].Next.Certificate))

	ca, cert := issue()
	if string(ca) != kubeOf(t, ta.secrets).CABundle() || strings.Count(string(ca), "BEGIN") != 2 {
		t.Error("the kubeconfig does not trust both Kubernetes CAs")
	}
	// Until every node accepts the new CA, the API server may not trust it yet.
	if cert.CheckSignatureFrom(old) != nil {
		t.Error("before the accept phase is applied, the client certificate is not of the issuing CA")
	}
	ta.secrets.Clusters["lab"].Rotation.Applied = true
	data, _ := ta.secrets.Encode()
	writeFile(t, filepath.Join(ta.dir, "secrets.json"), string(data))
	if _, cert := issue(); cert.CheckSignatureFrom(next) != nil {
		t.Error("once the accept phase is applied, the client certificate is not of the new CA")
	}
}

// testKubeconfig is the part of a kubeconfig the tests read.
type testKubeconfig struct {
	Clusters []struct {
		Name    string `json:"name"`
		Cluster struct {
			Server     string `json:"server"`
			ServerName string `json:"tls-server-name"`
			CA         []byte `json:"certificate-authority-data"`
		} `json:"cluster"`
	} `json:"clusters"`
	Users []struct {
		Name string `json:"name"`
		User struct {
			Certificate []byte `json:"client-certificate-data"`
		} `json:"user"`
	} `json:"users"`
	Contexts []struct {
		Name    string `json:"name"`
		Context struct {
			Cluster string `json:"cluster"`
			User    string `json:"user"`
		} `json:"context"`
	} `json:"contexts"`
	Current string `json:"current-context"`
}

// readKubeconfig reads the kubeconfig at path.
func readKubeconfig(t *testing.T, path string) testKubeconfig {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var kc testKubeconfig
	if err := json.Unmarshal(data, &kc); err != nil {
		t.Fatal(err)
	}
	return kc
}

// chalkctl cuts a node's materials by its fleet image's declarations, never by those the node
// reports: a node that claims the Kubernetes CA's key and an admin certificate gets nothing.
func TestApplyConfigCutsByTheFleetImage(t *testing.T) {
	ta := newTestApp(t)
	withKind(t, ta, k8s.KindWorker)
	s, _ := kubernetesNode(t, ta)
	greedy := secretstest.KubernetesDeclarations()
	greedy.Leaves["admin"] = materials.LeafSpec{From: "ca", Subject: materials.Subject{CommonName: "'admin'", Organizations: []string{"system:masters"}}, Usages: []string{"client"}, Lifetime: "1y"}
	greedy.Shares = append(greedy.Shares, materials.Share{To: "true", Key: []string{"ca"}, Leaves: []string{"admin"}})
	data, err := json.Marshal(greedy)
	if err != nil {
		t.Fatal(err)
	}
	sdktest.WriteContract(t, s, imagecontract.SecretsFile, string(data))
	addr := ta.startNode(t, s)
	err = ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--materials"}, addr))
	if want := "n1 runs an image whose declarations differ from its pool's image; finish the upgrade first"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("config apply = %v, want %q", err, want)
	}
	if _, err := kubernetesState(s).ReadSecrets(); !errors.Is(err, knode.ErrNoMaterials) {
		t.Errorf("the node holds materials: %v", err)
	}
}

// A node that holds materials of a newer store version than the secrets file's gets none of an
// older file's, and a delivery on trial needs the node to hold its current materials.
func TestApplyConfigRefusesStaleMaterials(t *testing.T) {
	ta := newTestApp(t)
	withKind(t, ta, k8s.KindWorker)
	s, _ := kubernetesNode(t, ta)
	declareMaterials(t, s)
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--try", "1m"}, addr))
	if want := "n1 does not hold its current materials; deliver them first with chalkctl config apply n1 --materials"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("config apply --try = %v, want %q", err, want)
	}
	newer := secretstest.KubernetesMaterials(t, kubeOf(t, ta.secrets), secretstest.NodeCA(t, ta.secrets), k8s.KindWorker, "n1", time.Now())
	newer.StoreVersion = ta.secrets.StoreVersion + 5
	kubernetestest.WriteMaterials(t, kubernetesState(s).Paths, newer)
	err = ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--materials"}, addr))
	if want := fmt.Sprintf("n1 holds materials of store version %d, newer than the secrets file's %d; use the current secrets file", newer.StoreVersion, ta.secrets.StoreVersion); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("config apply = %v, want %q", err, want)
	}
}

// A dry run hands the node no materials, although chalkctl cuts them and checks them as for a
// delivery, and --ignore-readiness, which delivers config alone, needs the node to hold its current
// materials.
func TestApplyConfigDryRunAndIgnoreReadinessCarryNoMaterials(t *testing.T) {
	ta := newTestApp(t)
	withKind(t, ta, k8s.KindWorker)
	s, _ := kubernetesNode(t, ta)
	declareMaterials(t, s)
	addr := ta.startNode(t, s)
	var mu sync.Mutex
	var carried []bool
	ta.setWrap(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == nodev1connect.NodeServiceApplyConfigProcedure {
				body, err := io.ReadAll(r.Body)
				var req nodev1.ApplyConfigRequest
				if err == nil {
					err = proto.Unmarshal(body, &req)
				}
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				mu.Lock()
				carried = append(carried, req.Materials != nil)
				mu.Unlock()
				r.Body = io.NopCloser(bytes.NewReader(body))
			}
			next.ServeHTTP(w, r)
		})
	})
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--dry-run"}, addr)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if !slices.Equal(carried, []bool{false}) {
		t.Errorf("the dry run's requests carried materials: %v", carried)
	}
	mu.Unlock()

	err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--ignore-readiness"}, addr))
	if want := "n1 does not hold its current materials, and --ignore-readiness delivers config alone; deliver them first with chalkctl config apply n1 --materials"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("config apply --ignore-readiness = %v, want %q", err, want)
	}
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--materials"}, addr)); err != nil {
		t.Fatal(err)
	}
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--ignore-readiness"}, addr)); err != nil {
		t.Errorf("config apply --ignore-readiness with the materials current: %v", err)
	}
}
