package chalkctl

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/fleet"
	"github.com/trevex/chalkos/pkg/install"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/schema/schematest"
	"github.com/trevex/chalkos/pkg/sdk/sdktest"
)

// testFleetYAML is the fleet documents of the test cluster lab: n1 at 10.0.0.11, of cluster.yaml
// and nodes/n1.yaml, running the image test-metal, the directory images/test-metal. Its last
// lines are the nodes of its pool lab, so a test adds a node with a line after them.
const testFleetYAML = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: lab}
spec:
  images:
    test-metal: {source: {directory: images/test-metal}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec: {files: [cluster.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: StaticMachinePool
metadata: {name: lab}
spec:
  clusterRef: {name: lab}
  imageName: test-metal
  nodes:
    n1: {address: 10.0.0.11, files: [nodes/n1.yaml]}
`

// flavorCluster gives the Cluster lab of the fleet documents at path, as testFleetYAML writes it,
// the flavor.
func flavorCluster(t *testing.T, path, flavor string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const plain = "kind: Cluster\nmetadata: {name: lab}\nspec: {files: [cluster.yaml]}\n"
	if strings.Contains(string(data), "spec: {flavor: "+flavor+", files: [cluster.yaml]}") {
		return
	}
	if !strings.Contains(string(data), plain) {
		t.Fatalf("%s holds no Cluster lab of testFleetYAML", path)
	}
	writeFile(t, path, strings.Replace(string(data), plain, "kind: Cluster\nmetadata: {name: lab}\nspec: {flavor: "+flavor+", files: [cluster.yaml]}\n", 1))
}

// loadAt loads the cluster of the fleet documents at path, as a command with --fleet path
// does.
func (a *app) loadAt(ctx context.Context, path string) (*cluster, error) {
	return a.loadCluster(ctx, flavor.ClusterFlags{Fleet: path})
}

// testClusterYAML is the cluster's Kubernetes Cluster document, of the kind's defaults and the
// endpoint https://10.0.0.10:6443, and the Endpoint it references, which the nodes share.
const testClusterYAML = testClusterDoc + "---\n" + testEndpointYAML

// testClusterDoc is the Cluster document of testClusterYAML alone.
const testClusterDoc = `apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: default}
spec:
  endpoint: {endpointRef: {name: api, port: apiserver}}
  images: ` + kubernetestest.Images + "\n"

// testEndpointYAML is the Endpoint api at 10.0.0.10 with the ports apiserver and chalkd.
const testEndpointYAML = `apiVersion: chalkos.dev/v1alpha1
kind: Endpoint
metadata: {name: api}
spec: {addresses: [10.0.0.10], ports: [{name: apiserver, port: 6443}, {name: chalkd, port: 50000}]}
`

// testFlannelYAML is a Flannel document that takes VXLAN from n1's network alone.
const testFlannelYAML = "---\napiVersion: kubernetes.chalkos.dev/v1alpha1\nkind: Flannel\nmetadata: {name: default}\nspec: {vxlanSourceSubnets: [10.0.0.0/24]}\n"

// closeVXLAN adds testFlannelYAML to the cluster.yaml in dir, so validate warns of no open VXLAN.
func closeVXLAN(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "cluster.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data)+testFlannelYAML)
}

// n1's documents: its system disk of serial chalk-target and its static address.
const (
	n1SystemDisk = "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {serial: chalk-target}}\n"
	n1Network    = "apiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-uplink}\nspec: {network: {address: [10.0.0.11/24]}}\n"
)

// testRootHash is the root hash of the test image directory's metadata.json.
var testRootHash = strings.Repeat("ab", 32)

// writeFleet writes the test cluster's fleet documents into dir, with n1 of the documents given or
// else of n1SystemDisk and n1Network, and returns the path of the fleet documents.
func writeFleet(t *testing.T, dir string, docs ...string) string {
	t.Helper()
	if len(docs) == 0 {
		docs = []string{n1SystemDisk, n1Network}
	}
	writeFile(t, filepath.Join(dir, "chalkos.yaml"), testFleetYAML)
	writeFile(t, filepath.Join(dir, "cluster.yaml"), testClusterYAML)
	writeFile(t, filepath.Join(dir, "nodes", "n1.yaml"), strings.Join(docs, "---\n"))
	writeImageDir(t, filepath.Join(dir, "images", "test-metal"), "test-metal", "metal", testRootHash, false)
	return filepath.Join(dir, "chalkos.yaml")
}

// writeImageDir writes what chalkctl reads of an image directory besides the image itself:
// metadata.json of the name, platform and root hash, the fixture schemas, and with kubernetes
// the Kubernetes flavor and facts of an image with Kubernetes.
func writeImageDir(t *testing.T, dir, name, platform, rootHash string, kubernetes bool) {
	t.Helper()
	if kubernetes {
		writeFile(t, filepath.Join(dir, "facts", "kubernetes.json"), testImageJSON)
		declared, err := json.Marshal(secretstest.KubernetesDeclarations())
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, materials.File), string(declared))
	}
	flavor := ""
	if kubernetes {
		flavor = "kubernetes"
	}
	writeFile(t, filepath.Join(dir, "metadata.json"), fmt.Sprintf(`{"schemaVersion": 0, "id": "chalkos", "name": %q, "platform": %q, "flavor": %q, "rootHash": %q, "kinds": []}`, name, platform, flavor, rootHash))
	schematest.Copy(t, filepath.Join(dir, "schemas"), sdktest.Schemas...)
}

// TestValidate checks each node's config against the schemas of its image's directory, without a
// secrets file or a node, and names every node whose config is invalid.
func TestValidate(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeFleet(t, ta.dir)
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err != nil {
		t.Fatal(err)
	}
	if want := "n1: valid for the image test-metal (test-metal on metal, root hash abababababab), config "; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout = %q, want %q", ta.stdout, want)
	}
	// n2's Network misspells a key.
	writeFile(t, path, testFleetYAML+"    n2: {address: 10.0.0.12, files: [nodes/n2.yaml]}\n")
	writeFile(t, filepath.Join(ta.dir, "nodes", "n2.yaml"), strings.Join([]string{
		n1SystemDisk,
		"apiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-uplink}\nspec: {network: {gatway: 10.0.0.1}}\n",
	}, "---\n"))
	ta.stdout.Reset()
	err := ta.run(context.Background(), []string{"validate", "--fleet", path})
	if err == nil || !strings.Contains(err.Error(), "the config of 1 node is invalid") || !strings.Contains(err.Error(), "\nnode n2: ") || !strings.Contains(err.Error(), "gatway") {
		t.Errorf("validate = %v, want n2's misspelled key named", err)
	}
	if !strings.Contains(ta.stdout.String(), "n1: valid") {
		t.Errorf("stdout = %q, want n1 valid all the same", ta.stdout)
	}
	// -o json prints each node's result, and fails the same.
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path, "-o", "json"}); err == nil {
		t.Error("validate -o json of an invalid config passed")
	}
	var v validation
	if err := json.Unmarshal(ta.stdout.Bytes(), &v); err != nil {
		t.Fatalf("%v:\n%s", err, ta.stdout)
	}
	if n := v.Nodes; len(n) != 2 || n[0].Node != "n1" || !n[0].Valid || n[0].Image != "test-metal" || n[0].RootHash != testRootHash || len(n[0].ConfigVersion) == 0 ||
		n[1].Node != "n2" || n[1].Valid || !strings.Contains(n[1].Error, "gatway") {
		t.Errorf("validate -o json =\n%s", ta.stdout)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"validate", "n1", "n1", "--fleet", path}); err != nil || strings.Count(ta.stdout.String(), "n1: valid") != 1 {
		t.Errorf("validate n1 twice: %v, %q, want n1 checked once", err, ta.stdout)
	}
	// An unknown node is a usage error, before any node is checked.
	ta.stdout.Reset()
	if got := ta.execute(context.Background(), "validate", "n1", "n9", "--fleet", path); got != 2 || strings.Contains(ta.stdout.String(), "n1: valid") || !strings.Contains(ta.stderr.String(), "has no node n9") {
		t.Errorf("validate n1 n9 exits with %d, stdout %q, stderr %q", got, ta.stdout, ta.stderr)
	}
}

// TestValidateUnparsableNodeFile: a node whose own file does not parse passes the flavors' check
// of the fleet documents, which skips it, and validate names it as that node's failure, checks the
// other node all the same and exits nonzero.
func TestValidateUnparsableNodeFile(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeFleet(t, ta.dir)
	writeFile(t, path, testFleetYAML+"    n2: {address: 10.0.0.12, files: [nodes/n2.yaml]}\n")
	writeFile(t, filepath.Join(ta.dir, "nodes", "n2.yaml"), "kind: [\n")
	if got := ta.execute(context.Background(), "validate", "--fleet", path); got != 1 {
		t.Errorf("validate exits with %d, want 1", got)
	}
	if want := "the config of 1 node is invalid:\nnode n2: nodes/n2.yaml: "; !strings.Contains(ta.stderr.String(), want) {
		t.Errorf("stderr = %q, want %q", ta.stderr, want)
	}
	if !strings.Contains(ta.stdout.String(), "n1: valid") {
		t.Errorf("stdout = %q, want n1 valid all the same", ta.stdout)
	}
}

// TestValidateNamesASharedErrorOnce: a broken file the nodes share is the same error for each,
// which validate prints once with the nodes it is the error of.
func TestValidateNamesASharedErrorOnce(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeFleet(t, ta.dir)
	writeFile(t, path, testFleetYAML+"    n2: {address: 10.0.0.12, files: [nodes/n1.yaml]}\n")
	writeFile(t, filepath.Join(ta.dir, "cluster.yaml"), "kind: [\n")
	err := ta.run(context.Background(), []string{"validate", "--fleet", path})
	if err == nil || !strings.HasPrefix(err.Error(), "the config of 2 nodes is invalid:\nnodes n1, n2: cluster.yaml: ") || strings.Count(err.Error(), "\n") != 1 {
		t.Errorf("validate = %v, want the broken cluster.yaml named once for n1 and n2", err)
	}
}

// TestValidateWarnsOfUnencryptedState warns of a node whose SystemDisk leaves STATE, which
// holds the node's keys and secrets, unencrypted, and of no other.
func TestValidateWarnsOfUnencryptedState(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	unencrypted := strings.Replace(n1SystemDisk, "spec: {disk: {serial: chalk-target}}", "spec: {disk: {serial: chalk-target}, encryption: {mode: none}}", 1)
	path := writeFleet(t, ta.dir, unencrypted, n1Network)
	closeVXLAN(t, ta.dir)
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err != nil {
		t.Fatal(err)
	}
	if want := "warning: node n1: its SystemDisk's encryption.mode is none, so STATE, which holds the node's keys and secrets, is not encrypted\n"; ta.stderr.String() != want {
		t.Errorf("stderr = %q, want %q", ta.stderr, want)
	}
	if !strings.Contains(ta.stdout.String(), "n1: valid") {
		t.Errorf("stdout = %q, want n1 valid", ta.stdout)
	}
	ta.stderr.Reset()
	path = writeFleet(t, ta.dir)
	closeVXLAN(t, ta.dir)
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err != nil {
		t.Fatal(err)
	}
	if ta.stderr.Len() != 0 {
		t.Errorf("stderr = %q for an encrypted STATE, want nothing", ta.stderr)
	}
}

// TestValidateWarnsOfOpenVXLAN warns of flannel's VXLAN taken from any source and suggests the
// network of n1's static address; a Flannel document with vxlanSourceSubnets draws no warning.
func TestValidateWarnsOfOpenVXLAN(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeFleet(t, ta.dir)
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err != nil {
		t.Fatal(err)
	}
	if want := "warning: Flannel: vxlanSourceSubnets is empty, so every node takes flannel's VXLAN from any source, " +
		"and any host that reaches a node can send it pod traffic from forged pod addresses; set it to the networks of the " +
		"nodes' addresses, such as vxlanSourceSubnets: [10.0.0.0/24], which covers the addresses the fleet documents give\n"; ta.stderr.String() != want {
		t.Errorf("stderr = %q, want %q", ta.stderr, want)
	}
	ta.stderr.Reset()
	closeVXLAN(t, ta.dir)
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err != nil {
		t.Fatal(err)
	}
	if ta.stderr.Len() != 0 {
		t.Errorf("stderr = %q with vxlanSourceSubnets, want nothing", ta.stderr)
	}
}

// TestValidateTheCluster refuses fleet documents whose nodes hold different Cluster specs, as every
// delivery does before it reaches a node.
func TestValidateTheCluster(t *testing.T) {
	dir := t.TempDir()
	path := writeFleet(t, dir)
	// cluster.yaml holds nothing; n1 and n2 each get a Cluster document of another endpoint.
	writeFile(t, filepath.Join(dir, "cluster.yaml"), "")
	cluster := "apiVersion: kubernetes.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: default}\nspec: {endpoint: {endpointRef: {name: api, port: apiserver}}, domain: %s, images: " + kubernetestest.Images + "}\n---\n" + testEndpointYAML
	writeFile(t, filepath.Join(dir, "nodes", "n1.yaml"), strings.Join([]string{n1SystemDisk, fmt.Sprintf(cluster, "a.local")}, "---\n"))
	writeFile(t, filepath.Join(dir, "nodes", "n2.yaml"), strings.Join([]string{n1SystemDisk, fmt.Sprintf(cluster, "b.local")}, "---\n"))
	writeFile(t, path, testFleetYAML+"    n2: {address: 10.0.0.12, files: [nodes/n2.yaml]}\n")
	ta := newTestApp(t)
	for _, args := range [][]string{{"validate", "n1"}, {"config", "apply", "n1"}} {
		if err := ta.run(context.Background(), append(args, "--fleet", path)); err == nil || !strings.Contains(err.Error(), `the nodes hold different Cluster specs: spec.domain is "a.local" on n1, "b.local" on n2`) {
			t.Errorf("%s of nodes of different Cluster specs = %v", args[0], err)
		}
	}
}

// TestValidateRefusesAKeyNoCredentialCanCarry refuses a secretRef whose key could not name the
// credential file the node writes for it, as the node does.
func TestValidateRefusesAKeyNoCredentialCanCarry(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	secret := "apiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: ghcr}\nspec: {data: {\"a/b\": token}}\n"
	registry := "apiVersion: oci.chalkos.dev/v1alpha1\nkind: Registry\nmetadata: {name: ghcr}\nspec: {host: ghcr.io, username: bot, password: {secretRef: {name: ghcr, key: a/b}}}\n"
	path := writeFleet(t, ta.dir, n1SystemDisk, n1Network, secret, registry)
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err == nil || !strings.Contains(err.Error(), `key "a/b" of Secret "ghcr" cannot name a credential`) {
		t.Errorf("validate of a key with a slash = %v", err)
	}
}

// TestValidateKubernetes checks a Kubernetes node's config against its image's image.json as the
// node does, and names a node whose image directory holds no image.
func TestValidateKubernetes(t *testing.T) {
	ta := newTestApp(t)
	path := writeNodes(t, ta.dir, []testNode{{"cp1", kubernetes.KindControlPlane, "k8s-metal"}, {"n1", "", "plain-metal"}}, nil)
	writeImageDir(t, filepath.Join(ta.dir, "images", "k8s-metal"), "k8s-metal", "metal", testRootHash, true)
	err := ta.run(context.Background(), []string{"validate", "--fleet", path})
	if err == nil || !strings.Contains(err.Error(), "the config of 1 node is invalid") ||
		!strings.Contains(err.Error(), "images/plain-metal has no metadata.json; build the image or link its directory there") {
		t.Errorf("validate without n1's image = %v", err)
	}
	if !strings.Contains(ta.stdout.String(), "cp1: valid for the image k8s-metal (k8s-metal on metal, root hash ") {
		t.Errorf("stdout = %q, want cp1 valid", ta.stdout)
	}
	// A plain HTTP mirror endpoint whose host has no Registry that allows it is refused.
	mirror := "apiVersion: oci.chalkos.dev/v1alpha1\nkind: Mirror\nmetadata: {name: local}\nspec: {registry: \"localhost:5000\", endpoints: [\"http://10.0.2.100:5000\"]}\n"
	data, _ := os.ReadFile(filepath.Join(ta.dir, "nodes", "cp1.yaml"))
	writeFile(t, filepath.Join(ta.dir, "nodes", "cp1.yaml"), string(data)+"---\n"+mirror)
	if err := ta.run(context.Background(), []string{"validate", "cp1", "--fleet", path}); err == nil || !strings.Contains(err.Error(), "node cp1: ") || !strings.Contains(err.Error(), "is plain HTTP, which nothing authenticates; give 10.0.2.100:5000 a Registry with insecure: true") {
		t.Errorf("validate of a plain HTTP mirror = %v", err)
	}
}

// testNode is a node of a test cluster: its name, Kubernetes kind and the name of its image.
type testNode struct{ name, kind, image string }

// writeNodes writes the fleet documents of the cluster lab with the nodes, the i-th at
// 10.0.0.<11+i> on metal with its image, whose directory images gives by name, else
// images/<image> below dir; an image given as oci:<reference> is named by its reference in a
// registry. The nodes of each image are the pool pool-<image>. A node of a kind gets a Kubernetes
// Node, and the cluster is of the Kubernetes flavor when a node has a kind. The nodes
// share testClusterYAML. It returns the path of the fleet documents.
func writeNodes(t *testing.T, dir string, nodes []testNode, images map[string]string) string {
	t.Helper()
	var defined, order []string
	listed := map[string]string{}
	for i, n := range nodes {
		docs := []string{n1SystemDisk,
			fmt.Sprintf("apiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-uplink}\nspec: {network: {address: [10.0.0.%d/24]}}\n", 11+i)}
		if n.kind != "" {
			docs = append(docs, nodeDoc(n.kind))
		}
		writeFile(t, filepath.Join(dir, "nodes", n.name+".yaml"), strings.Join(docs, "---\n"))
		if _, ok := listed[n.image]; !ok {
			order = append(order, n.image)
			image := images[n.image]
			if image == "" {
				image = filepath.Join(dir, "images", n.image)
			}
			if ref, ok := strings.CutPrefix(image, "oci:"); ok {
				defined = append(defined, fmt.Sprintf("    %s: {source: {oci: %q}}\n", n.image, ref))
			} else {
				defined = append(defined, fmt.Sprintf("    %s: {source: {directory: %q}}\n", n.image, image))
			}
		}
		listed[n.image] += fmt.Sprintf("    %s: {address: 10.0.0.%d, files: [nodes/%s.yaml]}\n", n.name, 11+i, n.name)
	}
	clusterSpec := "{files: [cluster.yaml]}"
	if slices.ContainsFunc(nodes, func(n testNode) bool { return n.kind != "" }) {
		clusterSpec = "{flavor: kubernetes, files: [cluster.yaml]}"
	}
	docs := []string{
		"apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Fleet\nmetadata: {name: lab}\nspec:\n  images:\n" + strings.Join(defined, ""),
		"apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: lab}\nspec: " + clusterSpec + "\n",
	}
	for _, image := range order {
		docs = append(docs, fmt.Sprintf("apiVersion: fleet.chalkos.dev/v1alpha1\nkind: StaticMachinePool\nmetadata: {name: pool-%s}\nspec:\n  clusterRef: {name: lab}\n  imageName: %s\n  nodes:\n%s", image, image, listed[image]))
	}
	writeFile(t, filepath.Join(dir, "cluster.yaml"), testClusterYAML)
	writeFile(t, filepath.Join(dir, "chalkos.yaml"), strings.Join(docs, "---\n"))
	return filepath.Join(dir, "chalkos.yaml")
}

// nodeDoc is a Kubernetes Node document of the type.
func nodeDoc(nodeType string) string {
	return "apiVersion: kubernetes.chalkos.dev/v1alpha1\nkind: Node\nmetadata: {name: default}\nspec: {type: " + nodeType + "}\n"
}

// fleetVersion is the version of n1's config as the fleet documents at path gives it.
func fleetVersion(t *testing.T, path string) string {
	t.Helper()
	c, err := builtin().loadAt(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.version("n1")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// n1Host gives n1 the hostname n1.lab.
const n1Host = "apiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {hostname: n1.lab}\n"

// TestInstallFromTheFleet installs n1 in place with the config the fleet documents give it, which
// carries no root hash of its image, and a node certificate that names its hostname and static
// address.
func TestInstallFromTheFleet(t *testing.T) {
	ta := newTestApp(t)
	path := writeFleet(t, ta.dir, n1Host, n1SystemDisk, n1Network)
	s := sdktest.Maintenance()
	var got install.Request
	s.InPlace = func(_ context.Context, req install.Request, _ []byte) error { got = req; return nil }
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), []string{"install", "n1", "--insecure", "--fleet", path, "--address", addr}); err != nil {
		t.Fatal(err)
	}
	if got.Config.Version != fleetVersion(t, path) {
		t.Fatalf("install request config = %+v, want the fleet documents'", got.Config)
	}
	for _, d := range got.Config.Documents {
		if _, ok := d.Object["spec"].(map[string]any)["rootHash"]; ok {
			t.Errorf("%s names a root hash: %v", d, d.Object)
		}
	}
	cert, err := pki.VerifyNode(string(got.NodeCertificate), string(got.NodeKey), ta.secrets.OSCA.Certificate, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := cert.Leaf.VerifyHostname("n1.lab"); err != nil {
		t.Errorf("node certificate: %v", err)
	}
	if ips := cert.Leaf.IPAddresses; len(ips) != 1 || !ips[0].Equal(net.ParseIP("10.0.0.11")) {
		t.Errorf("node certificate addresses = %v, want the static address", ips)
	}
}

// TestInstallTakesItsImageFromTheFleet sends the installer the image the fleet documents name for
// the node when --image names none, and refuses an image directory whose metadata.json names
// another build than its image.
func TestInstallTakesItsImageFromTheFleet(t *testing.T) {
	ta := newTestApp(t)
	img := testUpgradeImage(t, "test-metal", "0.1.0")
	writeFile(t, filepath.Join(img, "repart.d", "50-state.conf"), "[Partition]\nLabel=state\n")
	path := writeFleet(t, ta.dir)
	writeFile(t, path, strings.Replace(testFleetYAML, "directory: images/test-metal", "directory: "+img, 1))
	s := sdktest.Maintenance()
	s.Installer = true
	var got install.PartsRequest
	var checked install.Checked
	checkingFromParts(s, newCheckerStore(t, ""), &got, new([]byte), &checked)
	addr := ta.startNode(t, s)
	args := []string{"install", "n1", "--fingerprint", s.Fingerprint, "--fleet", path, "--address", addr}
	if err := ta.run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if len(got.Image.RootHash) == 0 || checked.Config.Version == "" {
		t.Errorf("install request = %+v, checked config %+v", got, checked.Config)
	}
	md, _ := os.ReadFile(filepath.Join(img, "metadata.json"))
	writeFile(t, filepath.Join(img, "metadata.json"), strings.Replace(string(md), hex.EncodeToString(got.Image.RootHash), testRootHash, 1))
	if err := ta.run(context.Background(), args); err == nil || !strings.Contains(err.Error(), "metadata.json names the root hash "+testRootHash) {
		t.Errorf("an image of another build = %v", err)
	}
}

// TestStatusComparesWithTheFleet reports whether a node runs the config the fleet documents give
// it, which a new build of its image leaves as it is, what delivers a changed config, and the
// platform of the node's image.
func TestStatusComparesWithTheFleet(t *testing.T) {
	ta := newTestApp(t)
	path := writeFleet(t, ta.dir)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	args := func(cmd ...string) []string { return append(cmd, "--fleet", path, "--address", addr) }
	if err := ta.run(context.Background(), args("config", "apply", "n1")); err != nil {
		t.Fatal(err)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), args("status", "n1")); err != nil {
		t.Fatal(err)
	}
	if out := ta.stdout.String(); !strings.Contains(out, "config "+fleetVersion(t, path)+" (the fleet documents')") || !strings.Contains(out, "platform metal (the fleet documents')") {
		t.Errorf("status = %q", out)
	}
	// A new build of the image leaves the node's config the fleet documents': the root hash is no
	// part of it.
	version := fleetVersion(t, path)
	writeImageDir(t, filepath.Join(ta.dir, "images", "test-metal"), "test-metal", "metal", strings.Repeat("cd", 32), false)
	ta.stdout.Reset()
	if err := ta.run(context.Background(), args("status", "n1")); err != nil {
		t.Fatal(err)
	}
	if out := ta.stdout.String(); fleetVersion(t, path) != version || !strings.Contains(out, "config "+version+" (the fleet documents')") {
		t.Errorf("status after a new build of the image = %q", out)
	}
	writeFile(t, filepath.Join(ta.dir, "nodes", "n1.yaml"), strings.Join([]string{n1SystemDisk, strings.Replace(n1Network, "10.0.0.11", "10.0.0.12", 1)}, "---\n"))
	ta.stdout.Reset()
	if err := ta.run(context.Background(), args("status", "n1")); err != nil {
		t.Fatal(err)
	}
	// config apply checks the config against the image the node runs, so a node on another image
	// than the fleet documents' gets the config with the upgrade.
	if out := ta.stdout.String(); !strings.Contains(out, "(not the fleet documents'; chalkctl upgrade n1 delivers it with the image test-metal)") {
		t.Errorf("status after a change on another image = %q", out)
	}
	writeImageDir(t, filepath.Join(ta.dir, "images", "test-metal"), "test-metal", "metal", testRootHash, false)
	ta.stdout.Reset()
	if err := ta.run(context.Background(), args("status", "n1")); err != nil {
		t.Fatal(err)
	}
	if out := ta.stdout.String(); !strings.Contains(out, "(not the fleet documents'; chalkctl config apply n1 delivers it)") {
		t.Errorf("status after a change = %q", out)
	}
}

// TestAddressFromTheFleet reaches a node at --address, else at the fleet documents' address, and
// asks for --address without either.
func TestAddressFromTheFleet(t *testing.T) {
	dir := t.TempDir()
	path := writeFleet(t, dir)
	c, err := builtin().loadAt(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if addr, source, err := c.address("", "n1"); err != nil || addr != "10.0.0.11" || source != "the fleet documents "+path {
		t.Errorf("address = %q, %q, %v", addr, source, err)
	}
	if addr, source, err := c.address("10.9.9.9", "n1"); err != nil || addr != "10.9.9.9" || source != "--address" {
		t.Errorf("address with --address = %q, %q, %v", addr, source, err)
	}
	writeFile(t, path, strings.Replace(testFleetYAML, "address: 10.0.0.11, ", "", 1))
	if c, err = builtin().loadAt(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.address("", "n1"); err == nil || !strings.Contains(err.Error(), "name no address of n1; pass --address") {
		t.Errorf("address without one = %v", err)
	}
}

// TestSecretsOnlyFromTheFlag reads the secrets file --secrets names, or standard input for -,
// and no secrets file beside the fleet documents.
func TestSecretsOnlyFromTheFlag(t *testing.T) {
	ta := newTestApp(t)
	path := writeFleet(t, ta.dir)
	want, _ := clustersecrets.RecoveryKey(ta.secrets.RecoverySecret, "n1")
	recoveryKey := []string{"recovery-key", "n1", "--fleet", path}
	// The app's own run names no secrets file of the test's.
	if err := ta.app.run(context.Background(), recoveryKey); err == nil || !strings.Contains(err.Error(), "--secrets") {
		t.Errorf("recovery-key with secrets.json beside the fleet documents = %v, want --secrets named", err)
	}
	data, err := os.ReadFile(filepath.Join(ta.dir, "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secrets := range []string{filepath.Join(ta.dir, "secrets.json"), "-"} {
		ta.stdin = bytes.NewReader(data)
		ta.stdout.Reset()
		if err := ta.app.run(context.Background(), append(recoveryKey, "--secrets", secrets)); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(ta.stdout.String()); got != want {
			t.Errorf("recovery key from %s = %q, want %q", secrets, got, want)
		}
	}
}

// TestStatusWithTheUsersClientFile reaches a node of the fleet documents with the user's client
// file when no secrets file is named, and without one names --config and --secrets.
func TestStatusWithTheUsersClientFile(t *testing.T) {
	ta := newTestApp(t)
	path := writeFleet(t, ta.dir)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	status := []string{"status", "n1", "--fleet", path, "--address", addr}
	// The app's own run names no secrets file of the test's.
	if err := ta.app.run(context.Background(), status); err == nil || !strings.Contains(err.Error(), "pass --config or --secrets") {
		t.Errorf("status without a secrets file or a client file = %v, want --config and --secrets named", err)
	}
	reader := ta.writeConfig(t, "alice", pki.RoleReader, 24*time.Hour, time.Now())
	if err := os.MkdirAll(filepath.Dir(defaultConfigPath(ta.home)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(reader, defaultConfigPath(ta.home)); err != nil {
		t.Fatal(err)
	}
	ta.stdout.Reset()
	if err := ta.app.run(context.Background(), status); err != nil || !strings.Contains(ta.stdout.String(), "(the fleet documents')") {
		t.Errorf("status with a reader's client file = %v, %q", err, ta.stdout)
	}
}

// TestCommandsThatNeedFleetDocuments refuse a cluster without fleet documents before they read any
// credentials, and an upgrade without --image says that only fleet documents name the images.
func TestCommandsThatNeedFleetDocuments(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	for _, args := range [][]string{
		{"install", "n1", "--insecure"}, {"config", "apply", "n1"}, {"storage", "reset", "n1", "var"}, {"node", "renew", "n1"},
	} {
		err := ta.run(context.Background(), append(args, "--address", "127.0.0.1:1"))
		if err == nil || !strings.Contains(err.Error(), "needs fleet documents") {
			t.Errorf("%s = %v, want a refusal naming the fleet documents", strings.Join(args, " "), err)
		}
	}
	operator := ta.writeConfig(t, "alice", pki.RoleOperator, 24*time.Hour, time.Now())
	if err := ta.run(context.Background(), []string{"upgrade", "--config", operator}); err == nil || !strings.Contains(err.Error(), "which needs fleet documents") {
		t.Errorf("upgrade without --image or fleet documents = %v", err)
	}
}

// TestImageLineOfAStagedImage advises a reboot to a node that has its image in the fleet documents
// active, by its root hash, and an activation to one that has it staged alone; another image in
// the inactive slot is no reason to reboot. It says why the store is not compared when the image's
// directory cannot be read.
func TestImageLineOfAStagedImage(t *testing.T) {
	dir := t.TempDir()
	c, err := builtin().loadAt(context.Background(), writeFleet(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Repeat([]byte{0xcd}, 32)
	want, _ := hex.DecodeString(testRootHash)
	if got := (nodeFleet{c, "n1"}).ImageLine(&nodev1.BootStatus{Running: &nodev1.BootImage{RootHash: want}}); got != "" {
		t.Errorf("the line of the image the config names = %q", got)
	}
	running := &nodev1.BootImage{RootHash: other, Generation: 1}
	active := &nodev1.BootStatus{Running: running, Staged: &nodev1.BootImage{RootHash: want, Generation: 2, Tag: "v1.5.0"}, StagedState: nodev1.SlotState_SLOT_STATE_ACTIVE}
	if got := (nodeFleet{c, "n1"}).ImageLine(active); !strings.Contains(got, "it has "+testRootHash[:12]+" (v1.5.0) active, which it boots with its next reboot: chalkctl node reboot n1") {
		t.Errorf("the line of an active image = %q", got)
	}
	staged := &nodev1.BootStatus{Running: running, Staged: active.Staged, StagedState: nodev1.SlotState_SLOT_STATE_STAGED}
	if got := (nodeFleet{c, "n1"}).ImageLine(staged); !strings.Contains(got, "it has "+testRootHash[:12]+" (v1.5.0) staged: chalkctl node activate n1 makes it boot next") {
		t.Errorf("the line of a staged image = %q", got)
	}
	if got := (nodeFleet{c, "n1"}).ImageLine(&nodev1.BootStatus{Running: running, Staged: &nodev1.BootImage{RootHash: bytes.Repeat([]byte{0xee}, 32), Generation: 2}, StagedState: nodev1.SlotState_SLOT_STATE_ACTIVE}); strings.Contains(got, "node reboot") || !strings.Contains(got, "chalkctl upgrade n1 installs that image") {
		t.Errorf("the line of another image staged = %q", got)
	}
	knownGood := &nodev1.BootStatus{Running: running, Staged: active.Staged, StagedState: nodev1.SlotState_SLOT_STATE_ACTIVE, StagedKnownGood: true}
	if got := (nodeFleet{c, "n1"}).ImageLine(knownGood); !strings.Contains(got, "it has "+testRootHash[:12]+" (v1.5.0) active as its known-good image, which it boots with the config it last ran at its next reboot: chalkctl node reboot n1") {
		t.Errorf("the line of a known-good image = %q", got)
	}
	// The config line follows the image line: a node on another image gets the config with the
	// fleet documents' image, and another image in the inactive slot checks each delivery too.
	otherStaged := &nodev1.BootStatus{Running: &nodev1.BootImage{RootHash: want}, Staged: &nodev1.BootImage{RootHash: other, Generation: 2}, StagedState: nodev1.SlotState_SLOT_STATE_STAGED}
	for boot, wantState := range map[*nodev1.BootStatus]string{
		active:             "not the fleet documents'; it comes with the image test-metal in the inactive slot",
		staged:             "not the fleet documents'; it comes with the image test-metal in the inactive slot",
		knownGood:          "not the fleet documents'; the node boots the image test-metal next with the config it last ran; once it runs it, chalkctl config apply n1 delivers it",
		otherStaged:        "not the fleet documents'; chalkctl config apply n1 delivers it if the image " + hex.EncodeToString(other)[:12] + " in the inactive slot, which is not the fleet documents', accepts it too",
		{Running: running}: "not the fleet documents'; chalkctl upgrade n1 delivers it with the image test-metal",
	} {
		if got := (nodeFleet{c, "n1"}).ConfigState(&nodev1.StatusResponse{ConfigVersion: "old", Boot: boot}); got != wantState {
			t.Errorf("the config line of %v = %q, want %q", boot, got, wantState)
		}
	}
	if err := os.Remove(filepath.Join(dir, "images", "test-metal", "metadata.json")); err != nil {
		t.Fatal(err)
	}
	if c, err = builtin().loadAt(context.Background(), filepath.Join(dir, "chalkos.yaml")); err != nil {
		t.Fatal(err)
	}
	if got := (nodeFleet{c, "n1"}).ImageLine(&nodev1.BootStatus{Running: running}); !strings.Contains(got, "its store is not compared with its image in the fleet documents: ") || !strings.Contains(got, "has no metadata.json") {
		t.Errorf("the line without the image's directory = %q", got)
	}
}

// passwordSystemDisk is n1's system disk with the password fallback.
const passwordSystemDisk = "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {serial: chalk-target}, encryption: {fallback: password}}\n"

// TestPartialClusterRefusals refuses, without fleet documents and with the secrets file at hand,
// the commands that need the nodes' config or the cluster's endpoint, and etcd members without
// --via.
func TestPartialClusterRefusals(t *testing.T) {
	ta := newTestApp(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"rotate", "os-ca"}, "rotate needs fleet documents"},
		{[]string{"recovery-key", "n1"}, "recovery-key needs fleet documents"},
		{[]string{"kubeconfig"}, "kubeconfig needs fleet documents"},
		{[]string{"etcd", "members"}, "--via"},
	} {
		if err := ta.run(context.Background(), tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s = %v, want %q", strings.Join(tc.args, " "), err, tc.want)
		}
	}
}

// $CHALKOSFLEET names the fleet documents of a command without --fleet, validate's
// included, and
// --fleet wins over it.
func TestFleetFromEnvironment(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeFleet(t, ta.dir)
	missing := filepath.Join(ta.dir, "missing.yaml")
	ctx := context.Background()

	t.Setenv(fleet.Env, path)
	if c, err := builtin().loadCluster(ctx, flavor.ClusterFlags{}); err != nil || c.Partial() || c.name != "lab" {
		t.Errorf("loadCluster with $%s = %+v, %v, want the lab", fleet.Env, c, err)
	}
	if err := ta.run(ctx, []string{"validate"}); err != nil {
		t.Errorf("validate with $%s: %v", fleet.Env, err)
	}

	t.Setenv(fleet.Env, missing)
	if _, err := builtin().loadCluster(ctx, flavor.ClusterFlags{}); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("loadCluster with $%s of a missing file: %v, want an error naming it", fleet.Env, err)
	}
	if err := ta.run(ctx, []string{"validate"}); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("validate with $%s of a missing file: %v, want an error naming it", fleet.Env, err)
	}
	if c, err := builtin().loadCluster(ctx, flavor.ClusterFlags{Fleet: path}); err != nil || c.Partial() {
		t.Errorf("loadCluster with --fleet over $%s = %+v, %v, want the lab", fleet.Env, c, err)
	}
	if err := ta.run(ctx, []string{"validate", "--fleet", path}); err != nil {
		t.Errorf("validate with --fleet over $%s: %v", fleet.Env, err)
	}
}

// demoSchema is the Demo kind's schema with the fields of its spec named, such as mode, which
// defaults to safe, or token, which defaults to null, marked as held alike by every node of a
// cluster.
func demoSchema(t *testing.T, fixed ...string) string {
	t.Helper()
	data, err := os.ReadFile(schematest.Path(t, filepath.Join(schematest.Image, "demo.example.org_v1alpha1_Demo.json")))
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	props := s["properties"].(map[string]any)["spec"].(map[string]any)["properties"].(map[string]any)
	for _, f := range fixed {
		props[f].(map[string]any)["x-chalkos-fixed"] = "cluster"
	}
	if data, err = json.Marshal(s); err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// writeDemoSchema writes the Demo kind into the image directory dir, as demoSchema gives it.
func writeDemoSchema(t *testing.T, dir string, fixed ...string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "schemas", "demo.example.org_v1alpha1_Demo.json"), demoSchema(t, fixed...))
}

// writeDemoNode writes the node's file in dir as writeNodes writes that of the i-th node, plus a
// Demo document d of the spec and the documents extra.
func writeDemoNode(t *testing.T, dir, node string, i int, spec string, extra ...string) {
	t.Helper()
	docs := append([]string{
		n1SystemDisk,
		fmt.Sprintf("apiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-uplink}\nspec: {network: {address: [10.0.0.%d/24]}}\n", 11+i),
		"apiVersion: demo.example.org/v1alpha1\nkind: Demo\nmetadata: {name: d}\nspec: " + spec + "\n",
	}, extra...)
	writeFile(t, filepath.Join(dir, "nodes", node+".yaml"), strings.Join(docs, "---\n"))
}

// demoSecret is the Secret demo, which a Demo's token names.
const demoSecret = "apiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: demo}\nspec: {data: {token: s3cret}}\n"

// validate refuses fleet documents whose nodes hold different values of fields every node of a
// cluster holds alike, naming both nodes, the document, every such field and both values, each
// pair of nodes once; a value left to its default equals the default written out. An invalid node
// is compared with none.
func TestValidateRefusesNodesThatDisagreeOnAFixedField(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeNodes(t, ta.dir, []testNode{{"n1", "", "test-metal"}, {"n2", "", "test-metal"}, {"n3", "", "test-metal"}, {"n4", "", "test-metal"}}, nil)
	image := filepath.Join(ta.dir, "images", "test-metal")
	writeImageDir(t, image, "test-metal", "metal", testRootHash, false)
	writeDemoSchema(t, image, "mode", "token")
	writeDemoNode(t, ta.dir, "n1", 0, "{name: one, mode: safe}")
	writeDemoNode(t, ta.dir, "n2", 1, "{name: two}")
	writeDemoNode(t, ta.dir, "n3", 2, "{name: three}")
	writeDemoNode(t, ta.dir, "n4", 3, "{name: four}")
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err != nil {
		t.Fatalf("validate of nodes that agree by the default: %v", err)
	}
	writeDemoNode(t, ta.dir, "n1", 0, "{name: one, mode: fast, token: {secretRef: {name: demo, key: token}}}", demoSecret)
	writeDemoNode(t, ta.dir, "n4", 3, "{name: four, mode: slow}")
	want := []string{
		`the nodes n1 and n2 disagree on fields every node of the cluster holds alike: Demo d: spec.mode is "fast" on n1 and "safe" on n2; Demo d: spec.token is {"secretRef":{"key":"token","name":"demo"}} on n1 and unset on n2; give every node of the cluster the same value`,
		`the nodes n1 and n3 disagree on fields every node of the cluster holds alike: Demo d: spec.mode is "fast" on n1 and "safe" on n3; Demo d: spec.token is {"secretRef":{"key":"token","name":"demo"}} on n1 and unset on n3; give every node of the cluster the same value`,
	}
	err := ta.run(context.Background(), []string{"validate", "--fleet", path})
	if err == nil || !strings.HasPrefix(err.Error(), "the config of 1 node is invalid:\nnode n4: ") || !strings.HasSuffix(err.Error(), "\n"+strings.Join(want, "\n")) || strings.Count(err.Error(), "disagree") != 2 {
		t.Errorf("validate = %v, want n4 invalid and %q", err, want)
	}
	// validate -o json names the pairs apart from the nodes, whose own checks pass.
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"validate", "-o", "json", "--fleet", path}); err == nil {
		t.Error("validate -o json of nodes that disagree passed")
	}
	var out validation
	if err := json.Unmarshal(ta.stdout.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.Disagreements, want) || !out.Nodes[0].Valid || out.Nodes[3].Valid {
		t.Errorf("validate -o json = %+v, want the disagreements %q", out, want)
	}
	// A node named alone is compared with every other node.
	if err := ta.run(context.Background(), []string{"validate", "n2", "--fleet", path}); err == nil || !strings.Contains(err.Error(), `the nodes n2 and n1 disagree on fields every node of the cluster holds alike: Demo d: spec.mode is "safe" on n2 and "fast" on n1`) {
		t.Errorf("validate n2 = %v", err)
	}
	// config apply compares the node it delivers to with every other node of the fleet documents,
	// with the same function; without fleet documents it compares nothing.
	c, err := builtin().loadAt(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.imageContractOf("n2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.fixedAcross(ct, "n2", c.NodeNames()); err == nil || !strings.Contains(err.Error(), `Demo d: spec.mode is "safe" on n2 and "fast" on n1`) {
		t.Errorf("fixedAcross = %v", err)
	}
	if _, err := builtin().partialCluster().fixedAcross(ct, "n2", nil); err != nil {
		t.Errorf("fixedAcross on a partial cluster = %v", err)
	}
}

// Two nodes that both leave a marked field out disagree when their images default it apart: each
// node's config takes its own image's defaults.
func TestValidateComparesWithEachNodesDefaults(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeNodes(t, ta.dir, []testNode{{"n1", "", "safe"}, {"n2", "", "fast"}}, nil)
	writeImageDir(t, filepath.Join(ta.dir, "images", "safe"), "safe", "metal", testRootHash, false)
	writeDemoSchema(t, filepath.Join(ta.dir, "images", "safe"), "mode")
	writeImageDir(t, filepath.Join(ta.dir, "images", "fast"), "fast", "metal", testRootHash, false)
	writeFile(t, filepath.Join(ta.dir, "images", "fast", "schemas", "demo.example.org_v1alpha1_Demo.json"),
		strings.Replace(demoSchema(t, "mode"), `"default":"safe"`, `"default":"fast"`, 1))
	writeDemoNode(t, ta.dir, "n1", 0, "{name: one}")
	writeDemoNode(t, ta.dir, "n2", 1, "{name: two}")
	want := `the nodes n1 and n2 disagree on fields every node of the cluster holds alike: Demo d: spec.mode is "safe" on n1 and "fast" on n2; give every node of the cluster the same value`
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err == nil || err.Error() != want {
		t.Errorf("validate = %v, want %q", err, want)
	}
}

// Two nodes disagree when either node's image marks a field they hold apart: validate names the
// pair once, whichever node it checks.
func TestValidateComparesByEitherNodesImage(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeNodes(t, ta.dir, []testNode{{"n1", "", "marked"}, {"n2", "", "unmarked"}}, nil)
	writeImageDir(t, filepath.Join(ta.dir, "images", "marked"), "marked", "metal", testRootHash, false)
	writeDemoSchema(t, filepath.Join(ta.dir, "images", "marked"), "mode")
	writeImageDir(t, filepath.Join(ta.dir, "images", "unmarked"), "unmarked", "metal", testRootHash, false)
	writeDemoSchema(t, filepath.Join(ta.dir, "images", "unmarked"))
	writeDemoNode(t, ta.dir, "n1", 0, "{name: one, mode: fast}")
	writeDemoNode(t, ta.dir, "n2", 1, "{name: two}")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, `the nodes n1 and n2 disagree on fields every node of the cluster holds alike: Demo d: spec.mode is "fast" on n1 and "safe" on n2; give every node of the cluster the same value`},
		{[]string{"n2"}, `the nodes n2 and n1 disagree on fields every node of the cluster holds alike: Demo d: spec.mode is "safe" on n2 and "fast" on n1; give every node of the cluster the same value`},
	} {
		err := ta.run(context.Background(), append(append([]string{"validate"}, tc.args...), "--fleet", path))
		if err == nil || err.Error() != tc.want {
			t.Errorf("validate %v = %v, want %q", tc.args, err, tc.want)
		}
	}
}

// Fleet documents may name a node whose image is not at hand: a node whose image's contract cannot
// be read, or whose image directory is missing, is compared on the fields the checked node's image
// marks, with a warning that names it. validate of that node names it invalid alone. A field that
// only the unreadable image could mark is not compared; one the checked node's image marks still
// refuses.
func TestFixedFieldsWarnOfAnUnreadableContract(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fixed  []string
		refuse string
	}{
		{"unmarked", nil, ""},
		{"marked", []string{"mode"}, `the nodes n1 and n2 disagree on fields every node of the cluster holds alike: Demo d: spec.mode is "safe" on n1 and "fast" on n2; give every node of the cluster the same value`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ta := newTestApp(t)
			ta.withoutSecrets(t)
			path := writeNodes(t, ta.dir, []testNode{{"n1", "", "test-metal"}, {"n2", "", "broken"}, {"n3", "", "absent"}}, nil)
			writeImageDir(t, filepath.Join(ta.dir, "images", "test-metal"), "test-metal", "metal", testRootHash, false)
			writeDemoSchema(t, filepath.Join(ta.dir, "images", "test-metal"), tc.fixed...)
			writeImageDir(t, filepath.Join(ta.dir, "images", "broken"), "broken", "metal", testRootHash, false)
			writeFile(t, filepath.Join(ta.dir, "images", "broken", "schemas", "demo.example.org_v1alpha1_Demo.json"), "{")
			writeDemoNode(t, ta.dir, "n1", 0, "{name: one, mode: safe}")
			writeDemoNode(t, ta.dir, "n2", 1, "{name: two, mode: fast}")
			writeDemoNode(t, ta.dir, "n3", 2, "{name: three, mode: safe}")
			warns := []string{
				"the image of node n2 cannot be read, so chalkctl compared node n1 with it only on the fields n1's image marks: ",
				"the image of node n3 cannot be read, so chalkctl compared node n1 with it only on the fields n1's image marks: ",
			}
			c, err := builtin().loadAt(context.Background(), path)
			if err != nil {
				t.Fatal(err)
			}
			ct, err := c.imageContractOf("n1")
			if err != nil {
				t.Fatal(err)
			}
			warnings, err := c.fixedAcross(ct, "n1", c.NodeNames())
			if tc.refuse == "" && err != nil || tc.refuse != "" && (err == nil || err.Error() != tc.refuse) {
				t.Errorf("fixedAcross = %v, want %q", err, tc.refuse)
			}
			// The refusal stops at n2, so only its warning comes before it.
			want := warns
			if tc.refuse != "" {
				want = warns[:1]
			}
			if len(warnings) != len(want) {
				t.Fatalf("fixedAcross warnings = %q, want %d starting %q", warnings, len(want), want)
			}
			for i, w := range want {
				if !strings.HasPrefix(warnings[i], w) {
					t.Errorf("fixedAcross warning %d = %q, want %q...", i, warnings[i], w)
				}
			}

			err = ta.run(context.Background(), []string{"validate", "--fleet", path})
			if err == nil || !strings.HasPrefix(err.Error(), "the config of 2 nodes is invalid:\n") {
				t.Errorf("validate = %v, want n2 and n3 invalid", err)
			}
			ta.stdout.Reset()
			ta.stderr.Reset()
			err = ta.run(context.Background(), []string{"validate", "n1", "--fleet", path})
			if tc.refuse == "" && err != nil || tc.refuse != "" && (err == nil || err.Error() != tc.refuse) {
				t.Errorf("validate n1 = %v, want %q", err, tc.refuse)
			}
			for _, w := range warns {
				if !strings.Contains(ta.stderr.String(), "warning: node n1: "+w) {
					t.Errorf("validate n1 printed %q, want the warning %q", ta.stderr.String(), w)
				}
			}
			ta.stdout.Reset()
			_ = ta.run(context.Background(), []string{"validate", "n1", "-o", "json", "--fleet", path})
			var out validation
			if err := json.Unmarshal(ta.stdout.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Warnings) < 2 || !strings.HasPrefix(out.Warnings[0], "node n1: "+warns[0]) || !strings.HasPrefix(out.Warnings[1], "node n1: "+warns[1]) {
				t.Errorf("validate n1 -o json warnings = %q, want first %q", out.Warnings, warns)
			}
		})
	}
}

// Two nodes whose images declare a kind with a different count per node are not compared: validate
// and config apply's comparison refuse the pair, naming both nodes and the kind, in either order.
func TestFixedFieldsRefuseAKindDeclaredApart(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeNodes(t, ta.dir, []testNode{{"n1", "", "many"}, {"n2", "", "one"}}, nil)
	writeImageDir(t, filepath.Join(ta.dir, "images", "many"), "many", "metal", testRootHash, false)
	writeDemoSchema(t, filepath.Join(ta.dir, "images", "many"), "mode")
	writeImageDir(t, filepath.Join(ta.dir, "images", "one"), "one", "metal", testRootHash, false)
	writeFile(t, filepath.Join(ta.dir, "images", "one", "schemas", "demo.example.org_v1alpha1_Demo.json"),
		strings.Replace(demoSchema(t, "mode"), `"multiple":true`, `"multiple":false`, 1))
	writeDemoNode(t, ta.dir, "n1", 0, "{name: one}")
	writeDemoNode(t, ta.dir, "n2", 1, "{name: two}")
	kind := ": the images declare Demo (demo.example.org/v1alpha1) differently: one holds several per node, the other one"
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path}); err == nil || err.Error() != "the nodes n1 and n2"+kind {
		t.Errorf("validate = %v, want the nodes n1 and n2%s", err, kind)
	}
	c, err := builtin().loadAt(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.imageContractOf("n2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.fixedAcross(ct, "n2", c.NodeNames()); err == nil || err.Error() != "the nodes n2 and n1"+kind {
		t.Errorf("fixedAcross = %v, want the nodes n2 and n1%s", err, kind)
	}
}
