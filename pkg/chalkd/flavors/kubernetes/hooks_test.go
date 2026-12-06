package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/hook"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
)

// runHook runs the plugin's built-in hook name with args, given as JSON, and returns its answer.
func runHook(t *testing.T, p *Plugin, name, args string) *hookv1.RunResponse {
	t.Helper()
	hooks := p.Hooks()
	i := slices.IndexFunc(hooks, func(h hook.Handler) bool { return h.Name() == name })
	if i < 0 {
		t.Fatalf("no hook %s", name)
	}
	s := &structpb.Struct{}
	if err := s.UnmarshalJSON([]byte(args)); err != nil {
		t.Fatal(err)
	}
	resp, err := hooks[i].Run(context.Background(), hook.Call{Hook: name}, s)
	if err != nil {
		t.Fatalf("hook %s: %v", name, err)
	}
	return resp
}

// answerFacts decodes an OK answer's facts into v.
func answerFacts(t *testing.T, resp *hookv1.RunResponse, v any) {
	t.Helper()
	if resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Fatalf("answer %s %s %q, want OK", resp.Result, resp.GetReason().GetReason(), resp.Message)
	}
	data, err := resp.Facts.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

// denied checks that the answer is a denial for reason whose message holds want.
func denied(t *testing.T, resp *hookv1.RunResponse, reason, want string) {
	t.Helper()
	got := resp.GetReason().GetDomain() + "/" + resp.GetReason().GetReason()
	if resp.Result != hookv1.RunResponse_RESULT_DENIED || got != reason || !strings.Contains(resp.Message, want) {
		t.Errorf("answer %s %s %q, want DENIED %s %q", resp.Result, got, resp.Message, reason, want)
	}
}

// The built-in hooks chalkd hooks describe lists, with their arguments and facts.
func TestHooksDescribe(t *testing.T) {
	s, _ := kubernetesNode(t, k8s.KindWorker, true)
	got, err := protojson.MarshalOptions{Multiline: true}.Marshal(hook.Describe(s.Hooks()...))
	if err != nil {
		t.Fatal(err)
	}
	// protojson's spacing varies between runs; the golden is compact JSON, re-indented.
	var v any
	if err := json.Unmarshal(got, &v); err != nil {
		t.Fatal(err)
	}
	got, _ = json.MarshalIndent(v, "", "  ")
	golden := filepath.Join("testdata", "hooks.describe.json")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got)+"\n" {
		t.Errorf("the hooks' description differs from %s; run the test with UPDATE_GOLDEN=1 and review the diff:\n%s", golden, got)
	}
}

// The facts of a bootstrapped control plane: its status and its part in etcd, which leads; a
// worker's have no etcd part.
func TestFactsHook(t *testing.T) {
	t.Parallel()
	s, _, _ := memberNode(t, "cp2")
	var f korch.NodeFacts
	answerFacts(t, runHook(t, s, "facts", `{}`), &f)
	if f.Kind != korch.ControlPlane || f.Phase != "bootstrapped" || f.NodeReady != "True" || f.Versions.APIServer == "" ||
		!f.Etcd.Member || !f.Etcd.Voter || f.Etcd.Learner || !f.Etcd.Healthy || len(f.Etcd.ClusterID) != 16 {
		t.Errorf("a control plane's facts %+v", f)
	}
	w, _ := kubernetesNode(t, k8s.KindWorker, true)
	var wf korch.NodeFacts
	answerFacts(t, runHook(t, w, "facts", `{}`), &wf)
	if wf.Kind != k8s.KindWorker || wf.Phase != "joined" || wf.Etcd != (korch.NodeEtcd{}) {
		t.Errorf("a worker's facts %+v", wf)
	}
}

// etcd-quorum, etcd-health and etcd-members read etcd through the node's own member: the quorum
// holds while the other voters are healthy and waits while too few are; health and members report
// an unhealthy member rather than deny; a control plane that is no member denies NOT_ETCD_MEMBER.
func TestEtcdHooks(t *testing.T) {
	t.Parallel()
	s, _, members := memberNode(t, "cp2", "cp3")
	if resp := runHook(t, s, "etcd-quorum", `{"node": "n1", "reboot": true}`); resp.Result != hookv1.RunResponse_RESULT_OK || resp.Message != "without n1 etcd has 2 healthy voters of 3" {
		t.Errorf("etcd-quorum with three healthy voters: %s %q", resp.Result, resp.Message)
	}
	var h korch.EtcdHealth
	answerFacts(t, runHook(t, s, "etcd-health", `{}`), &h)
	if len(h.Etcd.Voters) != 3 || len(h.Etcd.Learners) != 0 || h.Etcd.Leader == "" || len(h.Etcd.ClusterID) != 16 {
		t.Errorf("etcd-health %+v", h)
	}
	stoppedMember(s)
	members["cp3"].Stop()
	if resp := runHook(t, s, "etcd-quorum", `{"node": "n1", "reboot": true}`); resp.Result != hookv1.RunResponse_RESULT_RETRY || !strings.Contains(resp.Message, "without n1 etcd has 1 healthy voter of 3") {
		t.Errorf("etcd-quorum with cp3 down: %s %q", resp.Result, resp.Message)
	}
	answerFacts(t, runHook(t, s, "etcd-health", `{}`), &h)
	i := slices.IndexFunc(h.Etcd.Voters, func(v korch.MemberHealth) bool { return v.Name == "cp3" })
	if i < 0 || h.Etcd.Voters[i].Healthy || h.Etcd.Voters[i].Unhealthy == "" {
		t.Errorf("etcd-health with cp3 down: %+v", h)
	}
	var m korch.EtcdMembers
	answerFacts(t, runHook(t, s, "etcd-members", `{}`), &m)
	if len(m.Members) != 3 || len(m.ClusterID) != 16 || m.Members[1].Name != "cp3" || m.Members[1].Unhealthy == "" || len(m.Members[0].ID) == 0 {
		t.Errorf("etcd-members with cp3 down: %+v", m)
	}

	// The node's own member down: etcd-health answers it alone, unhealthy.
	members["n1"].Stop()
	s.k.timing.EtcdTimeout = 2 * time.Second
	answerFacts(t, runHook(t, s, "etcd-health", `{}`), &h)
	if len(h.Etcd.Voters) != 1 || h.Etcd.Voters[0].Name != "n1" || h.Etcd.Voters[0].Healthy || h.Etcd.Leader != "" {
		t.Errorf("etcd-health with the node's own member down: %+v", h)
	}

	w, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	for _, name := range []string{"etcd-quorum", "etcd-health", "etcd-members"} {
		denied(t, runHook(t, w, name, map[bool]string{true: `{"node": "n1", "reboot": false}`, false: `{}`}[name == "etcd-quorum"]),
			korch.NotEtcdMember, "the node is not an etcd member")
	}
}

// etcd-remove-member denies what EtcdRemoveMember refused: the node's own member, an unknown one,
// one whose removal would break the quorum; it removes a stopped member by its ID.
func TestEtcdRemoveMemberHook(t *testing.T) {
	t.Parallel()
	s, _, members := memberNode(t, "cp2", "cp3")
	denied(t, runHook(t, s, "etcd-remove-member", `{"member": "n1"}`), korch.Refused, "chalkctl etcd leave n1")
	denied(t, runHook(t, s, "etcd-remove-member", `{"member": "cp9"}`), korch.MemberNotFound, "cp9")
	stoppedMember(s)
	members["cp3"].Stop()
	denied(t, runHook(t, s, "etcd-remove-member", `{"member": "cp2"}`), korch.QuorumAtRisk, "pass --ignore-quorum")
	var r korch.Removed
	answerFacts(t, runHook(t, s, "etcd-remove-member", `{"member": "cp3"}`), &r)
	if r.Removed.Name != "cp3" || r.Removed.ID == "" {
		t.Errorf("removed %+v", r)
	}
}

// etcd-leave takes the node out of etcd, as EtcdLeave does; a control plane that is no member is
// denied NOT_A_MEMBER.
func TestEtcdLeaveHook(t *testing.T) {
	t.Parallel()
	s, _, _ := memberNode(t, "cp2")
	if resp := runHook(t, s, "etcd-leave", `{}`); resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Fatalf("etcd-leave: %s %q", resp.Result, resp.Message)
	}
	checkLeft(t, s)
	w, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	denied(t, runHook(t, w, "etcd-leave", `{}`), korch.NotAMember, "the node is not an etcd member")
}

// drain cordons and evicts as DrainNode does and says what it did; it denies a drain of pods with
// emptyDir volumes without deleteEmptyDir, naming the flag to set, and a timeout that is no
// duration; uncordon makes the node schedulable again, once.
func TestDrainHooks(t *testing.T) {
	l := newDrainLab(t, 2, w1(false))
	resp := runHook(t, l.s, "drain", `{"node": "w1"}`)
	var d korch.Drained
	answerFacts(t, resp, &d)
	if !d.Marked || !slices.Equal(d.Evicted, []string{"default/guarded", "default/web-1"}) || !slices.Equal(d.Unmanaged, []string{"default/bare"}) ||
		resp.Message != "cordoned, evicted 2 pods, kept 4; keeps pods without a controller: default/bare; nothing starts them elsewhere, and they are deleted for good if the node stays down longer than their tolerations allow" {
		t.Errorf("drain = %+v %q", d, resp.Message)
	}
	var u korch.Uncordoned
	if answerFacts(t, runHook(t, l.s, "uncordon", `{"node": "w1"}`), &u); !u.Uncordoned {
		t.Error("w1 was not uncordoned")
	}
	if answerFacts(t, runHook(t, l.s, "uncordon", `{"node": "w1"}`), &u); u.Uncordoned {
		t.Error("w1 was uncordoned twice")
	}
	denied(t, runHook(t, l.s, "drain", `{"node": "w1", "timeout": "soon"}`), korch.Refused, `timeout "soon"`)

	e := newDrainLab(t, 0, w1(false))
	if err := e.cs.Tracker().Add(pod("default", "cache", "w1", "ReplicaSet", func(p *corev1.Pod) {
		p.Spec.Volumes = []corev1.Volume{{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
	})); err != nil {
		t.Fatal(err)
	}
	denied(t, runHook(t, e.s, "drain", `{"node": "w1"}`), korch.EmptyDirVolumes, "pods default/cache have emptyDir volumes, whose data an eviction deletes; pass --set kubernetes.deleteEmptyDir=true to evict them")
	answerFacts(t, runHook(t, e.s, "drain", `{"node": "w1", "deleteEmptyDir": true}`), &d)
	if !slices.Contains(d.Evicted, "default/cache") {
		t.Errorf("drain with deleteEmptyDir evicted %v", d.Evicted)
	}
}

// A drain that a PodDisruptionBudget never allows within its timeout is denied, not retried.
func TestDrainHookWaitsForTheBudget(t *testing.T) {
	l := newDrainLab(t, 1000, w1(false))
	denied(t, runHook(t, l.s, "drain", `{"node": "w1", "timeout": "50ms"}`), korch.DrainFailed, "default/guarded")
}

// A drain whose evicted pods do not stop within its timeout is denied too: drained again, through
// this control plane or another, it would wait as long.
func TestDrainHookTimesOut(t *testing.T) {
	l := newDrainLab(t, 0, w1(false))
	l.onEviction(func(*policyv1.Eviction) (bool, error) { return true, nil })
	denied(t, runHook(t, l.s, "drain", `{"node": "w1", "timeout": "1s"}`), korch.DrainFailed, "still run: they did not stop")
}

// node-ready waits for the node's Node to be Ready; components-current for its control plane's
// pods to run what its config names.
func TestReadyHooks(t *testing.T) {
	s, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	if err := s.k.state.MarkBootstrapped(time.Now()); err != nil {
		t.Fatal(err)
	}
	if resp := runHook(t, s, "node-ready", `{}`); resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("node-ready of a Ready Node: %s %q", resp.Result, resp.Message)
	}
	// The test's API server serves no static pods.
	if resp := runHook(t, s, "components-current", `{}`); resp.Result != hookv1.RunResponse_RESULT_RETRY || resp.GetRetryAfter().AsDuration() != retryAfter || !strings.Contains(resp.Message, "its control plane: kube-apiserver has no mirror pod yet") {
		t.Errorf("components-current without static pods: %s %q", resp.Result, resp.Message)
	}
	s.k.hooks.Node = func(context.Context) (*corev1.Node, error) {
		n := kubernetestest.ReadyNode()
		n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}
		return n, nil
	}
	if resp := runHook(t, s, "node-ready", `{}`); resp.Result != hookv1.RunResponse_RESULT_RETRY || resp.Message != "its Node is not Ready: False" {
		t.Errorf("node-ready of a Node not Ready: %s %q", resp.Result, resp.Message)
	}
}

// api-servers reports each control plane's API server pod and each Node's readiness.
func TestAPIServersHook(t *testing.T) {
	s, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	write(t, s.k.state.BootstrappedMarker(), "")
	notReady := kubernetestest.ReadyNode()
	notReady.Name = "w1"
	notReady.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}
	ready := kubernetestest.ReadyNode()
	ready.Name = "cp1"
	s.k.hooks.APIClient = func(k8s.Cluster, kpki.Secrets) (kubernetes.Interface, error) {
		return fake.NewClientset(
			mirrorPod("kube-apiserver", "cp1", "registry.k8s.io/kube-apiserver:v1.37.3", true),
			mirrorPod("kube-apiserver", "cp2", "registry.k8s.io/kube-apiserver:v1.37.2", false),
			mirrorPod("kube-scheduler", "cp1", "registry.k8s.io/kube-scheduler:v1.37.3", true),
			ready, notReady,
		), nil
	}
	resp := runHook(t, s, "api-servers", `{}`)
	var a korch.APIServers
	answerFacts(t, resp, &a)
	want := korch.APIServers{
		APIServers: []korch.APIServer{{Node: "cp1", Ready: true, Version: "1.37.3"}, {Node: "cp2", Version: "1.37.2"}},
		Nodes:      []korch.NodeReady{{Name: "cp1", Ready: true}, {Name: "w1"}},
	}
	if !slices.Equal(a.APIServers, want.APIServers) || !slices.Equal(a.Nodes, want.Nodes) || resp.Message != "API servers 1/2; Nodes 1/2" {
		t.Errorf("api-servers %+v %q, want %+v", a, resp.Message, want)
	}
	// An API server that does not answer is this node's, not ready.
	s.k.hooks.APIClient = func(k8s.Cluster, kpki.Secrets) (kubernetes.Interface, error) {
		cs := fake.NewClientset()
		cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("connection refused")
		})
		return cs, nil
	}
	resp = runHook(t, s, "api-servers", `{}`)
	answerFacts(t, resp, &a)
	if !slices.Equal(a.APIServers, []korch.APIServer{{Node: "n1"}}) || len(a.Nodes) != 0 || !strings.Contains(resp.Message, "connection refused") {
		t.Errorf("api-servers whose API server does not answer: %+v %q", a, resp.Message)
	}
	s.k.hooks.APIClient = func(k8s.Cluster, kpki.Secrets) (kubernetes.Interface, error) { return nil, errors.New("no share") }
	if resp := runHook(t, s, "api-servers", `{}`); resp.Result != hookv1.RunResponse_RESULT_DENIED {
		t.Errorf("api-servers without a client: %s %q", resp.Result, resp.Message)
	}
}
