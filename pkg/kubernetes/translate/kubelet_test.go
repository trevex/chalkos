package translate

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/identity"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/kubetest"
	"github.com/trevex/chalkos/pkg/schema"
	"github.com/trevex/chalkos/pkg/schema/schematest"
	"github.com/trevex/chalkos/pkg/storage"
)

const minimal = `
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec: {disk: {path: /dev/vda}}
`

// allSchemas combines the built-in kinds' fixture schemas with the networkd fixture.
func allSchemas(t *testing.T) *schema.Schemas {
	t.Helper()
	return schematest.Load(t, schematest.Builtin, schematest.Networkd)
}

func homelabSet(t *testing.T, node string) *config.Set {
	t.Helper()
	f, err := os.Open("../../../test/fixtures/config/homelab/" + node + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	docs, err := config.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	s, err := config.NewSet(docs, allSchemas(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// identityOn translates the set into the identity of the node called name on a Kubernetes image
// with the facts testImage of the platform given.
func identityOn(s *config.Set, name, platform string) (identity.Identity, error) {
	id, err := s.Identity(name, platform)
	if err != nil {
		return identity.Identity{}, err
	}
	if err := Translator(testImage)(s, name, &id); err != nil {
		return identity.Identity{}, err
	}
	return id, nil
}

// goldenIdentity is the identity testdata/homelab-<node>-identity.json holds for the homelab's
// node, which the node's documents must give.
func goldenIdentity(t *testing.T, node string) identity.Identity {
	t.Helper()
	data, err := os.ReadFile("testdata/homelab-" + node + "-identity.json")
	if err != nil {
		t.Fatal(err)
	}
	var id identity.Identity
	if err := json.Unmarshal(data, &id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestIdentityMatchesTheGoldenIdentity(t *testing.T) {
	for _, node := range []string{"cp1", "w1"} {
		t.Run(node, func(t *testing.T) {
			want := goldenIdentity(t, node)
			got, err := identityOn(homelabSet(t, node), node, want.Platform)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.StaticAddresses(), want.StaticAddresses()) {
				t.Errorf("static addresses = %v, want %v", got.StaticAddresses(), want.StaticAddresses())
			}
			if g, w := macsOf(got), macsOf(want); !reflect.DeepEqual(g, w) {
				t.Errorf("matched MAC addresses = %v, want %v", g, w)
			}
			// The flavor's part compares as JSON, which json.Marshal compacts.
			got.Network, want.Network = nil, nil
			g, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			w, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			if string(g) != string(w) {
				t.Errorf("identity =\n%s\nwant\n%s", g, w)
			}
		})
	}
}

// macsOf returns the MAC address each network of the identity matches, by network name: the part
// of the network map besides its addresses that Go reads.
func macsOf(id identity.Identity) map[string]any {
	out := map[string]any{}
	networks, _ := id.Network["networks"].(map[string]any)
	for name, n := range networks {
		network, _ := n.(map[string]any)
		match, _ := network["matchConfig"].(map[string]any)
		out[name] = match["MACAddress"]
	}
	return out
}

func TestIdentityRejects(t *testing.T) {
	noCluster := minimal + kubetest.NodeDoc("default", "{type: worker}")
	noNode := minimal + kubetest.ClusterDoc("default", "{}")
	for name, tc := range map[string]struct{ yaml, want string }{
		"no Cluster": {noCluster, "no Cluster"},
		"no Node":    {noNode, "no Node"},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := config.NewSet(parseDocs(t, tc.yaml), allSchemas(t))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := identityOn(s, "n1", ""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one mentioning %q", err, tc.want)
			}
		})
	}
}

func TestKubeletChecks(t *testing.T) {
	for name, tc := range map[string]struct {
		node, want string
		families   []string
	}{
		"refused label":            {`labels: {kubernetes.io/role: x}`, "kubernetes.io/role", nil},
		"two of a family":          {`nodeIP: {addresses: [10.0.0.1, 10.0.0.2]}`, "more than one ipv4", nil},
		"bad subnet":               {`nodeIP: {validSubnets: [nope]}`, `Node: nodeIP: validSubnets: "nope"`, nil},
		"family the cluster lacks": {`nodeIP: {addresses: [10.0.0.1]}`, "an ipv4 address", []string{"ipv6"}},
		"family without address":   {`nodeIP: {addresses: [], validSubnets: ["10.0.0.0/24"]}`, "Node: no ipv6 address in nodeIP.addresses, and no ipv6 subnet in the nodeIP.validSubnets that apply, so the node cannot pick its ipv6 address", []string{"ipv4", "ipv6"}},
	} {
		t.Run(name, func(t *testing.T) {
			spec := "{}"
			if tc.families != nil {
				spec = "{ipFamilies: [" + strings.Join(tc.families, ", ") + "]}"
			}
			s := kubernetesNodeSet(t, spec, tc.node, "")
			_, err := identityOn(s, "n1", "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one mentioning %q", err, tc.want)
			}
		})
	}
}

func TestNodeErrorsReadLikeNix(t *testing.T) {
	s := kubernetesNodeSet(t, "{ipFamilies: [ipv6]}", "nodeIP: {addresses: [10.0.0.1, 10.0.0.2, 10.0.0.3]}", "")
	_, err := identityOn(s, "n1", "")
	want := "invalid Kubernetes settings:\n" +
		"- Node: nodeIP.addresses: more than one ipv4 address; give at most one per family\n" +
		"- Node: nodeIP.addresses: an ipv4 address, but the cluster's ipFamilies are [ ipv6 ]"
	if err == nil || err.Error() != want {
		t.Fatalf("err =\n%v\nwant\n%s", err, want)
	}
}

func TestDefaultNodeIPsTakeTheFirstStaticAddressOfEachFamily(t *testing.T) {
	networks := `---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-a}
spec:
  network: {address: [fd00::1/64, 10.0.0.1/24, 10.0.0.2/24]}
---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 20-b}
spec:
  network: {address: [fd00::2/64]}
`
	s := kubernetesSet(t, "{ipFamilies: [ipv6, ipv4]}", networks)
	id, err := identityOn(s, "n1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := nodeOf(t, id).NodeIPs, []string{"fd00::1", "10.0.0.1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("nodeIPs = %v, want %v", got, want)
	}
	// Subnets that apply leave every family to be picked at boot.
	s = kubernetesSet(t, `{nodeIP: {validSubnets: ["10.0.0.0/8"]}}`, networks)
	if id, err = identityOn(s, "n1", ""); err != nil {
		t.Fatal(err)
	}
	if got := nodeOf(t, id).NodeIPs; got == nil || len(got) != 0 {
		t.Errorf("nodeIPs = %#v, want []", got)
	}
}

func TestSwapVolumeOnKubernetesNodeFails(t *testing.T) {
	s := kubernetesSet(t, "{}", "---\napiVersion: storage.chalkos.dev/v1alpha1\nkind: Volume\nmetadata: {name: swap}\nspec: {size: 4G, format: swap}\n")
	if _, err := identityOn(s, "n1", ""); err == nil || !strings.Contains(err.Error(), "swap") {
		t.Fatalf("err = %v", err)
	}
}

func TestIdentityWithAnEmptyNodeUsesDefaults(t *testing.T) {
	s := kubernetesSet(t, "{}", "")
	id, err := identityOn(s, "n1", "kvm")
	if err != nil {
		t.Fatal(err)
	}
	if k := nodeOf(t, id); id.Hostname != "n1" || k.NodeName != "n1" || k.Labels == nil || k.Taints == nil {
		t.Errorf("identity = %+v", id)
	}
}

// TestKubeletLabels refuses the labels the kubelet will not set on its own node, labels in the
// kubernetes.io and k8s.io namespaces outside its allowlist, and takes every other label.
func TestKubeletLabels(t *testing.T) {
	label := func(key string) error {
		s := kubernetesNodeSet(t, "{}", "labels: {\""+key+"\": x}", "")
		_, err := identityOn(s, "n1", "")
		return err
	}
	for _, key := range []string{
		"kubernetes.io/role",
		"node-role.kubernetes.io/control-plane",
		"beta.kubernetes.io/fluentd",
		"k8s.io/team",
		"storage.k8s.io/class",
	} {
		if err := label(key); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("label %s: err = %v, want a refusal naming it", key, err)
		}
	}
	for _, key := range []string{
		"kubernetes.io/hostname",
		"kubernetes.io/arch",
		"kubernetes.io/os",
		"beta.kubernetes.io/arch",
		"beta.kubernetes.io/os",
		"beta.kubernetes.io/instance-type",
		"failure-domain.beta.kubernetes.io/region",
		"failure-domain.beta.kubernetes.io/zone",
		"topology.kubernetes.io/region",
		"topology.kubernetes.io/zone",
		"node.kubernetes.io/instance-type",
		"node.kubernetes.io/storage",
		"kubelet.kubernetes.io/pool",
		"a.node.kubernetes.io/b",
		"a.kubelet.kubernetes.io/b",
		"example.com/team",
		"team",
	} {
		if err := label(key); err != nil {
			t.Errorf("label %s: %v", key, err)
		}
	}
}

// TestNodeValidSubnets carries a Node's own nodeIP.validSubnets into the identity, leaving every
// address to be picked at boot. They replace the Cluster's as a whole: an empty list takes the
// node's static addresses in place of the cluster's subnets.
func TestNodeValidSubnets(t *testing.T) {
	const network = "---\napiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-a}\nspec: {network: {address: [10.0.0.5/24]}}\n"
	for name, tc := range map[string]struct {
		cluster, node    string
		nodeIPs, subnets []string
	}{
		"own subnets":          {"{}", `nodeIP: {validSubnets: ["192.168.100.0/24"]}`, []string{}, []string{"192.168.100.0/24"}},
		"empty over cluster's": {`{nodeIP: {validSubnets: ["10.0.0.0/8", "!10.0.0.10/32"]}}`, `nodeIP: {validSubnets: []}`, []string{"10.0.0.5"}, []string{}},
		"own over cluster's":   {`{nodeIP: {validSubnets: ["10.0.0.0/8"]}}`, `nodeIP: {validSubnets: ["192.168.100.0/24"]}`, []string{}, []string{"192.168.100.0/24"}},
	} {
		t.Run(name, func(t *testing.T) {
			id, err := identityOn(kubernetesNodeSet(t, tc.cluster, tc.node, network), "n1", "")
			if err != nil {
				t.Fatal(err)
			}
			if k := nodeOf(t, id); !reflect.DeepEqual(k.NodeIPs, tc.nodeIPs) || !reflect.DeepEqual(k.ValidSubnets, tc.subnets) {
				t.Errorf("nodeIPs = %#v, validSubnets = %#v, want %#v and %#v", k.NodeIPs, k.ValidSubnets, tc.nodeIPs, tc.subnets)
			}
		})
	}
}

// TestVXLANSourcesHoldTheNodesAddresses refuses a node whose addresses, fixed or picked from the
// subnets that apply, may lie outside the ranges the other nodes take VXLAN from.
func TestVXLANSourcesHoldTheNodesAddresses(t *testing.T) {
	const network = "---\napiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-a}\nspec: {network: {address: [192.168.100.5/24, \"fd00:100::5/64\"]}}\n"
	sources := flannelDoc("default", `{vxlanSourceSubnets: ["192.168.0.0/16", "fd00:100::/64"]}`)
	const dual = "{ipFamilies: [ipv4, ipv6]}"
	for name, tc := range map[string]struct {
		cluster, node, flannel string
		nodeIPs                []string
		refused                string
	}{
		"static inside":  {dual, "", sources, []string{"192.168.100.5", "fd00:100::5"}, ""},
		"fixed outside":  {dual, `nodeIP: {addresses: [10.0.0.5]}`, sources, nil, "10.0.0.5 is outside vxlanSourceSubnets"},
		"subnets inside": {dual, `nodeIP: {validSubnets: ["192.168.100.0/24", "fd00:100::/64"]}`, sources, []string{}, ""},
		"subnet outside": {dual, `nodeIP: {validSubnets: ["192.168.0.0/15", "fd00:100::/64"]}`, sources, nil, "picks its address from 192.168.0.0/15"},
		// Exclusions need not be inside.
		"exclusion outside":      {dual, `nodeIP: {validSubnets: ["192.168.100.0/24", "fd00:100::/64", "!10.0.0.0/8"]}`, sources, []string{}, ""},
		"cluster subnet outside": {`{ipFamilies: [ipv4, ipv6], nodeIP: {validSubnets: ["10.0.0.0/8"]}}`, "", sources, nil, "picks its address from 10.0.0.0/8"},
		"without sources":        {"{}", `nodeIP: {addresses: [10.0.0.5]}`, "", []string{"10.0.0.5"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			id, err := identityOn(kubernetesNodeSet(t, tc.cluster, tc.node, network+tc.flannel), "n1", "")
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("err = %v, want one mentioning %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := nodeOf(t, id).NodeIPs; !reflect.DeepEqual(got, tc.nodeIPs) {
				t.Errorf("nodeIPs = %#v, want %#v", got, tc.nodeIPs)
			}
		})
	}
}

// TestIdentityTakesTheNodesName derives the hostname, the Kubernetes node name and the storage
// seed from the name the node is given, the fleet documents' name its node certificate carries, and
// not from the Node document's name.
func TestIdentityTakesTheNodesName(t *testing.T) {
	const volume = "---\napiVersion: storage.chalkos.dev/v1alpha1\nkind: Volume\nmetadata: {name: fast}\nspec: {disk: {path: /dev/vdb}}\n"
	kube := minimal + kubetest.NodeDoc("doc", "{type: worker}") +
		kubetest.ClusterDoc("default", "{}") + volume
	s, err := config.NewSet(parseDocs(t, kube), allSchemas(t))
	if err != nil {
		t.Fatal(err)
	}
	id, err := identityOn(s, "n1", "")
	if err != nil {
		t.Fatal(err)
	}
	if id.Hostname != "n1" || nodeOf(t, id).NodeName != "n1" {
		t.Errorf("hostname = %q, node name = %q, want n1 for both", id.Hostname, nodeOf(t, id).NodeName)
	}
	if got, want := id.Storage.Disks["fast"].Seed, storage.UUIDOf("chalkos-seed:n1/fast"); got != want {
		t.Errorf("seed = %s, want %s, the seed of n1", got, want)
	}
	// A Host's hostname names the host; the Kubernetes node keeps the node's name.
	s, err = config.NewSet(parseDocs(t, kube+hostDoc("host1")), allSchemas(t))
	if err != nil {
		t.Fatal(err)
	}
	if id, err = identityOn(s, "n1", ""); err != nil {
		t.Fatal(err)
	}
	if k := nodeOf(t, id); id.Hostname != "host1" || k.NodeName != "n1" {
		t.Errorf("hostname = %q, node name = %q, want host1 and n1", id.Hostname, k.NodeName)
	}
	if _, err := identityOn(s, "", ""); err == nil || !strings.Contains(err.Error(), "no name") {
		t.Errorf("err = %v, want a refusal of a node without a name", err)
	}
}

// hostDoc is a Host document of the hostname, given as YAML.
func hostDoc(hostname string) string {
	return "---\napiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {hostname: " + hostname + "}\n"
}

// nodeOf is the Kubernetes part of the identity id, which the test fails without.
func nodeOf(t *testing.T, id identity.Identity) kubernetes.NodeIdentity {
	t.Helper()
	k, ok, err := kubernetes.NodeIdentityOf(id)
	if !ok || err != nil {
		t.Fatalf("the identity's Kubernetes part: %v, %v", ok, err)
	}
	return k
}

// TestNodeProviderID carries a Node's providerID into the identity; a Node without one leaves it
// empty.
func TestNodeProviderID(t *testing.T) {
	for node, want := range map[string]string{"providerID: kubevirt://w1": "kubevirt://w1", "": ""} {
		id, err := identityOn(kubernetesNodeSet(t, "{}", node, ""), "n1", "")
		if err != nil {
			t.Fatal(err)
		}
		if got := nodeOf(t, id).ProviderID; got != want {
			t.Errorf("%q: providerID = %q, want %q", node, got, want)
		}
	}
}

// TestNodeProviderIDIsOneKubeletArgument refuses a providerID with whitespace, a quote, a
// control character or a backslash, which would split --provider-id into more of the kubelet's
// arguments, lose its quotes, or lose its backslashes.
func TestNodeProviderIDIsOneKubeletArgument(t *testing.T) {
	for name, id := range map[string]string{
		"space":             `"kubevirt://w1 --kubeconfig=/nonexistent"`,
		"tab":               `"kubevirt://w1\t"`,
		"newline":           `"kubevirt://w1\nX=1"`,
		"control character": `"kubevirt://w1\x1b"`,
		"backslash":         `"kubevirt://w1\\x"`,
		"single quote":      `"kubevirt://w1'x"`,
		"double quote":      `"kubevirt://w1\"x"`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := identityOn(kubernetesNodeSet(t, "{}", "providerID: "+id, ""), "n1", "")
			if err == nil || !strings.Contains(err.Error(), "Node: providerID ") || !strings.Contains(err.Error(), "cannot hold whitespace, quotes, control characters or backslashes") {
				t.Fatalf("err = %v, want the provider ID refused", err)
			}
		})
	}
}
