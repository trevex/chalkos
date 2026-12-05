package chalkd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	corev1 "k8s.io/api/core/v1"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/api/kubernetes/v1/kubernetesv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	kubernetesplugin "github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/effects"
	"github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/hook"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/kubetest"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	"github.com/trevex/chalkos/pkg/kubernetes/nodeip"
	"github.com/trevex/chalkos/pkg/tool/tooltest"
)

// kubernetesServer is an installed node of the kind with the files chalkd reads; with a share
// when share is set. Its control plane applies 19 objects at once; adjust changes the options
// its Kubernetes flavor is built with.
func kubernetesServer(t *testing.T, kind string, share bool, adjust ...func(*kubernetesplugin.Options)) (*Server, *tooltest.Runner) {
	t.Helper()
	s, r := installedServer(t, section("", ""), false)
	addKubernetes(t, s, kind, share, adjust...)
	return s, r
}

// readsWrittenCluster has the Kubernetes flavor read the cluster file the server's loader writes.
func readsWrittenCluster(o *kubernetesplugin.Options) { o.ClusterFile = o.Paths.Cluster }

// addKubernetes gives s the Kubernetes flavor of a node of the kind with the files chalkd reads;
// with a share when share is set. adjust changes the options the flavor is built with.
func addKubernetes(t *testing.T, s *Server, kind string, share bool, adjust ...func(*kubernetesplugin.Options)) *kubernetesplugin.Plugin {
	t.Helper()
	root := t.TempDir()
	paths := kubernetestest.Paths(root, s.Paths.StateDir)
	o := kubernetesplugin.Options{
		Paths: paths,
		// The image.json is the test's to write; the cluster file the server writes is not the one
		// the flavor reads unless the test says so.
		ImageFile:   kubernetestest.ImageFile(paths),
		ClusterFile: kubernetestest.ClusterFile(root),
		Hooks: kubernetesplugin.Hooks{
			Slot:              s.Loader.Slot,
			Objects:           kubernetestest.NoObjects,
			ControlPlane:      kubernetestest.AppliedAtOnce,
			Node:              kubernetestest.NodeReady,
			Pods:              kubernetestest.NoPods,
			EtcdEndpoints:     kubernetestest.NoEtcdEndpoints,
			ClusterAnswers:    kubernetestest.NoClusterAnswers,
			CheckControlPlane: kubernetestest.ControlPlaneCurrent,
			APIClient:         kubernetestest.EmptyAPIServer,
		},
	}
	for _, f := range adjust {
		f(&o)
	}
	k := kubernetesplugin.New(s, o)
	declareKubernetes(t, s)
	// The loops a test started would run on against its removed files, and load the tests after
	// it, until the test binary ends.
	t.Cleanup(k.Stop)
	s.Plugins = chalkdtest.Plugins(t, s, flavor.Kubernetes, k)
	s.HookTable = kubernetesHooks(t, k)
	addFlavorEffects(t, s)
	prepareErrorHint(t, s)
	s.Loader.Writer = k
	kubernetestest.WriteNode(t, paths, kind, share)
	return k
}

// kubernetesHooks is the hook table of a Kubernetes image: the flavor's built-in hooks, of the
// roles its module gives them.
func kubernetesHooks(t *testing.T, k *kubernetesplugin.Plugin) *hook.Table {
	t.Helper()
	roles := map[string]string{kubernetesplugin.IssueNodeCertificateHook: hook.RoleNode, k8s.RevokeHook: hook.RoleAdmin}
	table := hook.Table{APIVersion: hook.TableAPIVersion, Flavor: flavor.Kubernetes, Hooks: map[string]hook.Entry{}}
	for _, h := range k.Hooks() {
		schema, err := protojson.Marshal(h.Schema())
		if err != nil {
			t.Fatal(err)
		}
		table.Hooks[h.Name()] = hook.Entry{Builtin: true, Role: roles[h.Name()], Schema: schema}
	}
	data, err := json.Marshal(table)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := hook.ParseTable(data)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// declareKubernetes has the running image of s declare the Kubernetes images' materials.
func declareKubernetes(t *testing.T, s *Server) {
	t.Helper()
	data, err := json.Marshal(secretstest.KubernetesDeclarations())
	if err != nil {
		t.Fatal(err)
	}
	// A test that loads the contract again from its directory keeps them.
	write(t, contractFile(s, contract.SecretsFile), string(data))
	s.Loader.Contract.Secrets = data
}

// kubernetesOf is the Kubernetes flavor of s.
func kubernetesOf(s *Server) *kubernetesplugin.Plugin {
	for _, p := range s.Plugins.All() {
		if k, ok := p.(*kubernetesplugin.Plugin); ok {
			return k
		}
	}
	return nil
}

// kubernetesState is the state the Kubernetes flavor of s reads and writes.
func kubernetesState(s *Server) knode.State { return knode.State{Paths: kubernetesOf(s).Paths()} }

// imageFileOf is the image.json the Kubernetes flavor of s reads.
func imageFileOf(s *Server) string { return kubernetestest.ImageFile(kubernetesState(s).Paths) }

// kubernetesClient is the client of the Kubernetes flavor over c.
func kubernetesClient(c *client.Conn) kubernetesv1connect.KubernetesServiceClient {
	return kubernetesv1connect.NewKubernetesServiceClient(c.RPC())
}

// kubernetesStatus is the state of s's Kubernetes as its flavor serves it; nil on an image without
// the Kubernetes flavor.
func kubernetesStatus(t *testing.T, s *Server) *kubernetesv1.StatusResponse {
	t.Helper()
	if s.Plugins.Flavor() != flavor.Kubernetes {
		return nil
	}
	return kubernetestest.Status(t, kubernetesOf(s))
}

func TestStatusKubernetes(t *testing.T) {
	waiting, _ := kubernetesServer(t, k8s.KindControlPlane, true)
	bootstrapped, _ := kubernetesServer(t, k8s.KindControlPlane, true)
	write(t, kubernetesState(bootstrapped).BootstrappedMarker(), "")
	noShare, _ := kubernetesServer(t, k8s.KindWorker, false)
	worker, _ := kubernetesServer(t, k8s.KindWorker, true, func(o *kubernetesplugin.Options) {
		o.Hooks.Node = func(context.Context) (*corev1.Node, error) { return nil, errors.New("connection refused") }
	})
	noAddress, _ := kubernetesServer(t, k8s.KindWorker, true)
	kubernetestest.WithoutAddress(t, kubernetesState(noAddress).Paths, "no node address matches the default filter (the node has no addresses)")
	preparing, _ := kubernetesServer(t, k8s.KindControlPlane, true)
	kubernetestest.WithoutAddress(t, kubernetesState(preparing).Paths, "")
	otherKind, _ := kubernetesServer(t, k8s.KindWorker, false)
	kubernetestest.OtherKindsMaterials(t, kubernetesState(otherKind).Paths)
	noFirewall, _ := kubernetesServer(t, k8s.KindWorker, true)
	kubernetestest.WithoutFirewall(t, kubernetesState(noFirewall).Paths)
	// The preparation picked the address and still writes the certificates.
	writing, _ := kubernetesServer(t, k8s.KindWorker, true)
	if err := os.Remove(kubernetesState(writing).PreparedMarker()); err != nil {
		t.Fatal(err)
	}
	// A dual-stack worker whose Node has a pod range of one family only, as when the control plane
	// runs with that family alone.
	dualStack := func(podCIDRs ...string) *Server {
		s, _ := kubernetesServer(t, k8s.KindWorker, true, func(o *kubernetesplugin.Options) {
			o.Hooks.Node = func(context.Context) (*corev1.Node, error) { return kubernetestest.ReadyNode(podCIDRs...), nil }
		})
		p := kubernetesState(s)
		c, err := k8s.ReadCluster(p.Cluster)
		if err != nil {
			t.Fatal(err)
		}
		c.IPFamilies = []nodeip.Family{nodeip.IPv4, nodeip.IPv6}
		c.PodCIDRs.IPv6, c.ServiceCIDRs.IPv6, c.DNSIPs.IPv6 = kubetest.PodCIDRs.IPv6, kubetest.ServiceCIDRs.IPv6, kubetest.DNSIPs.IPv6
		c.NodeCIDRMaskSizes.IPv6 = 64
		write(t, p.Cluster, kubetest.JSON(t, c))
		return s
	}
	plain, _ := installedServer(t, section("", ""), false)
	for name, tc := range map[string]struct {
		s    *Server
		want *kubernetesv1.StatusResponse
	}{
		"waiting":               {waiting, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_WAITING, Kind: "controlplane", State: "waiting for the cluster at https://192.168.100.11:6443; bootstrap only the first control plane of a new cluster"}},
		"bootstrapped":          {bootstrapped, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_BOOTSTRAPPED, Kind: "controlplane", State: "bootstrapped", NodeReady: "True"}},
		"no share":              {noShare, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_PREPARING, Kind: "worker", State: "no materials"}},
		"no address":            {noAddress, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_PREPARATION_FAILED, Kind: "worker", State: "preparation failed: no node address matches the default filter (the node has no addresses)"}},
		"share of another kind": {otherKind, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_PREPARATION_FAILED, Kind: "worker", State: "preparation failed: the node's materials are a controlplane's, but its config gives it the type worker"}},
		"firewall":              {noFirewall, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_PREPARATION_FAILED, Kind: "worker", State: "preparation failed: accept VXLAN to the node's address: exit status 1"}},
		"preparing":             {preparing, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_PREPARING, Kind: "controlplane", State: "preparing"}},
		"writing":               {writing, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_PREPARING, Kind: "worker", State: "preparing"}},
		"worker":                {worker, &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_JOINED, Kind: "worker", State: "joined", NodeReady: "unknown: connection refused"}},
		"dual-stack worker":     {dualStack("10.244.1.0/24", "fd00:10:244:1::/64"), &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_JOINED, Kind: "worker", State: "joined", NodeReady: "True"}},
		"no pod range yet":      {dualStack(), &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_JOINED, Kind: "worker", State: "joined", NodeReady: "True"}},
		"no ipv6 pod range": {dualStack("10.244.1.0/24"), &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_JOINED, Kind: "worker", NodeReady: "True",
			State: "joined: the Node has no ipv6 pod range; the control plane allocates ranges of the families the cluster was created with"}},
		"no Kubernetes": {plain, nil},
	} {
		if _, err := tc.s.Status(context.Background(), &nodev1.StatusRequest{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := kubernetesStatus(t, tc.s)
		if (got == nil) != (tc.want == nil) || got != nil && (got.Kind != tc.want.Kind || got.State != tc.want.State || got.Phase != tc.want.Phase || got.NodeReady != tc.want.NodeReady) {
			t.Errorf("%s: kubernetes status %v, want %v", name, got, tc.want)
		}
	}
}

// prepareErrorHint points the hint of the Kubernetes image's kubernetes effect at the preparation's
// error file of s's Kubernetes side, as the image points it at the node's.
func prepareErrorHint(t *testing.T, s *Server) {
	t.Helper()
	var declared map[string]effects.Definition
	if err := json.Unmarshal([]byte(readFile(t, contractFile(s, contract.EffectsFile))), &declared); err != nil {
		t.Fatal(err)
	}
	e, ok := declared["kubernetes"]
	if !ok || e.Hint == nil {
		t.Fatal("the Kubernetes image's kubernetes effect has no hint")
	}
	e.Hint.File = kubernetesState(s).PrepareError()
	declared["kubernetes"] = e
	data, err := json.Marshal(declared)
	if err != nil {
		t.Fatal(err)
	}
	writeContract(t, s, contract.EffectsFile, string(data))
}

// startKubernetes runs the loops of the Kubernetes flavor of s, as chalkd starts them in normal
// mode, until the test ends.
func startKubernetes(t *testing.T, s *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = kubernetesOf(s).Start(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}
