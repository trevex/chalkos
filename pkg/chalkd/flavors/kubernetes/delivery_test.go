package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/config"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// clusterDocuments is a worker's set with its Kubernetes and Node documents as chalkd stores
// them, schema defaults filled in.
const clusterDocuments = `
apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: default}
spec:
  endpoint: {endpointRef: {name: api, port: apiserver}}
  domain: cluster.local
  allowSchedulingOnControlPlanes: false
  ipFamilies: [ipv4]
  podCIDRs: {ipv4: 10.244.0.0/16, ipv6: "fd00:10:244::/56"}
  serviceCIDRs: {ipv4: 10.96.0.0/12, ipv6: "fd00:10:96::/112"}
  dnsIPs: {ipv4: null, ipv6: null}
  nodeCIDRMaskSizes: {ipv4: 24, ipv6: 64}
  nodeIP: {validSubnets: [], timeout: 300}
  vip: {endpointRef: null, mode: l2}
  serviceAccount: {maxTokenExpirationSeconds: 3600}
  extraArgs: {etcd: {}, kube-apiserver: {}, kube-controller-manager: {}, kube-scheduler: {}}
  images: ` + kubernetestest.Images + `
---
apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Node
metadata: {name: default}
spec:
  type: worker
  labels: {}
  taints: []
  kubeletExtraArgs: {}
  nodeIP: {addresses: null, validSubnets: null}
  vip: {interface: null}
---
apiVersion: chalkos.dev/v1alpha1
kind: Endpoint
metadata: {name: api}
spec: {host: null, addresses: [10.0.0.10], ports: [{name: apiserver, port: 6443}, {name: chalkd, port: 50000}]}
`

// deliveryFlavor is the Kubernetes flavor of an image whose image.json is kubernetestest.Image,
// with its files in a directory of the test.
func deliveryFlavor(t *testing.T) *Plugin {
	t.Helper()
	root := t.TempDir()
	paths := kubernetestest.Paths(root, root)
	k := newSide(Options{Paths: paths, ImageFile: kubernetestest.ImageFile(paths), ClusterFile: kubernetestest.ClusterFile(root)})
	write(t, k.o.ImageFile, kubernetestest.Image)
	return &Plugin{k: k}
}

func parseDocuments(t *testing.T, text string) config.Documents {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

func TestWriteConfigWritesTheCluster(t *testing.T) {
	p := deliveryFlavor(t)
	if err := p.WriteConfig(parseDocuments(t, clusterDocuments)); err != nil {
		t.Fatal(err)
	}
	c, err := k8s.ReadCluster(p.k.o.ClusterFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != k8s.KindWorker || c.Endpoint != "https://10.0.0.10:6443" || c.DNSIPs.IPv4.String() != "10.96.0.10" || !strings.HasPrefix(c.Images.KubeProxy, "registry.k8s.io/kube-proxy:v1.37.1@sha256:") {
		t.Errorf("cluster = %+v", c)
	}
	// Another cluster replaces it.
	c.Domain = "lab.local"
	if err := p.writeCluster(&c); err != nil {
		t.Fatal(err)
	}
	if got, err := k8s.ReadCluster(p.k.o.ClusterFile); err != nil || got.Domain != "lab.local" {
		t.Errorf("new domain: %+v, %v", got, err)
	}
}

// A set without a Cluster document leaves no cluster file, and says why.
func TestWriteConfigWithoutClusterDocument(t *testing.T) {
	p := deliveryFlavor(t)
	write(t, p.k.o.ClusterFile, "{}")
	docs := parseDocuments(t, "apiVersion: kubernetes.chalkos.dev"+strings.SplitN(clusterDocuments, "---\napiVersion: kubernetes.chalkos.dev", 2)[1])
	if err := p.WriteConfig(docs); err == nil || !strings.Contains(err.Error(), "no Cluster") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(p.k.o.ClusterFile); !os.IsNotExist(err) {
		t.Errorf("kept the cluster file: %v", err)
	}
}

// A slot without documents, an identity alone, has no cluster file; an image without its
// image.json neither.
func TestWriteConfigWithoutSetOrImageRemovesTheCluster(t *testing.T) {
	p := deliveryFlavor(t)
	write(t, p.k.o.ClusterFile, "{}")
	if err := p.WriteConfig(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.k.o.ClusterFile); !os.IsNotExist(err) {
		t.Errorf("without a set: kept the cluster file: %v", err)
	}

	p = deliveryFlavor(t)
	if err := os.Remove(p.k.o.ImageFile); err != nil {
		t.Fatal(err)
	}
	write(t, p.k.o.ClusterFile, "{}")
	if err := p.WriteConfig(parseDocuments(t, clusterDocuments)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.k.o.ClusterFile); !os.IsNotExist(err) {
		t.Errorf("without image.json: kept the cluster file: %v", err)
	}
}

// installIdentity is the identity of the node n1 on a Kubernetes image.
const installIdentity = `{"hostname": "n1", "layers": {"kubernetes": {"nodeName": "n1"}}}`

// planInstall plans an install of the materials for the node with the identity, trusting osCA.
func planInstall(t *testing.T, p *Plugin, ms *nodev1.Materials, osCA string) (flavor.Commit, error) {
	t.Helper()
	return p.Plan(context.Background(), flavor.Planned{Materials: ms, Identity: []byte(installIdentity), OSCA: osCA, Install: true})
}

// osCAPEM is the test OS CA's certificate.
func osCAPEM(t *testing.T) string {
	t.Helper()
	osCA, err := kubernetestest.OSCA()
	if err != nil {
		t.Fatal(err)
	}
	return osCA.Certificate
}

// An install checks the materials alone, against the node and the OS CAs it is installed with, and
// records their kind and, apart from it, their digests on the STATE it lays out, once the
// materials are written there.
func TestPlanInstallChecksTheMaterialsAlone(t *testing.T) {
	p := deliveryFlavor(t)
	// No cluster file exists: an install reads none.
	ms := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	// A material may be named kind: the fact keeps the materials apart from the kind.
	named := &nodev1.Material{Name: "kind", Type: "signing-key", Current: []byte("-----BEGIN PRIVATE KEY-----\nMAQ=\n-----END PRIVATE KEY-----\n")}
	ms.Materials = append(ms.Materials, named)
	c, err := planInstall(t, p, ms, osCAPEM(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.Config != nil || c.Applied != nil || c.State == nil {
		t.Fatalf("commit = %+v, want the materials' fact alone", c)
	}
	state := t.TempDir()
	if err := materials.Write(filepath.Join(state, "materials"), ms); err != nil {
		t.Fatal(err)
	}
	if err := c.State(state); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, "kubernetes", "materials.json")
	var fact struct {
		Kind      string            `json:"kind"`
		Materials map[string]string `json:"materials"`
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &fact); err != nil {
		t.Fatal(err)
	}
	if fact.Kind != k8s.KindWorker || fact.Materials["ca"] != materials.Digest(ms.Materials[0]) || fact.Materials["kind"] != materials.Digest(named) || len(fact.Materials) != 4 {
		t.Errorf("materials.json = %+v", fact)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("materials.json mode = %v, %v; want 0600", info, err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("kubernetes/ mode = %v, %v; want 0700", info, err)
	}

	// A worker's materials for another node are refused: they are consistent in themselves and
	// only wrong for this node.
	if _, err := planInstall(t, p, kubernetestest.Materials(t, k8s.KindWorker, "other"), osCAPEM(t)); rpc.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "is for node") {
		t.Errorf("materials for another node: %v", err)
	}
	// A STATE without materials gets no fact.
	c, err = planInstall(t, p, nil, osCAPEM(t))
	if err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	if err := c.State(empty); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(empty, "kubernetes", "materials.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a STATE without materials got a fact: %v", err)
	}
}

// A delivery replaces every material the node holds, so on a Kubernetes node a set without the
// Kubernetes CA is refused, and no materials replace none.
func TestPlanRefusesAnIncompleteReplacement(t *testing.T) {
	s, _ := kubernetesNode(t, k8s.KindWorker, true)
	ms := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	ms.Materials = slices.DeleteFunc(ms.Materials, func(m *nodev1.Material) bool { return m.Name == "ca" })
	_, err := s.Plan(context.Background(), flavor.Planned{Materials: ms, Identity: []byte(installIdentity), OSCA: osCAPEM(t)})
	if rpc.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "Kubernetes materials: material ca: ") {
		t.Errorf("materials without the CA: %v, want them refused", err)
	}
	if _, err := s.Plan(context.Background(), flavor.Planned{Identity: []byte(installIdentity), OSCA: osCAPEM(t)}); err != nil {
		t.Errorf("no materials: %v", err)
	}
}

// An install refuses materials that do not hold what a node needs and those whose node CA the OS
// CAs do not verify.
func TestPlanInstallRefusesMaterials(t *testing.T) {
	other, err := pki.NewOSCA(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foreignCA, err := pki.NewNodeCA(other, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cp := kubernetestest.Secrets(t, k8s.KindControlPlane, "n1")
	foreign := cp
	foreign.NodeCA = &foreignCA
	w := kubernetestest.Secrets(t, k8s.KindWorker, "n1")
	noKubelet := w
	noKubelet.Kubelet = nil
	for name, tc := range map[string]struct {
		ms   *nodev1.Materials
		want string
	}{
		"invalid":      {&nodev1.Materials{Cluster: "lab", Materials: []*nodev1.Material{{Name: "ca", Type: "x509-ca", Current: []byte("not a certificate")}}}, "ca"},
		"no kubelet":   {kubernetestest.MaterialsOf(noKubelet), "kubelet client certificate"},
		"a foreign CA": {kubernetestest.MaterialsOf(foreign), "the materials' node CA"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := planInstall(t, deliveryFlavor(t), tc.ms, osCAPEM(t)); rpc.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// A delivery refuses a control plane's materials on a node whose Node document says worker.
func TestPlanRefusesMaterialsOfAnotherKind(t *testing.T) {
	s, _ := kubernetesNode(t, k8s.KindWorker, true)
	_, err := s.Plan(context.Background(), flavor.Planned{Materials: kubernetestest.Materials(t, k8s.KindControlPlane, "n1"), Identity: []byte(installIdentity), OSCA: osCAPEM(t)})
	if want := "the materials are a control plane's, but the node's Node document gives it the type worker"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// New OS CAs delivered without materials must verify the node CA the control plane keeps; with
// materials, the delivered node CA is checked instead.
func TestPlanChecksTheKeptNodeCAOnlyWithoutMaterials(t *testing.T) {
	s, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	p := s
	other, err := pki.NewOSCA(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	trust := flavor.Planned{Identity: []byte(installIdentity), OSCA: other.Certificate, Trust: true}
	if _, err := p.Plan(context.Background(), trust); rpc.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "do not verify the node's node CA") {
		t.Errorf("trust without materials: %v, want the kept node CA refused", err)
	}

	k := secretstest.KubernetesSecrets(t, time.Now())
	nodeCA, err := pki.NewNodeCA(other, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	trust.Materials = secretstest.KubernetesMaterials(t, *k, nodeCA, k8s.KindControlPlane, "n1", time.Now())
	c, err := p.Plan(context.Background(), trust)
	if err != nil {
		t.Fatalf("trust with materials of a node CA it verifies: %v", err)
	}
	if c.State == nil {
		t.Error("the materials are not recorded")
	}
}
