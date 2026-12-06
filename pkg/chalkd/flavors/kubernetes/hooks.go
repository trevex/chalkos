package kubernetes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/kubernetes/etcd"
	"github.com/trevex/chalkos/pkg/kubernetes/manifests"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	"github.com/trevex/chalkos/pkg/strs"
)

var _ flavor.Hooks = (*Plugin)(nil)

// retryAfter is how long a hook asks to wait before it is asked again, while what it reads does
// not answer or is not so yet.
const retryAfter = 5 * time.Second

// drainHookTimeout bounds a drain hook's call: the longest wait for pods a drain takes, the
// default's twice.
const drainHookTimeout = 2 * defaultDrainTimeout

// Hooks are the Kubernetes flavor's built-in hooks, which the descriptor of
// modules/node/kubernetes/orchestration.nix names: the node's facts, the plan of a change, etcd's
// quorum, health and members, the API servers' health, a node's drain and uncordon, its readiness
// and its components, and the etcd member's removal and leave.
func (p *Plugin) Hooks() []hook.Handler {
	return []hook.Handler{
		hook.Read("facts", p.factsHook),
		hook.Read("plan", func(_ context.Context, _ hook.Call, a korch.PlanArgs) hook.Result[korch.PlanFacts] {
			return korch.Plan(a)
		},
			hook.Reasons(korch.VersionsDiffer, korch.MajorDiffers, korch.MinorSkipped, korch.DowngradeUnsupported, korch.KubeletNewer, korch.KubeletTooOld, korch.VersionUnknown)),
		hook.Read("etcd-quorum", p.quorumHook, hook.Reasons(korch.NotEtcdMember, korch.Refused)),
		hook.Read("etcd-health", p.etcdHealthHook, hook.Reasons(korch.NotEtcdMember, korch.Refused)),
		hook.Read("etcd-members", p.etcdMembersHook, hook.Reasons(korch.NotEtcdMember, korch.Refused)),
		hook.Write("etcd-remove-member", p.removeMemberHook,
			hook.Reasons(korch.QuorumAtRisk, korch.NotEtcdMember, korch.MemberNotFound, korch.Refused)),
		hook.Write("etcd-leave", p.leaveHook, hook.Reasons(korch.NotAMember, korch.QuorumAtRisk, korch.Refused), hook.Timeout(5*time.Minute)),
		hook.Read("api-servers", p.apiServersHook, hook.Reasons(korch.NotEtcdMember, korch.Refused)),
		hook.Write("drain", p.drainHook, hook.Reasons(korch.EmptyDirVolumes, korch.DrainFailed, korch.NotEtcdMember, korch.Refused), hook.Timeout(drainHookTimeout)),
		hook.Write("uncordon", p.uncordonHook, hook.Reasons(korch.NotEtcdMember, korch.Refused)),
		hook.Read("node-ready", p.nodeReadyHook),
		hook.Read("components-current", p.componentsCurrentHook),
	}
}

// refusal is the answer of a hook whose call of the plugin failed with err: NOT_ETCD_MEMBER when
// the node is no etcd member, as another control plane may answer; RETRY while what it asks does
// not answer, or not in time; otherwise DENIED with reason.
func refusal[F any](err error, reason string) hook.Result[F] {
	if _, ok := errors.AsType[notEtcdMemberError](err); ok {
		return hook.Denied[F](korch.NotEtcdMember, "%v", err)
	}
	switch rpc.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeUnknown:
		return hook.Retry[F](retryAfter, "%v", err)
	}
	return hook.Denied[F](reason, "%v", err)
}

// hookMembers are etcd's members as the hooks give them, from the state read.
func hookMembers(st etcdState) []korch.Member {
	out := []korch.Member{}
	for _, m := range st.Members {
		km := korch.Member{ID: fmt.Sprintf("%x", m.ID), Name: m.Name, PeerURLs: m.PeerURLs, Learner: m.Learner, Leader: m.ID == st.Leader.ID && st.Leader.ID != 0}
		if err := st.Unhealthy[m.ID]; err != nil {
			km.Unhealthy = err.Error()
		}
		out = append(out, km)
	}
	return out
}

// factsHook answers the node's facts: its Kubernetes status and, on a control plane that is an
// etcd member, its part in etcd.
func (p *Plugin) factsHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[korch.NodeFacts] {
	k := p.k
	st, err := k.status(ctx)
	if err != nil {
		return hook.Retry[korch.NodeFacts](retryAfter, "the node's Kubernetes status: %v", err)
	}
	var e korch.NodeEtcd
	if cp, err := k.etcdMember(); err == nil {
		if es, err := k.etcdState(ctx); err == nil {
			e.ClusterID = es.ClusterID
			if self, ok, _ := k.ownMember(es.Members, cp.name); ok {
				e = korch.NodeEtcd{Member: true, Voter: !self.Learner, Learner: self.Learner, Leader: self.ID == es.Leader.ID,
					Healthy: es.Unhealthy[self.ID] == nil, ClusterID: es.ClusterID}
			}
		}
	}
	return hook.OK(korch.Facts(st, e), "")
}

// quorumHook says whether etcd keeps its quorum without the node the arguments name.
func (p *Plugin) quorumHook(ctx context.Context, _ hook.Call, a korch.QuorumArgs) hook.Result[hook.None] {
	st, err := p.k.etcdState(ctx)
	if err != nil {
		return refusal[hook.None](err, korch.Refused)
	}
	return korch.Quorum(hookMembers(st), a)
}

// etcdHealthHook answers etcd's voters and learners with their health, the leader and the
// cluster's ID; cluster health's expect decides on them. While the node's own member does not
// answer, it answers that member alone, unhealthy, so a phase that expects this node's etcd down
// matches it.
func (p *Plugin) etcdHealthHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[korch.EtcdHealth] {
	cp, err := p.k.etcdMember()
	if err != nil {
		return refusal[korch.EtcdHealth](err, korch.Refused)
	}
	st, err := p.k.etcdState(ctx)
	if rpc.CodeOf(err) == connect.CodeUnavailable {
		h := korch.NewEtcdHealth([]korch.Member{{Name: cp.name, Unhealthy: err.Error()}}, "")
		return hook.OK(h, "this node's etcd member does not answer: %v", err)
	}
	if err != nil {
		return refusal[korch.EtcdHealth](err, korch.Refused)
	}
	h := korch.NewEtcdHealth(hookMembers(st), st.ClusterID)
	healthy := 0
	for _, v := range h.Etcd.Voters {
		if v.Healthy {
			healthy++
		}
	}
	return hook.OK(h, "%d of %s healthy, leader %s", healthy, strs.Count(len(h.Etcd.Voters), "voter"), cmp.Or(h.Etcd.Leader, "none"))
}

// etcdMembersHook answers etcd's members with their health, and the cluster's ID. An unhealthy
// member is reported, not denied.
func (p *Plugin) etcdMembersHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[korch.EtcdMembers] {
	st, err := p.k.etcdState(ctx)
	if err != nil {
		return refusal[korch.EtcdMembers](err, korch.Refused)
	}
	return hook.OK(korch.EtcdMembers{Members: hookMembers(st), ClusterID: st.ClusterID}, "%s", strs.Count(len(st.Members), "member"))
}

// removeMemberHook removes an etcd member through this control plane.
func (p *Plugin) removeMemberHook(ctx context.Context, _ hook.Call, a korch.RemoveMemberArgs) hook.Result[korch.Removed] {
	m, err := p.removeMember(ctx, a.Member, a.Force, a.Leader)
	if _, ok := errors.AsType[*etcd.QuorumError](err); ok {
		return hook.Denied[korch.Removed](korch.QuorumAtRisk, "%v", err)
	}
	if rpc.CodeOf(err) == connect.CodeNotFound {
		return hook.Denied[korch.Removed](korch.MemberNotFound, "%v", err)
	}
	if err != nil {
		return refusal[korch.Removed](err, korch.Refused)
	}
	return hook.OK(korch.Removed{Removed: korch.Member{ID: fmt.Sprintf("%x", m.ID), Name: m.Name, PeerURLs: m.PeerURLs, Learner: m.Learner}}, "removed the etcd member %s", m)
}

// leaveHook takes the node out of etcd.
func (p *Plugin) leaveHook(ctx context.Context, _ hook.Call, a korch.LeaveArgs) hook.Result[hook.None] {
	err := p.leave(ctx, a.Force, a.Leader)
	if _, ok := errors.AsType[notEtcdMemberError](err); ok {
		return hook.Denied[hook.None](korch.NotAMember, "%v", err)
	}
	if _, ok := errors.AsType[*etcd.QuorumError](err); ok {
		return hook.Denied[hook.None](korch.QuorumAtRisk, "%v", err)
	}
	if err != nil {
		return refusal[hook.None](err, korch.Refused)
	}
	return hook.OK(hook.None{}, "the node left etcd; reinstall it to join the cluster again")
}

// apiServersHook answers each control plane's API server, as its mirror pod shows it, and each
// Node's readiness, through this control plane's API server; cluster health's expect decides on
// them. While that API server does not answer, it answers it alone, not ready, so a phase that
// expects this node's API server down matches it.
func (p *Plugin) apiServersHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[korch.APIServers] {
	cs, cp, err := p.k.apiClient(p.k.etcdMember)
	if err != nil {
		return refusal[korch.APIServers](err, korch.Refused)
	}
	down := func(err error) hook.Result[korch.APIServers] {
		return hook.OK(korch.APIServers{APIServers: []korch.APIServer{{Node: cp.name}}, Nodes: []korch.NodeReady{}}, "this node's API server does not answer: %v", err)
	}
	pods, err := cs.CoreV1().Pods(metav1.NamespaceSystem).List(ctx, metav1.ListOptions{LabelSelector: manifests.Selector("kube-apiserver"), ResourceVersion: "0"})
	if err != nil {
		return down(err)
	}
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{ResourceVersion: "0"})
	if err != nil {
		return down(err)
	}
	f := korch.APIServers{APIServers: []korch.APIServer{}, Nodes: []korch.NodeReady{}}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if _, mirror := pod.Annotations[corev1.MirrorPodAnnotationKey]; !mirror {
			continue
		}
		a := korch.APIServer{Node: pod.Spec.NodeName, Ready: podReady(pod)}
		if len(pod.Spec.Containers) > 0 {
			a.Version = korch.Release(pod.Spec.Containers[0].Image)
		}
		f.APIServers = append(f.APIServers, a)
	}
	slices.SortFunc(f.APIServers, func(a, b korch.APIServer) int { return strings.Compare(a.Node, b.Node) })
	ready := 0
	for _, n := range nodes.Items {
		r := korch.NodeReady{Name: n.Name}
		for _, c := range n.Status.Conditions {
			r.Ready = r.Ready || c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue
		}
		if r.Ready {
			ready++
		}
		f.Nodes = append(f.Nodes, r)
	}
	slices.SortFunc(f.Nodes, func(a, b korch.NodeReady) int { return strings.Compare(a.Name, b.Name) })
	servers := 0
	for _, a := range f.APIServers {
		if a.Ready {
			servers++
		}
	}
	return hook.OK(f, "API servers %d/%d; Nodes %d/%d", servers, len(f.APIServers), ready, len(f.Nodes))
}

// drainHook cordons a Node and evicts its pods, as an upgrade's drain.
func (p *Plugin) drainHook(ctx context.Context, c hook.Call, a korch.DrainArgs) hook.Result[korch.Drained] {
	var timeout time.Duration
	if a.Timeout != "" {
		var err error
		if timeout, err = time.ParseDuration(a.Timeout); err != nil || timeout <= 0 || timeout >= drainHookTimeout {
			return hook.Denied[korch.Drained](korch.Refused, "timeout %q is no positive duration shorter than %s", a.Timeout, drainHookTimeout)
		}
	}
	d, err := p.drain(ctx, drainArgs{Node: a.Node, Timeout: timeout, DeleteEmptyDir: a.DeleteEmptyDir})
	if pods, ok := errors.AsType[emptyDirError](err); ok {
		return hook.Denied[korch.Drained](korch.EmptyDirVolumes, "drain %s: pods %s have emptyDir volumes, whose data an eviction deletes; pass --set kubernetes.deleteEmptyDir=true to evict them; it stays cordoned", a.Node, strings.Join(pods, ", "))
	}
	if errors.Is(err, context.DeadlineExceeded) || rpc.CodeOf(err) == connect.CodeDeadlineExceeded || rpc.CodeOf(err) == connect.CodeFailedPrecondition {
		return refusal[korch.Drained](err, korch.DrainFailed)
	}
	if err != nil {
		return refusal[korch.Drained](err, korch.Refused)
	}
	cordon := "cordoned"
	if !d.marked {
		cordon = "was cordoned before and stays so"
	}
	if len(d.unmanaged) > 0 {
		c.Log.Warn(fmt.Sprintf("%s keeps pods without a controller: %s; nothing starts them elsewhere, and they are deleted for good if the node stays down longer than their tolerations allow", a.Node, strings.Join(d.unmanaged, ", ")))
	}
	return hook.OK(korch.Drained{Marked: d.marked, Evicted: orEmpty(d.evicted), Kept: orEmpty(d.kept), Unmanaged: orEmpty(d.unmanaged)},
		"%s, evicted %s, kept %d", cordon, strs.Count(len(d.evicted), "pod"), len(d.kept)+len(d.unmanaged))
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// uncordonHook makes a Node an upgrade cordoned schedulable again.
func (p *Plugin) uncordonHook(ctx context.Context, _ hook.Call, a korch.NodeArgs) hook.Result[korch.Uncordoned] {
	uncordoned, err := p.uncordon(ctx, a.Node)
	if err != nil {
		return refusal[korch.Uncordoned](err, korch.Refused)
	}
	if !uncordoned {
		return hook.OK(korch.Uncordoned{}, "%s was not cordoned by an upgrade", a.Node)
	}
	return hook.OK(korch.Uncordoned{Uncordoned: true}, "uncordoned")
}

// nodeReadyHook checks that the node's Node is Ready.
func (p *Plugin) nodeReadyHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[hook.None] {
	st, err := p.k.status(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "the node's Kubernetes status: %v", err)
	}
	if st.GetNodeReady() != "True" {
		return hook.Retry[hook.None](retryAfter, "its Node is not Ready: %s", st.GetNodeReady())
	}
	return hook.OK(hook.None{}, "its Node is Ready")
}

// componentsCurrentHook checks that the node's Node is Ready and its control plane runs what its
// config names.
func (p *Plugin) componentsCurrentHook(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[hook.None] {
	st, err := p.k.status(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "the node's Kubernetes status: %v", err)
	}
	if err := korch.ComponentsCurrent(st); err != nil {
		return hook.Retry[hook.None](retryAfter, "%v", err)
	}
	return hook.OK(hook.None{}, "its components are current")
}
