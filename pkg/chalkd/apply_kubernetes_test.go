package chalkd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/anypb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	kubernetesplugin "github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/config/slot"
	"github.com/trevex/chalkos/pkg/effects"
	"github.com/trevex/chalkos/pkg/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/addons"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/testwait"
	"github.com/trevex/chalkos/pkg/tool/tooltest"
)

// kubernetesIdentity is identityWith for the Kubernetes node nodeName.
func kubernetesIdentity(nodeName string) string {
	return `{"hostname": "n1", "platform": "metal", "layers": {"kubernetes": {"nodeName": "` + nodeName + `", "nodeIPs": ["192.168.100.11"]}}, "storage": ` + section("", "") + `}`
}

// hostConfig is a Host document of the name and hostname.
func hostConfig(name, hostname string) string {
	return "---\napiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: " + name + "}\nspec: {hostname: " + hostname + "}\n"
}

// clusterServer is a configured node of the kind with a share whose loader writes the cluster
// from the image facts and the delivered config into its Kubernetes side's cluster file.
func clusterServer(t *testing.T, kind string, adjust ...func(*kubernetesplugin.Options)) (*Server, *tooltest.Runner) {
	t.Helper()
	s, r := configServer(t)
	addKubernetes(t, s, kind, true, append([]func(*kubernetesplugin.Options){readsWrittenCluster}, adjust...)...)
	writeFacts(t, s, kubernetesState(s).Cluster)
	kubernetesImage(t, s)
	return s, r
}

// withClusterSpec is workerConfig with the fields the YAML mapping spec gives added to its
// Cluster document's endpoint.
func withClusterSpec(spec string) string {
	return strings.Replace(workerConfig, `spec: {endpoint: {endpointRef: {name: api, port: apiserver}}, `,
		`spec: {endpoint: {endpointRef: {name: api, port: apiserver}}, `+strings.TrimSuffix(strings.TrimPrefix(spec, "{"), "}")+", ", 1)
}

// loops records the flavor actions deliveries run.
func loops(s *Server) *[]string {
	var acted []string
	s.actedOnSelf = func(name string) { acted = append(acted, name) }
	return &acted
}

// Every flavor action of the Kubernetes image's effects is one the Kubernetes flavor has, which the
// tests that filter the effects by their flavors rely on.
func TestFixtureEffectsActionsResolve(t *testing.T) {
	defs, err := effects.Read("../../test/fixtures/kinds/effects.json")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newTestServer(t, normal, vda)
	s.Plugins = chalkdtest.Plugins(t, s, flavor.Kubernetes)
	for name, d := range defs {
		if d.Chalkd == "" {
			continue
		}
		if _, err := s.Plugins.Action(d.Chalkd); err != nil {
			t.Errorf("effect %s: %v", name, err)
		}
	}
}

func TestApplyConfigDeliversMaterials(t *testing.T) {
	s, r := kubernetesServer(t, k8s.KindWorker, false)
	ms := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	resp, err := deliver(context.Background(), s, kubernetesIdentity("n1"), &nodev1.ApplyConfigRequest{Materials: ms})
	if err != nil {
		t.Fatal(err)
	}
	path := kubernetesState(s).MaterialsFact()
	var fact struct {
		Kind      string            `json:"kind"`
		Materials map[string]string `json:"materials"`
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &fact); err != nil || fact.Kind != k8s.KindWorker || fact.Materials["ca"] != materials.Digest(ms.Materials[0]) {
		t.Fatalf("the recorded fact is %v: %v", fact, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("fact mode %v", info.Mode())
	}
	st, err := s.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if m := st.GetMaterials(); m.GetCluster() != "lab" || len(m.GetMaterials()) != 3 || m.GetMaterials()[0].GetDigest() != materials.Digest(ms.Materials[0]) {
		t.Errorf("status reports the materials %v", m)
	}
	if !slices.Contains(r.Calls, "systemctl restart chalkos-kubernetes.service kubelet.service") {
		t.Errorf("commands %v", r.Calls)
	}
	if !slices.Contains(resp.RestartedUnits, "kubelet.service") {
		t.Errorf("restarted %v", resp.RestartedUnits)
	}
}

func TestApplyConfigRefusesShare(t *testing.T) {
	plain, _ := installedServer(t, section("", ""), false)
	worker, r := kubernetesServer(t, k8s.KindWorker, false)
	controlPlane, _ := kubernetesServer(t, k8s.KindControlPlane, false)
	other, err := pki.NewOSCA(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	otherNodeCA, err := pki.NewNodeCA(other, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	k := secretstest.KubernetesSecrets(t, time.Now())
	foreignNodeCA := secretstest.KubernetesMaterials(t, *k, otherNodeCA, k8s.KindControlPlane, "n1", time.Now())
	broken := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	broken.Materials[0].Current = []byte("not a certificate")
	for name, tc := range map[string]struct {
		s        *Server
		identity string
		share    *nodev1.Materials
		code     connect.Code
	}{
		"no Kubernetes":              {plain, kubernetesIdentity("n1"), kubernetestest.Materials(t, k8s.KindWorker, "n1"), connect.CodeInvalidArgument},
		"broken share":               {worker, kubernetesIdentity("n1"), broken, connect.CodeInvalidArgument},
		"another node's share":       {worker, kubernetesIdentity("n1"), kubernetestest.Materials(t, k8s.KindWorker, "n2"), connect.CodeInvalidArgument},
		"no node name":               {worker, identityWith(section("", "")), kubernetestest.Materials(t, k8s.KindWorker, "n1"), connect.CodeInvalidArgument},
		"a node CA of another OS CA": {controlPlane, kubernetesIdentity("n1"), foreignNodeCA, connect.CodeInvalidArgument},
	} {
		_, err := deliver(context.Background(), tc.s, tc.identity, &nodev1.ApplyConfigRequest{Materials: tc.share})
		if codeOf(err) != tc.code {
			t.Errorf("%s: %v, want %v", name, err, tc.code)
		}
	}
	if len(r.Calls) != 0 {
		t.Errorf("a refused share ran %v", r.Calls)
	}
	if _, err := os.Stat(kubernetesState(worker).MaterialsFact()); err == nil {
		t.Error("a refused share was recorded")
	}
}

func TestApplyConfigRefusesShareOfAnotherKind(t *testing.T) {
	for image, share := range map[string]string{k8s.KindWorker: k8s.KindControlPlane, k8s.KindControlPlane: k8s.KindWorker} {
		s, r := kubernetesServer(t, image, false)
		before, _ := readIdentity(s)
		_, err := deliver(context.Background(), s, kubernetesIdentity("n1"), &nodev1.ApplyConfigRequest{Materials: kubernetestest.Materials(t, share, "n1")})
		if codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "Node document gives it the type "+image) {
			t.Errorf("%s share on a %s image: %v", share, image, err)
		}
		if len(r.Calls) != 0 {
			t.Errorf("%s share on a %s image ran %v", share, image, r.Calls)
		}
		if _, err := os.Stat(kubernetesState(s).MaterialsFact()); err == nil {
			t.Errorf("%s share on a %s image was recorded", share, image)
		}
		if after, _ := readIdentity(s); !bytes.Equal(after, before) {
			t.Errorf("%s share on a %s image: the identity was recorded", share, image)
		}
	}
}

// A change of what the node's Kubernetes files are made from runs their preparation again,
// which picks the node's address and fills the firewall's VXLAN chain, and restarts the kubelet.
// The firewall itself is left alone, so a node whose firewall is disabled takes a new address.
// TestApplyConfigRestartsKubernetesOnChange: the kubelet and its preparation restart when what
// they read of the node's config changes, compared with the running slot: the Node's spec, the
// Host, the static addresses of the Network documents, the cluster the Cluster document gives,
// its endpoint among it, and the Flannel document. Other changes, of a Network beside its
// addresses, of the Node's name or of another kind, restart neither.
func TestApplyConfigRestartsKubernetesOnChange(t *testing.T) {
	base := workerConfig + networkConfig
	node := func(spec string) string {
		return strings.Replace(base, "spec: {type: worker, nodeIP: {addresses: [192.168.100.21]}}", "spec: "+spec, 1)
	}
	for name, c := range map[string]struct {
		config   string
		restarts bool
	}{
		"unchanged":           {base, false},
		"kubeletExtraArgs":    {node("{type: worker, nodeIP: {addresses: [192.168.100.21]}, kubeletExtraArgs: {max-pods: \"50\"}}"), true},
		"nodeIP.addresses":    {node("{type: worker, nodeIP: {addresses: [192.168.100.22]}}"), true},
		"nodeIP.validSubnets": {node("{type: worker, nodeIP: {addresses: [], validSubnets: [192.168.100.0/24]}}"), true},
		"the Node's name":     {strings.Replace(base, "kind: Node\nmetadata: {name: default}", "kind: Node\nmetadata: {name: node}", 1), false},
		"a Host":              {base + hostConfig("default", "h1"), true},
		"a static address":    {strings.Replace(base, "10.0.0.11/24", "10.0.0.12/24", 1), true},
		"the cluster":         {strings.Replace(base, `spec: {endpoint: {endpointRef: {name: api, port: apiserver}}, `, `spec: {endpoint: {endpointRef: {name: api, port: apiserver}}, nodeIP: {timeout: 99}, `, 1), true},
		"the endpoint":        {strings.Replace(base, "addresses: [192.168.100.11]", "addresses: [192.168.100.12]", 1), true},
		"a Flannel's sources": {base + "---\napiVersion: kubernetes.chalkos.dev/v1alpha1\nkind: Flannel\nmetadata: {name: default}\nspec: {vxlanSourceSubnets: [192.168.100.0/24]}\n", true},
		"a Network's gateway": {strings.Replace(base, "address: [10.0.0.11/24]", "address: [10.0.0.11/24], gateway: 10.0.0.1", 1), false},
		"a Demo":              {strings.Replace(base, "name: first", "name: second", 1), false},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := clusterServer(t, k8s.KindWorker)
			if _, err := sendConfig(s, base); err != nil {
				t.Fatal(err)
			}
			r.ResetCalls()
			resp, err := sendConfig(s, c.config)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(r.Calls, "systemctl restart chalkos-kubernetes.service kubelet.service"); got != c.restarts {
				t.Errorf("restarted %v, want %v: %v", got, c.restarts, r.Calls)
			}
			if restarted := slices.Contains(resp.RestartedUnits, "kubelet.service"); restarted != c.restarts {
				t.Errorf("restarted units %v", resp.RestartedUnits)
			}
		})
	}
}

// TestApplyConfigRestartsKubernetesOnHostChange: another hostname in the Host restarts the kubelet
// and its preparation, and the same Host under another name restarts neither.
func TestApplyConfigRestartsKubernetesOnHostChange(t *testing.T) {
	base := workerConfig + networkConfig
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, base); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name, config string
		restarts     bool
	}{
		{"a Host", base + hostConfig("default", "h1"), true},
		{"another hostname", base + hostConfig("default", "h2"), true},
		{"another name", base + hostConfig("host", "h2"), false},
	} {
		r.ResetCalls()
		resp, err := sendConfig(s, step.config)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(r.Calls, "systemctl restart chalkos-kubernetes.service kubelet.service"); got != step.restarts {
			t.Errorf("%s: restarted %v, want %v: %v", step.name, got, step.restarts, r.Calls)
		}
		if restarted := slices.Equal(resp.RestartedUnits, []string{"chalkos-kubernetes.service", "kubelet.service"}); restarted != step.restarts {
			t.Errorf("%s: restarted units %v", step.name, resp.RestartedUnits)
		}
	}
}

// A share delivered to a running control plane reaches its loop at once, which starts again
// with it.
func TestApplyConfigRestartsControlPlaneLoopWithNewShare(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		shares := make(chan kpki.Secrets, 4)
		s, _ := kubernetesServer(t, k8s.KindControlPlane, true, func(o *kubernetesplugin.Options) {
			o.Hooks.ControlPlane = func(ctx context.Context, share kpki.Secrets, applied func(int)) error {
				shares <- share
				applied(19)
				<-ctx.Done()
				return ctx.Err()
			}
		})
		if _, err := kubernetestest.Bootstrap(context.Background(), kubernetesOf(s)); err != nil {
			t.Fatal(err)
		}
		<-shares
		replaced := kubernetestest.Materials(t, k8s.KindControlPlane, "n1")
		want, err := kpki.ReadSecrets(materials.Reader(replaced))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := deliver(context.Background(), s, kubernetesIdentity("n1"), &nodev1.ApplyConfigRequest{Materials: replaced}); err != nil {
			t.Fatal(err)
		}
		// No time passes, so the loop starts again because of a reload, not after a failure.
		synctest.Wait()
		select {
		case second := <-shares:
			if second.CA.Certificate != want.CA.Certificate {
				t.Error("the loop started again with the old share")
			}
		default:
			t.Fatal("the running loop did not start again with the delivered share")
		}
	})
}

// A node that finds no address keeps the config, runs no kubelet, and says why.
func TestApplyConfigReportsMissingAddress(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	const reason = "no node address matches validSubnets 192.168.100.0/24 (the node has 10.0.2.15 on eth0)"
	r.Rules = append([]tooltest.Rule{{Prefix: "systemctl restart chalkos-kubernetes.service kubelet.service", Err: errors.New("exit status 1")}}, r.Rules...)
	kubernetestest.WithoutAddress(t, kubernetesState(s).Paths, reason)
	_, err := sendConfig(s, workerConfig)
	if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "the node runs no kubelet: preparation failed: "+reason) {
		t.Errorf("err = %v, want the missing address", err)
	}
}

// A restart that fails says why: the preparation's reason, or else the restart's own error, and
// names the units to restart by hand, since the config is stored.
func TestApplyConfigReportsFailedRestart(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	r.Rules = append([]tooltest.Rule{{Prefix: "systemctl restart chalkos-kubernetes.service kubelet.service", Err: errors.New("exit status 1")}}, r.Rules...)
	kubernetestest.WithoutFirewall(t, kubernetesState(s).Paths)
	_, err := sendConfig(s, workerConfig)
	want := "restart chalkos-kubernetes.service kubelet.service: exit status 1; the node runs no kubelet: preparation failed: accept VXLAN to the node's address: exit status 1; the delivery is applied, so restart chalkos-kubernetes.service kubelet.service by hand"
	if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) {
		t.Errorf("a failed preparation: err = %v, want %s", err, want)
	}

	// The preparation succeeded; the restart failed for another reason.
	other, r := clusterServer(t, k8s.KindWorker)
	r.Rules = append([]tooltest.Rule{{Prefix: "systemctl restart chalkos-kubernetes.service kubelet.service", Err: errors.New("exit status 1")}}, r.Rules...)
	_, err = sendConfig(other, workerConfig)
	want = "restart chalkos-kubernetes.service kubelet.service: exit status 1; the delivery is applied, so restart chalkos-kubernetes.service kubelet.service by hand"
	if codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "preparation") {
		t.Errorf("failed restart: err = %v, want %s", err, want)
	}
}

// The preparation's reason is the Kubernetes units' alone: another unit whose restart fails on a
// node whose preparation failed says only its own error.
func TestApplyConfigReportsThePreparationForKubernetesUnitsAlone(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	kubernetestest.WithoutFirewall(t, kubernetesState(s).Paths)
	r.Rules = append([]tooltest.Rule{{Prefix: "systemctl try-restart demo.service", Err: errors.New("exit status 1")}}, r.Rules...)
	_, err := sendConfig(s, strings.Replace(workerConfig, "name: first", "name: second", 1))
	want := "try-restart demo.service: exit status 1; the delivery is applied, so restart demo.service by hand"
	if codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "kubelet") {
		t.Errorf("err = %v, want %s", err, want)
	}
}

func TestApplyConfigRefusesInvalidAddressSettings(t *testing.T) {
	s, r := kubernetesServer(t, k8s.KindWorker, true)
	for name, kubernetes := range map[string]string{
		"nodeIPs":      `{"nodeName": "n1", "nodeIPs": ["192.168.100"]}`,
		"validSubnets": `{"nodeName": "n1", "nodeIPs": [], "validSubnets": ["192.168.100.0"]}`,
	} {
		identity := strings.Replace(kubernetesIdentity("n1"), `{"nodeName": "n1", "nodeIPs": ["192.168.100.11"]}`, kubernetes, 1)
		if _, err := apply(s, identity, ""); codeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want invalid argument", name, err)
		}
	}
	if len(r.Calls) != 0 {
		t.Errorf("a refused identity ran %v", r.Calls)
	}
}

// An identity's Kubernetes part is checked on an image without the Kubernetes flavor too, as the
// config slots of other images, which an upgrade writes, may hold one.
func TestApplyConfigRefusesInvalidAddressSettingsWithoutTheFlavor(t *testing.T) {
	s, r := installedServer(t, section("", ""), false)
	if s.Plugins.Flavor() == flavor.Kubernetes {
		t.Fatal("the server's image has the Kubernetes flavor")
	}
	identity := strings.Replace(kubernetesIdentity("n1"), `"nodeIPs": ["192.168.100.11"]`, `"nodeIPs": ["192.168.100"]`, 1)
	if _, err := apply(s, identity, ""); codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "nodeIPs") {
		t.Errorf("err = %v, want the node IPs refused", err)
	}
	if len(r.Calls) != 0 {
		t.Errorf("a refused identity ran %v", r.Calls)
	}
}
func TestApplyConfigRecordsNodeCAWithoutRestarts(t *testing.T) {
	s, r := kubernetesServer(t, k8s.KindControlPlane, true)
	p := kubernetesState(s)
	current, err := p.ReadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	nodeCA := kubernetestest.NodeCA(t)
	next := current
	next.NodeCA = &nodeCA
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: kubernetestest.MaterialsOf(next)}); err != nil {
		t.Fatal(err)
	}
	if got, err := p.ReadSecrets(); err != nil || *got.NodeCA != nodeCA {
		t.Errorf("the new node CA was not recorded: %v", err)
	}
	if len(r.Calls) != 0 {
		t.Errorf("a new node CA ran %v", r.Calls)
	}

	// Any other change prepares the node's files again.
	other := kubernetestest.Materials(t, k8s.KindControlPlane, "n1")
	other.StoreVersion = 1
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: other}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl restart chalkos-kubernetes.service kubelet.service") {
		t.Errorf("a new share ran %v", r.Calls)
	}
}

// The same share delivered again changes no file the kubelet or chalkd's loops read, so nothing
// restarts and the loops are left alone: a delivery that changes nothing does nothing.
func TestApplyConfigTheSameShareAgainDoesNothing(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	current, err := kubernetesState(s).ReadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	share := kubernetestest.MaterialsOf(current)
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: share}); err != nil {
		t.Fatal(err)
	}
	acted := loops(s)
	r.Calls = nil
	resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: share})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.RestartedUnits) != 0 || len(r.Calls) != 0 || len(*acted) != 0 {
		t.Errorf("restarted %v, ran %v, acted on the loops %v", resp.RestartedUnits, r.Calls, *acted)
	}
}

// A share that differs in its node CA alone, delivered with config, restarts the kubelet when the
// config changes what it reads, and only then; chalkd's loops are left alone.
func TestApplyConfigNodeCAWithConfig(t *testing.T) {
	s, r := clusterServer(t, k8s.KindControlPlane)
	controlPlane := strings.Replace(workerConfig, "type: worker", "type: controlplane", 1)
	if _, err := sendConfig(s, controlPlane); err != nil {
		t.Fatal(err)
	}
	withNodeCA := func() *nodev1.Materials {
		current, err := kubernetesState(s).ReadSecrets()
		if err != nil {
			t.Fatal(err)
		}
		nodeCA := kubernetestest.NodeCA(t)
		current.NodeCA = &nodeCA
		return kubernetestest.MaterialsOf(current)
	}
	acted := loops(s)
	for _, step := range []struct {
		name, config string
		want         []string
	}{
		{"the Node's subnets", strings.Replace(controlPlane, "nodeIP: {addresses: [192.168.100.21]}}", "nodeIP: {addresses: [192.168.100.21], validSubnets: [192.168.100.0/24]}}", 1), []string{"chalkos-controlplane.service", "chalkos-kubernetes.service", "kubelet.service"}},
		{"a Demo", strings.NewReplacer("nodeIP: {addresses: [192.168.100.21]}}", "nodeIP: {addresses: [192.168.100.21], validSubnets: [192.168.100.0/24]}}", "name: first", "name: second").Replace(controlPlane), []string{"demo.service"}},
	} {
		r.Calls, *acted = nil, nil
		resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: step.config, Materials: withNodeCA()})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(resp.RestartedUnits, step.want) || len(*acted) != 0 {
			t.Errorf("%s: restarted %v, acted on the loops %v; want %v", step.name, resp.RestartedUnits, *acted, step.want)
		}
	}
}

func TestApplyConfigWritesTheClusterAndRestartsKubernetes(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	c, err := k8s.ReadCluster(kubernetesState(s).Cluster)
	if err != nil || c.Domain != "cluster.local" || !strings.HasPrefix(c.Images.KubeProxy, "registry.k8s.io/kube-proxy:v1.37.1@sha256:") {
		t.Fatalf("cluster = %+v, %v", c, err)
	}

	// The same config changes no cluster and restarts nothing.
	r.Calls = nil
	resp, err := sendConfig(s, workerConfig)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(resp.RestartedUnits, "kubelet.service") {
		t.Errorf("restarted %v for the same cluster", resp.RestartedUnits)
	}

	r.Calls = nil
	if resp, err = sendConfig(s, withClusterSpec("{nodeIP: {timeout: 99}}")); err != nil {
		t.Fatal(err)
	}
	if c, _ := k8s.ReadCluster(kubernetesState(s).Cluster); c.NodeIP.Timeout != 99 {
		t.Errorf("nodeIP.timeout = %d", c.NodeIP.Timeout)
	}
	if !slices.Contains(resp.RestartedUnits, "kubelet.service") || !slices.Contains(r.Calls, "systemctl restart chalkos-kubernetes.service kubelet.service") {
		t.Errorf("restarted %v, ran %v", resp.RestartedUnits, r.Calls)
	}
}

// A restart that failed once the config was stored names the units to restart by hand. The
// effects compare a retry with the config and facts from before the delivery that
// failed, so the retry restarts them, although the slot and the cluster file are the delivered
// ones already.
func TestApplyConfigNamesAFailedClusterRestart(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	next := withClusterSpec("{nodeIP: {timeout: 99}}")
	r.Rules = []tooltest.Rule{{Prefix: "systemctl restart chalkos-kubernetes.service kubelet.service", Err: errors.New("exit status 1")}}
	if _, err := sendConfig(s, next); err == nil || !strings.Contains(err.Error(), "restart chalkos-kubernetes.service kubelet.service by hand once that is fixed, or deliver it again") {
		t.Fatalf("err = %v, want the units named", err)
	}
	if c, _ := k8s.ReadCluster(kubernetesState(s).Cluster); c.NodeIP.Timeout != 99 {
		t.Fatalf("nodeIP.timeout = %d, want the cluster file written", c.NodeIP.Timeout)
	}
	r.Rules, r.Calls = nil, nil
	resp, err := sendConfig(s, next)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"chalkos-kubernetes.service", "kubelet.service"}) || !slices.Contains(r.Calls, "systemctl restart chalkos-kubernetes.service kubelet.service") {
		t.Errorf("the retry restarted %v, ran %v", resp.RestartedUnits, r.Calls)
	}
	// Applied whole, the delivery leaves no baseline: the next one compares with the slot.
	if _, err := os.Stat(s.Paths.EffectsBaseline); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("baseline after a delivery applied whole: %v", err)
	}
	r.Calls = nil
	if resp, err = sendConfig(s, next); err != nil || len(resp.RestartedUnits) != 0 {
		t.Errorf("the same config again restarted %v: %v", resp.GetRestartedUnits(), err)
	}
}

// A share delivered with the same config, whose slot cannot be written once the share is
// recorded, restarts nothing but chalkd's loops, which read the share. Its retry compares with the
// share from before, so it restarts the kubelet and its preparation and reloads the loops again,
// although STATE holds the delivered share already.
func TestApplyConfigRetriesAShareWhoseSlotFailed(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	acted := loops(s)
	share := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	send := func() (*nodev1.ApplyConfigResponse, error) {
		resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: workerConfig, Materials: share})
		if err != nil {
			return nil, err
		}
		return resp, nil
	}
	slots := filepath.Dir(slotOf(t, s))
	if err := os.Chmod(slots, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(slots, 0o755) })
	r.Calls = nil
	if _, err := send(); err == nil || !strings.Contains(err.Error(), "store the config") {
		t.Fatalf("err = %v, want the slot's failure", err)
	}
	if recorded := readFile(t, filepath.Join(s.Paths.StateDir, "kubernetes", "materials.json")); !strings.Contains(recorded, `"kubeletClient":"sha256:`) {
		t.Fatalf("materials.json = %s, want the delivered materials recorded", recorded)
	}
	if slices.Contains(r.Calls, "systemctl restart chalkos-kubernetes.service kubelet.service") || !slices.Equal(*acted, []string{"kubernetes:reload"}) {
		t.Errorf("ran %v, acted on the loops %v; want the loops reloaded alone", r.Calls, *acted)
	}
	if err := os.Chmod(slots, 0o755); err != nil {
		t.Fatal(err)
	}
	r.Calls, *acted = nil, nil
	resp, err := send()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"chalkos-kubernetes.service", "kubelet.service"}) || !slices.Equal(*acted, []string{"kubernetes:reload"}) {
		t.Errorf("the retry restarted %v, acted on the loops %v", resp.RestartedUnits, *acted)
	}
}

// A delivery that stores new materials and fails before it grants them and records their fact
// leaves the units and the fact on the generation before. Its retry carries no materials, as
// chalkctl sends none once the node reports the stored generation, and activates that generation
// all the same: it grants it, records its fact and so restarts the kubelet.
func TestApplyConfigRetryWithoutMaterialsActivatesTheStoredOnes(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	d := secretstest.KubernetesDeclarations()
	d.GrantTo = map[string][]string{"demo.service": {"kubeletClient"}}
	declared, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	s.Loader.Contract.Secrets = declared
	first := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: workerConfig, Materials: first}); err != nil {
		t.Fatal(err)
	}
	next := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	leaf := func(ms *nodev1.Materials) *nodev1.Material {
		i := slices.IndexFunc(ms.Materials, func(m *nodev1.Material) bool { return m.Name == "kubeletClient" })
		return ms.Materials[i]
	}
	if materials.Digest(leaf(first)) == materials.Digest(leaf(next)) {
		t.Fatal("the two generations hold the same kubelet client certificate")
	}
	// A file where the granted units' materials go.
	granted := filepath.Join(s.Loader.RunDir, "materials")
	if err := os.RemoveAll(granted); err != nil {
		t.Fatal(err)
	}
	write(t, granted, "")
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: workerConfig, Materials: next}); err == nil || !strings.Contains(err.Error(), "grant the materials") {
		t.Fatalf("err = %v, want the grants' failure", err)
	}
	fact := func() string {
		var f struct {
			Materials map[string]string `json:"materials"`
		}
		if err := json.Unmarshal([]byte(readFile(t, kubernetesState(s).MaterialsFact())), &f); err != nil {
			t.Fatal(err)
		}
		return f.Materials["kubeletClient"]
	}
	if fact() != materials.Digest(leaf(first)) {
		t.Fatal("the failed delivery recorded the fact of its materials")
	}
	if err := os.Remove(granted); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: workerConfig})
	if err != nil {
		t.Fatal(err)
	}
	if fact() != materials.Digest(leaf(next)) {
		t.Error("the retry left the fact of the generation before")
	}
	want := string(leaf(next).Leaf)
	if got := readFile(t, filepath.Join(granted, "demo.service", "kubeletClient.cert.pem")) + readFile(t, filepath.Join(granted, "demo.service", "kubeletClient.key.pem")); got != want {
		t.Errorf("demo.service is granted %q, want the stored generation's %q", got, want)
	}
	if !slices.Contains(resp.RestartedUnits, "kubelet.service") {
		t.Errorf("the retry restarted %v, ran %v", resp.RestartedUnits, r.Calls)
	}
}

// A share delivered alone whose kubelet restart fails restarts the kubelet when it is delivered
// again. The baseline the retry compares with holds the share's kind and the hashes of its other
// keys, readable by root alone, and none of its certificates or keys.
func TestApplyConfigRetriesAShareWhoseRestartFailed(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	share := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	send := func() (*nodev1.ApplyConfigResponse, error) {
		resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: share})
		if err != nil {
			return nil, err
		}
		return resp, nil
	}
	r.Rules = []tooltest.Rule{{Prefix: "systemctl restart chalkos-kubernetes.service kubelet.service", Err: errors.New("exit status 1")}}
	if _, err := send(); err == nil || !strings.Contains(err.Error(), "restart chalkos-kubernetes.service kubelet.service by hand") {
		t.Fatalf("err = %v, want the units named", err)
	}
	info, err := os.Stat(s.Paths.EffectsBaseline)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("baseline: %v, %v; want it readable by root alone", info, err)
	}
	if b := readFile(t, s.Paths.EffectsBaseline); strings.Contains(b, "BEGIN") || strings.Contains(b, "s3cret") || !strings.Contains(b, `"kind":"worker"`) {
		t.Errorf("baseline = %s, want the kind and hashes alone", b)
	}
	r.Rules, r.Calls = nil, nil
	resp, err := send()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"chalkos-kubernetes.service", "kubelet.service"}) {
		t.Errorf("the retry restarted %v, ran %v", resp.RestartedUnits, r.Calls)
	}
}

// A slot whose documents cannot be written for the granted units leaves chalkd's loops acted on
// all the same, since what they read is in place, and its retry acts on them again.
func TestApplyConfigActsOnTheLoopsWhenTheGrantedConfigFails(t *testing.T) {
	s, _ := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	acted := loops(s)
	// A file where demo's credentials go.
	credentials := filepath.Join(s.Loader.RunDir, "credentials", "demo")
	if err := os.RemoveAll(credentials); err != nil {
		t.Fatal(err)
	}
	write(t, credentials, "")
	next := withClusterSpec("{nodeIP: {timeout: 99}}")
	if _, err := sendConfig(s, next); err == nil || !strings.Contains(err.Error(), "write the config for the granted units") {
		t.Fatalf("err = %v, want the granted units' config to fail", err)
	}
	if !slices.Equal(*acted, []string{"kubernetes:restart"}) {
		t.Errorf("acted on the loops %v, want them restarted for the new cluster", *acted)
	}
	if err := os.Remove(credentials); err != nil {
		t.Fatal(err)
	}
	*acted = nil
	if _, err := sendConfig(s, next); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*acted, []string{"kubernetes:restart"}) {
		t.Errorf("the retry acted on the loops %v", *acted)
	}
}

// A delivery that fails once it wrote the cluster file, here to record its node certificate,
// restarts chalkd's loops all the same, which read the new cluster, and its retry restarts them
// again.
func TestApplyConfigActsOnTheLoopsWhenTheNodeCertificateFails(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	nodeCA := withNodeCertificate(t, s)
	cert, err := pki.IssueNode(nodeCA, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	acted := loops(s)
	send := func() (*nodev1.ApplyConfigResponse, error) {
		resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{
			Config: withClusterSpec("{nodeIP: {timeout: 99}}"), NodeCertificate: []byte(cert.Certificate), NodeKey: []byte(cert.Key),
		})
		if err != nil {
			return nil, err
		}
		return resp, nil
	}
	dir := filepath.Join(s.Paths.StateDir, "chalkd")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if _, err := send(); err == nil || !strings.Contains(err.Error(), "record the node certificate") {
		t.Fatalf("err = %v, want the node certificate's failure", err)
	}
	if c, _ := k8s.ReadCluster(kubernetesState(s).Cluster); c.NodeIP.Timeout != 99 {
		t.Fatalf("nodeIP.timeout = %d, want the cluster file written", c.NodeIP.Timeout)
	}
	if !slices.Equal(*acted, []string{"kubernetes:restart"}) {
		t.Errorf("acted on the loops %v, want them restarted for the new cluster", *acted)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.Calls, *acted = nil, nil
	resp, err := send()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"chalkos-kubernetes.service", "kubelet.service"}) || !slices.Equal(*acted, []string{"kubernetes:restart"}) {
		t.Errorf("the retry restarted %v, acted on the loops %v", resp.RestartedUnits, *acted)
	}
}

// A share delivered alone after a slot whose documents could not be written for the granted
// units writes them before it restarts the units the failed delivery changed, and keeps the
// baseline while it cannot; once it is applied whole, a retry of the config restarts nothing.
func TestApplyConfigWritesTheGrantedConfigForAShareAfterAFailure(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	// A file where demo's credentials go.
	credentials := filepath.Join(s.Loader.RunDir, "credentials", "demo")
	if err := os.RemoveAll(credentials); err != nil {
		t.Fatal(err)
	}
	write(t, credentials, "")
	next := strings.Replace(workerConfig, "token: s3cret", "token: n3w", 1)
	if _, err := sendConfig(s, next); err == nil || !strings.Contains(err.Error(), "write the config for the granted units") {
		t.Fatalf("err = %v, want the granted units' config to fail", err)
	}
	share := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	send := func() (*nodev1.ApplyConfigResponse, error) {
		resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: share})
		if err != nil {
			return nil, err
		}
		return resp, nil
	}
	r.Calls = nil
	if _, err := send(); err == nil || !strings.Contains(err.Error(), "write the config for the granted units") {
		t.Fatalf("err = %v, want the granted units' config to fail again", err)
	}
	if slices.Contains(r.Calls, "systemctl try-restart demo.service") {
		t.Errorf("ran %v, want demo left alone on the files from before", r.Calls)
	}
	if _, err := os.Stat(s.Paths.EffectsBaseline); err != nil {
		t.Fatalf("baseline after a share that failed: %v", err)
	}
	if err := os.Remove(credentials); err != nil {
		t.Fatal(err)
	}
	var credential string
	r.Before = func(line string) {
		if line == "systemctl try-restart demo.service" {
			b, _ := os.ReadFile(filepath.Join(credentials, "demo.token"))
			credential = string(b)
		}
	}
	resp, err := send()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"chalkos-kubernetes.service", "demo.service", "kubelet.service"}) || credential != "n3w" {
		t.Errorf("restarted %v, demo's credential %q when it restarted; want demo on the new one", resp.RestartedUnits, credential)
	}
	if _, err := os.Stat(s.Paths.EffectsBaseline); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("baseline after a delivery applied whole: %v", err)
	}
	r.Before = nil
	if resp, err = sendConfig(s, next); err != nil || len(resp.RestartedUnits) != 0 {
		t.Errorf("the retry of the config restarted %v: %v", resp.GetRestartedUnits(), err)
	}
}

// A cluster file that differs from the one the running slot's config gives, as one a boot whose
// config loader failed left missing, restarts the kubelet too.
func TestApplyConfigRestartsForAClusterFileThatDiffers(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(kubernetesState(s).Cluster); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl restart chalkos-kubernetes.service kubelet.service") {
		t.Errorf("ran %v", r.Calls)
	}
}

// The settings a cluster's certificates, etcd and allocated ranges were made for are refused,
// also when the node's cluster file is missing, as after a boot whose loader failed.
func TestApplyConfigRefusesChangedFixedSettings(t *testing.T) {
	for field, spec := range map[string]string{
		"ipFamilies":   "{ipFamilies: [ipv4, ipv6]}",
		"podCIDRs":     "{podCIDRs: {ipv4: 10.245.0.0/16}}",
		"serviceCIDRs": "{serviceCIDRs: {ipv4: 10.97.0.0/16}}",
		"dnsIPs":       "{dnsIPs: {ipv4: 10.96.0.53}}",
		"domain":       "{domain: k8s.example.org}",
	} {
		t.Run(field, func(t *testing.T) {
			s, r := clusterServer(t, k8s.KindWorker)
			if _, err := sendConfig(s, workerConfig); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(kubernetesState(s).Cluster); err != nil {
				t.Fatal(err)
			}
			r.Calls = nil
			_, err := sendConfig(s, withClusterSpec(spec))
			if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), field+" from") {
				t.Fatalf("err = %v", err)
			}
			if len(r.Calls) != 0 {
				t.Errorf("ran %v", r.Calls)
			}
			if exists(kubernetesState(s).Cluster) {
				t.Error("wrote the refused cluster")
			}
		})
	}
}

// A node holding a share keeps its type: its certificates are those of its kind, and a control
// plane's etcd data stays its own. The type is compared with the share the node holds, also when
// the stored config gives no cluster, and a share of the new type delivered with the config does
// not change it. A node without a share takes any type.
func TestApplyConfigRefusesAnotherNodeType(t *testing.T) {
	controlPlane := strings.Replace(workerConfig, "type: worker", "type: controlplane", 1)
	const refused = `the node's type from "worker" to "controlplane"`
	for name, tc := range map[string]struct {
		share, stored bool
		delivered     *nodev1.Materials
		want          string
	}{
		"a stored cluster":                 {true, true, nil, refused},
		"no stored cluster":                {true, false, nil, refused},
		"a share of the new type with it":  {true, true, kubernetestest.Materials(t, k8s.KindControlPlane, "n1"), refused},
		"no share":                         {false, true, nil, ""},
		"the first config without a share": {false, false, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := configServer(t)
			addKubernetes(t, s, k8s.KindWorker, tc.share, readsWrittenCluster)
			kubernetesImage(t, s)
			if tc.stored {
				if _, err := sendConfig(s, workerConfig); err != nil {
					t.Fatal(err)
				}
			}
			r.Calls = nil
			_, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: controlPlane, Materials: tc.delivered})
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				if c, err := k8s.ReadCluster(kubernetesState(s).Cluster); err != nil || c.Kind != k8s.KindControlPlane {
					t.Errorf("cluster = %+v, %v", c, err)
				}
				return
			}
			if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v", err)
			}
			if len(r.Calls) != 0 {
				t.Errorf("ran %v", r.Calls)
			}
			if c, err := k8s.ReadCluster(kubernetesState(s).Cluster); err != nil || c.Kind != k8s.KindWorker {
				t.Errorf("cluster = %+v, %v; want the worker's kept", c, err)
			}
		})
	}
}

// The kubelet applies the node's labels and taints only when it registers the node, so a node
// holding a share refuses changes to them, before anything runs; pkg/rules tests each field. The
// first Node document and a node without a share take any.
func TestApplyConfigRefusesChangedRegistrationFields(t *testing.T) {
	node := func(spec string) string {
		return strings.Replace(workerConfig, "nodeIP: {addresses: [192.168.100.21]}}", "nodeIP: {addresses: [192.168.100.21]}, "+spec+"}", 1)
	}
	labelled := node("labels: {node.kubernetes.io/storage: ssd}")
	for name, tc := range map[string]struct {
		share         bool
		before, after string
		want          []string
	}{
		"labels added":   {true, workerConfig, labelled, []string{`Node/default: spec.labels: `, "kubectl label"}},
		"the first Node": {true, "", labelled, nil},
		"no share":       {false, workerConfig, labelled, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := configServer(t)
			addKubernetes(t, s, k8s.KindWorker, tc.share, readsWrittenCluster)
			writeFacts(t, s, kubernetesState(s).Cluster)
			kubernetesImage(t, s)
			if tc.before != "" {
				if _, err := sendConfig(s, tc.before); err != nil {
					t.Fatal(err)
				}
			}
			r.Calls = nil
			_, err := sendConfig(s, tc.after)
			if tc.want == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if codeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("err = %v", err)
			}
			for _, want := range append(tc.want, "applies when the node registers with the cluster", "or reinstall the node") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want %q", err, want)
				}
			}
			if len(r.Calls) != 0 {
				t.Errorf("ran %v", r.Calls)
			}
		})
	}
}

// A changed cluster starts a control plane's loop again once the one before ended.
func TestApplyConfigRestartsTheControlPlaneLoop(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		var mu sync.Mutex
		var events []string
		record := func(e string) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, e)
		}
		seen := func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(events)
		}
		s, _ := clusterServer(t, k8s.KindControlPlane, func(o *kubernetesplugin.Options) {
			o.Hooks.ControlPlane = func(ctx context.Context, _ kpki.Secrets, applied func(int)) error {
				record("start")
				applied(1)
				<-ctx.Done()
				// A loop that takes a while to end must have ended before the next starts.
				time.Sleep(50 * time.Millisecond)
				record("end")
				return ctx.Err()
			}
		})
		p := kubernetesState(s)
		ips, err := p.ReadNodeIPs()
		if err != nil {
			t.Fatal(err)
		}
		if err := p.WritePin(ips); err != nil {
			t.Fatal(err)
		}
		write(t, p.BootstrappedMarker(), "")
		startKubernetes(t, s)
		testwait.Eventually(t, "the first loop", func() bool { return len(seen()) == 1 })

		config := strings.Replace(workerConfig, "type: worker", "type: controlplane", 1)
		if _, err := sendConfig(s, config); err != nil {
			t.Fatal(err)
		}
		testwait.Eventually(t, "the loop after the first config", func() bool { return len(seen()) == 3 })
		if _, err := sendConfig(s, strings.Replace(config, `port: apiserver}}, `, `port: apiserver}}, nodeIP: {timeout: 99}, `, 1)); err != nil {
			t.Fatal(err)
		}
		testwait.Eventually(t, "the loop after the changed cluster", func() bool { return len(seen()) == 5 })
		if got := seen(); !slices.Equal(got, []string{"start", "end", "start", "end", "start"}) {
			t.Errorf("events = %v", got)
		}
	})
}

// Without a stored cluster, as on a node whose stored config holds no Cluster document, the
// fixed settings have nothing to compare with.
func TestApplyConfigFirstClusterIsNotCompared(t *testing.T) {
	s, _ := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, withClusterSpec("{podCIDRs: {ipv4: 10.245.0.0/16}}")); err != nil {
		t.Fatal(err)
	}
}

// Ranges and addresses compare as what they denote, not as they are spelt.
func TestApplyConfigComparesRangesCanonically(t *testing.T) {
	s, _ := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, withClusterSpec(`{ipFamilies: [ipv4, ipv6], serviceCIDRs: {ipv4: 10.96.0.0/12, ipv6: "fd00:10:96::/108"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := sendConfig(s, withClusterSpec(`{ipFamilies: [ipv4, ipv6], serviceCIDRs: {ipv4: 10.96.0.0/12, ipv6: "fd00:10:96:0::/108"}, dnsIPs: {ipv6: "fd00:10:96:0::a"}}`)); err != nil {
		t.Fatal(err)
	}
	_, err := sendConfig(s, withClusterSpec(`{ipFamilies: [ipv4, ipv6], serviceCIDRs: {ipv4: 10.96.0.0/12, ipv6: "fd00:10:97::/108"}}`))
	if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "serviceCIDRs") {
		t.Errorf("another range: err = %v", err)
	}
}

// A control plane applies the objects of changed Addon documents at once, without restarting
// a unit, from the config stored by then.
func TestApplyConfigAppliesChangedAddons(t *testing.T) {
	applied := make(chan string, 10)
	var s *Server
	s, r := clusterServer(t, k8s.KindControlPlane, func(o *kubernetesplugin.Options) {
		// The loop reports the last object it would apply: chalkos's add-ons, then the objects of
		// the Addon documents stored by then.
		o.Hooks.ControlPlane = func(ctx context.Context, _ kpki.Secrets, _ func(int)) error {
			c, err := k8s.ReadCluster(kubernetesState(s).Cluster)
			if err != nil {
				return err
			}
			objects, err := addons.Render(c)
			if err != nil {
				return err
			}
			dir, err := s.Loader.Slot()
			if err != nil {
				return err
			}
			stored, _, err := slot.Read(dir)
			if err != nil {
				return err
			}
			extra, err := translate.AddonObjects(stored.Documents)
			if err != nil {
				return err
			}
			objects = append(objects, extra...)
			last, _ := objects[len(objects)-1]["metadata"].(map[string]any)
			applied <- fmt.Sprint(last["name"])
			<-ctx.Done()
			return ctx.Err()
		}
	})
	p := kubernetesState(s)
	ips, err := p.ReadNodeIPs()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.WritePin(ips); err != nil {
		t.Fatal(err)
	}
	write(t, p.BootstrappedMarker(), "")
	config := strings.Replace(workerConfig, "type: worker", "type: controlplane", 1)
	if _, err := sendConfig(s, config); err != nil {
		t.Fatal(err)
	}
	if got := <-applied; got != "kube-dns" {
		t.Errorf("applied up to %s, want chalkos's add-ons alone", got)
	}

	r.Calls = nil
	resp, err := sendConfig(s, config+`---
apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Addon
metadata: {name: apps}
spec: {objects: [{apiVersion: v1, kind: Namespace, metadata: {name: apps}}]}
`)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-applied:
		if got != "apps" {
			t.Errorf("applied up to %s, want the Addon's namespace", got)
		}
	case <-time.After(time.Minute):
		t.Fatal("the changed Addon documents were not applied")
	}
	if len(resp.RestartedUnits) != 0 || slices.ContainsFunc(r.Calls, func(c string) bool { return strings.HasPrefix(c, "systemctl restart") }) {
		t.Errorf("restarted %v, ran %v", resp.RestartedUnits, r.Calls)
	}
}

// A worker applies no Addon documents: chalkctl delivers none to it, and a changed one it is
// given anyway restarts no unit.
func TestApplyConfigOnAWorkerKeepsChangedAddons(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	resp, err := sendConfig(s, workerConfig+`---
apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Addon
metadata: {name: apps}
spec: {objects: [{apiVersion: v1, kind: Namespace, metadata: {name: apps}}]}
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.RestartedUnits) != 0 || slices.ContainsFunc(r.Calls, func(c string) bool { return strings.Contains(c, "restart") }) {
		t.Errorf("restarted %v, ran %v", resp.RestartedUnits, r.Calls)
	}
}

// factsPayload are the flavor facts of an image.json.
func factsPayload(t *testing.T, imageJSON string) *anypb.Any {
	t.Helper()
	p, err := k8s.FactsPayload([]byte(imageJSON))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A delivery is refused with materials the image does not declare, and with the materials of
// another cluster than those the node holds.
func TestApplyConfigRefusesUndeclaredMaterials(t *testing.T) {
	worker, _ := kubernetesServer(t, k8s.KindWorker, true)
	undeclared := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	undeclared.Materials = append(undeclared.Materials, &nodev1.Material{Name: "undeclared", Type: "random", Current: []byte("x")})
	_, err := deliver(context.Background(), worker, kubernetesIdentity("n1"), &nodev1.ApplyConfigRequest{Materials: undeclared})
	if want := "the materials name undeclared, which the image does not declare"; codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), want) {
		t.Errorf("undeclared: %v, want %q", err, want)
	}
	older := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	newer := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	newer.StoreVersion = 9
	if _, err := deliver(context.Background(), worker, kubernetesIdentity("n1"), &nodev1.ApplyConfigRequest{Materials: newer}); err != nil {
		t.Fatal(err)
	}
	_, err = deliver(context.Background(), worker, kubernetesIdentity("n1"), &nodev1.ApplyConfigRequest{Materials: older})
	if want := "the node holds materials of store version 9, newer than the delivered ones' 0"; codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) {
		t.Errorf("older: %v, want %q", err, want)
	}
	edge := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	edge.Cluster = "edge"
	_, err = deliver(context.Background(), worker, kubernetesIdentity("n1"), &nodev1.ApplyConfigRequest{Materials: edge})
	if want := "the node holds the materials of cluster lab; a node moves to another cluster by a reinstall"; codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) {
		t.Errorf("another cluster: %v, want %q", err, want)
	}
}

// A delivery that changes a material granted to a unit try-restarts the unit after its effects,
// as the unit reads its credentials when it starts; one whose granted materials are unchanged
// restarts nothing for them.
func TestDeliveryRestartsGrantedUnits(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	d := secretstest.KubernetesDeclarations()
	d.GrantTo = map[string][]string{"demo.service": {"kubeletClient"}}
	declared, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	s.Loader.Contract.Secrets = declared
	ms := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	restarts := func() int {
		n := 0
		for _, c := range r.Calls {
			if strings.HasPrefix(c, "systemctl try-restart") && strings.Contains(c, "demo.service") {
				n++
			}
		}
		return n
	}
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: workerConfig, Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if restarts() != 1 {
		t.Fatalf("the first delivery ran %v, want demo.service try-restarted once", r.Calls)
	}
	r.Calls = nil
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: workerConfig, Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if restarts() != 0 {
		t.Errorf("a delivery of the same materials ran %v, want no restart of demo.service", r.Calls)
	}
}

// A delivery whose effects fail once it granted changed materials still restarts the units they
// are granted to: its retry finds their files current and would restart nothing.
func TestDeliveryRestartsGrantedUnitsWhenItsEffectsFail(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	d := secretstest.KubernetesDeclarations()
	d.GrantTo = map[string][]string{"demo.service": {"kubeletClient"}}
	declared, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	s.Loader.Contract.Secrets = declared
	r.Rules, r.Calls = []tooltest.Rule{{Prefix: "systemctl restart chalkos-kubernetes.service kubelet.service", Err: errors.New("exit status 1")}}, nil
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: kubernetestest.Materials(t, k8s.KindWorker, "n1")}); err == nil {
		t.Fatal("the delivery whose restart fails passed")
	}
	if !slices.ContainsFunc(r.Calls, func(c string) bool {
		return strings.HasPrefix(c, "systemctl try-restart") && strings.Contains(c, "demo.service")
	}) {
		t.Errorf("ran %v, want demo.service try-restarted", r.Calls)
	}
}

// grantedDemo is a worker node whose image grants demo.service the kubelet client certificate, and
// which holds materials delivered with config; the files granted to demo.service last changed at
// changed.
func grantedDemo(t *testing.T, changed time.Time) (*Server, *tooltest.Runner, *nodev1.Materials) {
	t.Helper()
	s, r := clusterServer(t, k8s.KindWorker)
	d := secretstest.KubernetesDeclarations()
	d.GrantTo = map[string][]string{"demo.service": {"kubeletClient"}}
	declared, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	s.Loader.Contract.Secrets = declared
	ms := kubernetestest.Materials(t, k8s.KindWorker, "n1")
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: workerConfig, Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(materials.GrantDir(s.Loader.RunDir, "demo.service"), changed, changed); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	return s, r, ms
}

// showDemo is the rule that has systemctl show demo.service in state, started at since.
func showDemo(state string, since time.Time) tooltest.Rule {
	at := ""
	if !since.IsZero() {
		at = since.UTC().Format("Mon 2006-01-02 15:04:05.000000 UTC")
	}
	return tooltest.Rule{
		Prefix: "systemctl show --timestamp=us+utc --property=Names,ActiveState,InactiveExitTimestamp demo.service",
		Out:    "Names=demo.service\nActiveState=" + state + "\nInactiveExitTimestamp=" + at + "\n",
	}
}

// Status reports a granted unit as pending while it runs but started before its files last
// changed, or failed; not once it started since, nor while it is inactive. Status only reads.
func TestStatusReportsPendingUnits(t *testing.T) {
	changed := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		state string
		since time.Time
		want  []string
	}{
		{"started before", "active", changed.Add(-time.Second), []string{"demo.service"}},
		{"starting since before", "activating", changed.Add(-time.Second), []string{"demo.service"}},
		{"started since", "active", changed.Add(time.Microsecond), nil},
		{"failed", "failed", changed.Add(time.Second), []string{"demo.service"}},
		{"inactive", "inactive", time.Time{}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, r, _ := grantedDemo(t, changed)
			r.Rules = append([]tooltest.Rule{showDemo(c.state, c.since)}, r.Rules...)
			st, err := s.Status(context.Background(), &nodev1.StatusRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if got := st.GetMaterials().GetPendingUnits(); !slices.Equal(got, c.want) || len(st.GetMaterials().GetMaterials()) == 0 {
				t.Errorf("materials %v, want pending units %v", st.GetMaterials(), c.want)
			}
			for _, call := range r.Calls {
				if strings.HasPrefix(call, "systemd-run") || strings.Contains(call, "start") && !strings.HasPrefix(call, "systemctl show") {
					t.Errorf("Status ran %q", call)
				}
			}
		})
	}
}

// A node that cannot tell which granted units are pending reports no materials, so no reader
// takes the materials it holds for materials in use.
func TestStatusWithoutUnitStatesReportsNoMaterials(t *testing.T) {
	s, r, _ := grantedDemo(t, time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	r.Rules = append([]tooltest.Rule{{Prefix: "systemctl show --timestamp", Err: errors.New("exit status 1")}}, r.Rules...)
	st, err := s.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if st.Materials != nil || !slices.ContainsFunc(st.Errors, func(e *nodev1.SectionError) bool { return e.Section == "materials" }) {
		t.Errorf("materials %v, errors %v; want none and the section's error", st.Materials, st.Errors)
	}
}

// A delivery whose granted files are current restarts the granted units that started before the
// files last changed, as after a restart that failed; it restarts none that started since.
func TestDeliveryRestartsPendingUnits(t *testing.T) {
	changed := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	restarted := func(r *tooltest.Runner) bool {
		return slices.ContainsFunc(r.Calls, func(c string) bool {
			return strings.HasPrefix(c, "systemctl try-restart") && strings.Contains(c, "demo.service")
		})
	}
	s, r, ms := grantedDemo(t, changed)
	r.Rules = append([]tooltest.Rule{showDemo("active", changed.Add(-time.Second))}, r.Rules...)
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if !restarted(r) {
		t.Errorf("the retry ran %v, want demo.service try-restarted", r.Calls)
	}
	s, r, ms = grantedDemo(t, changed)
	r.Rules = append([]tooltest.Rule{showDemo("active", changed.Add(time.Second))}, r.Rules...)
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if restarted(r) {
		t.Errorf("the retry ran %v, want no restart of demo.service", r.Calls)
	}
}

// A delivery restarts a granted unit that failed, as one whose restart onto its files failed
// before, with systemctl restart: try-restart leaves a failed unit as it is.
func TestDeliveryRevivesFailedGrantedUnits(t *testing.T) {
	changed := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	s, r, ms := grantedDemo(t, changed)
	r.Rules = append([]tooltest.Rule{showDemo("failed", changed.Add(time.Second))}, r.Rules...)
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl restart demo.service") || slices.ContainsFunc(r.Calls, func(c string) bool {
		return strings.HasPrefix(c, "systemctl try-restart") && strings.Contains(c, "demo.service")
	}) {
		t.Errorf("the retry ran %v, want demo.service restarted, not try-restarted", r.Calls)
	}
}
