package chalkctl

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/kubernetes"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	"github.com/trevex/chalkos/pkg/orchestration"
)

// testRetryAfter is the delay of the fake hooks' RETRY answers, where chalkd's hooks ask for 5s or
// 10s: chalkctl's tests run in real time.
const testRetryAfter = 10 * time.Millisecond

// kubernetesBundle is the Kubernetes descriptor and hook table the lab's Kubernetes images carry:
// test/fixtures/orchestration/kubernetes, which a check keeps equal to the image's, made fit for
// tests that run in real time, not in a synctest bubble. Its cluster health goes, as its looks
// every 10s and its 1-minute settle would make each run wait minutes; the goldens of
// modules/node/kubernetes/tests/orchestration test it. Its phases' timeouts go, so they are the
// run's gate wait, which rolloutQuorumWait sets and tests lower.
var kubernetesBundle = sync.OnceValues(func() ([]byte, []byte) {
	dir := filepath.Join("..", "..", "test", "fixtures", "orchestration", "kubernetes")
	orch, err := os.ReadFile(filepath.Join(dir, orchestration.File))
	if err != nil {
		panic(err)
	}
	hooks, err := os.ReadFile(filepath.Join(dir, hook.TableFile))
	if err != nil {
		panic(err)
	}
	var d map[string]any
	if err := json.Unmarshal(orch, &d); err != nil {
		panic(err)
	}
	delete(d, "health")
	for _, ph := range d["phases"].(map[string]any) {
		delete(ph.(map[string]any), "timeout")
	}
	if orch, err = json.Marshal(d); err != nil {
		panic(err)
	}
	return orch, hooks
})

// writeKubernetesBundle writes the lab's Kubernetes descriptor and hook table to an image's
// directory.
func writeKubernetesBundle(t *testing.T, dir string) {
	t.Helper()
	orch, hooks := kubernetesBundle()
	writeFile(t, filepath.Join(dir, orchestration.File), string(orch))
	writeFile(t, filepath.Join(dir, hook.TableFile), string(hooks))
}

// upgradeHooks is an upgradeFake's HookService: the Kubernetes descriptor's hooks, answered from
// the lab's fake cluster with the decisions chalkd's hooks make, pkg/kubernetes/orchestration's.
type upgradeHooks struct{ upgradeKubernetes }

func (n upgradeHooks) Run(ctx context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	if err := n.down(); err != nil {
		return nil, err
	}
	if n.flavor != flavor.Kubernetes || !runsKubernetes(n.imageName) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the image declares no hooks")
	}
	i := slices.IndexFunc(n.handlers(), func(h hook.Handler) bool { return h.Name() == req.Hook })
	if i < 0 {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "no hook %s", req.Hook)
	}
	resp, err := n.handlers()[i].Run(ctx, hook.Call{Hook: req.Hook, Cluster: req.Cluster, Run: req.Run, Step: req.Step, Target: req.Target, Self: n.name, Attempt: req.Attempt}, req.Args)
	if err != nil {
		return nil, err
	}
	if resp.Result == hookv1.RunResponse_RESULT_RETRY {
		resp.RetryAfter = durationpb.New(testRetryAfter)
	}
	return resp, nil
}

// handlers are the fake's hooks, of the names and types of chalkd's.
func (n upgradeHooks) handlers() []hook.Handler {
	reasons := func(name string) hook.Option { return hook.Reasons(korch.Reasons[name]...) }
	return []hook.Handler{
		hook.Read("facts", n.factsHook),
		hook.Read("plan", func(_ context.Context, _ hook.Call, a korch.PlanArgs) hook.Result[korch.PlanFacts] {
			return korch.Plan(a)
		}, reasons("plan")),
		hook.Read("etcd-quorum", n.quorumHook, reasons("etcd-quorum")),
		hook.Read("etcd-health", func(context.Context, hook.Call, hook.None) hook.Result[korch.EtcdHealth] {
			return hook.OK(korch.NewEtcdHealth(n.lab.members(), "c1"), "")
		}, reasons("etcd-health")),
		hook.Read("etcd-members", func(context.Context, hook.Call, hook.None) hook.Result[korch.EtcdMembers] {
			return hook.OK(korch.EtcdMembers{Members: n.lab.members(), ClusterID: "c1"}, "")
		}, reasons("etcd-members")),
		hook.Read("api-servers", n.apiServersHook, reasons("api-servers")),
		hook.Write("drain", n.drainHook, reasons("drain")),
		hook.Write("uncordon", n.uncordonHook, reasons("uncordon")),
		hook.Read("node-ready", n.nodeReadyHook),
		hook.Read("components-current", n.componentsCurrentHook),
	}
}

// members are etcd's members: the lab's control planes, cp1 leading, those of unhealthyMembers
// not answering.
func (l *upgradeLab) members() []korch.Member {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []korch.Member
	for _, name := range slices.Sorted(maps.Keys(l.nodes)) {
		if l.nodes[name].kind != kubernetes.KindControlPlane {
			continue
		}
		m := korch.Member{ID: fmt.Sprintf("%x", len(out)+1), Name: name, Leader: len(out) == 0}
		if slices.Contains(l.unhealthyMembers, name) {
			m.Unhealthy = "no answer"
		}
		out = append(out, m)
	}
	return out
}

func (n upgradeHooks) factsHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[korch.NodeFacts] {
	st, err := n.kubernetesStatus(ctx)
	if err != nil {
		return hook.Retry[korch.NodeFacts](testRetryAfter, "the node's Kubernetes status: %v", err)
	}
	var e korch.NodeEtcd
	for _, m := range n.lab.members() {
		if m.Name == n.name {
			e = korch.NodeEtcd{Member: true, Voter: true, Leader: m.Leader, Healthy: m.Unhealthy == "", ClusterID: "c1"}
		}
	}
	return hook.OK(korch.Facts(st, e), "")
}

// quorumHook records that etcd's members were read for the node the arguments name, which a
// control plane answers.
func (n upgradeHooks) quorumHook(_ context.Context, _ hook.Call, a korch.QuorumArgs) hook.Result[hook.None] {
	if n.kind != kubernetes.KindControlPlane {
		return hook.Denied[hook.None](korch.NotEtcdMember, "the node is a worker; ask a control-plane node")
	}
	n.lab.record("%s members", a.Node)
	return korch.Quorum(n.lab.members(), a)
}

func (n upgradeHooks) apiServersHook(context.Context, hook.Call, hook.None) hook.Result[korch.APIServers] {
	f := korch.APIServers{APIServers: []korch.APIServer{}, Nodes: []korch.NodeReady{}}
	n.lab.mu.Lock()
	defer n.lab.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(n.lab.nodes)) {
		node := n.lab.nodes[name]
		switch node.kind {
		case kubernetes.KindControlPlane:
			f.APIServers = append(f.APIServers, korch.APIServer{Node: name, Ready: !n.lab.stuck[name], Version: node.apiServerVersion()})
		case "":
			continue
		}
		f.Nodes = append(f.Nodes, korch.NodeReady{Name: name, Ready: !n.lab.notReady[name]})
	}
	return hook.OK(f, "")
}

// drainHook cordons the node and evicts its pods, as chalkd's drain: a drain whose pods do not
// stop is denied with DRAIN_FAILED, the node staying cordoned.
func (n upgradeHooks) drainHook(_ context.Context, _ hook.Call, a korch.DrainArgs) hook.Result[korch.Drained] {
	n.lab.record("%s drain", a.Node)
	n.lab.mu.Lock()
	defer n.lab.mu.Unlock()
	if n.lab.stopping[a.Node] {
		n.lab.cordoned[a.Node] = true
		return hook.Denied[korch.Drained](korch.DrainFailed, "drain %s: pods default/web still run: they did not stop; it stays cordoned", a.Node)
	}
	if a.DeleteEmptyDir {
		n.lab.emptyDir[a.Node] = true
	}
	marked, cordoned := n.lab.cordoned[a.Node]
	if !cordoned {
		n.lab.cordoned[a.Node], marked = true, true
	}
	d := korch.Drained{Marked: marked, Evicted: []string{"default/web"}, Kept: []string{}, Unmanaged: []string{"default/bare"}}
	return hook.OK(d, "%s", korch.DrainMessage(d))
}

func (n upgradeHooks) uncordonHook(_ context.Context, _ hook.Call, a korch.NodeArgs) hook.Result[korch.Uncordoned] {
	n.lab.awaitDrained(a.Node)
	n.lab.mu.Lock()
	defer n.lab.mu.Unlock()
	if !n.lab.cordoned[a.Node] {
		return hook.OK(korch.Uncordoned{}, "%s was not cordoned by an upgrade", a.Node)
	}
	delete(n.lab.cordoned, a.Node)
	n.lab.events = append(n.lab.events, a.Node+" uncordon")
	return hook.OK(korch.Uncordoned{Uncordoned: true}, "uncordoned")
}

func (n upgradeHooks) nodeReadyHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[hook.None] {
	st, err := n.kubernetesStatus(ctx)
	if err != nil {
		return hook.Retry[hook.None](testRetryAfter, "the node's Kubernetes status: %v", err)
	}
	if st.GetNodeReady() != "True" {
		return hook.Retry[hook.None](testRetryAfter, "its Node is not Ready: %s", st.GetNodeReady())
	}
	return hook.OK(hook.None{}, "its Node is Ready")
}

func (n upgradeHooks) componentsCurrentHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[hook.None] {
	st, err := n.kubernetesStatus(ctx)
	if err != nil {
		return hook.Retry[hook.None](testRetryAfter, "the node's Kubernetes status: %v", err)
	}
	if err := korch.ComponentsCurrent(st); err != nil {
		return hook.Retry[hook.None](testRetryAfter, "%v", err)
	}
	return hook.OK(hook.None{}, "its components are current")
}
