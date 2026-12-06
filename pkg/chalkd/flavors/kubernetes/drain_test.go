package kubernetes

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/client"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/testwait"
)

func pod(namespace, name, node string, owner string, mutate ...func(*corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(namespace + "-" + name)},
		Spec:       corev1.PodSpec{NodeName: node},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	if owner != "" {
		controller := true
		p.OwnerReferences = []metav1.OwnerReference{{Kind: owner, Name: "owner", Controller: &controller}}
	}
	for _, m := range mutate {
		m(p)
	}
	return p
}

// drainLab is a bootstrapped control plane whose API server is a fake holding w1's pods. An
// eviction of a pod named guarded breaks its PodDisruptionBudget the first refusals times.
type drainLab struct {
	s        *Plugin
	cs       *fake.Clientset
	mu       sync.Mutex
	refusals int
	evicted  []string
}

func newDrainLab(t *testing.T, refusals int, nodes ...*corev1.Node) *drainLab {
	t.Helper()
	s, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	write(t, s.k.state.BootstrappedMarker(), "")
	objects := []runtime.Object{
		pod("default", "web-1", "w1", "ReplicaSet"),
		pod("default", "guarded", "w1", "StatefulSet"),
		pod("default", "bare", "w1", ""),
		pod("default", "done", "w1", "Job", func(p *corev1.Pod) { p.Status.Phase = corev1.PodSucceeded }),
		pod("kube-flannel", "flannel", "w1", "DaemonSet"),
		pod("kube-system", "static-w1", "w1", "Node", func(p *corev1.Pod) {
			p.Annotations = map[string]string{corev1.MirrorPodAnnotationKey: "x"}
		}),
		pod("default", "web-2", "w2", "ReplicaSet"),
	}
	for _, n := range nodes {
		objects = append(objects, n)
	}
	l := &drainLab{s: s, cs: fake.NewClientset(objects...), refusals: refusals}
	l.onEviction(func(ev *policyv1.Eviction) (bool, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if ev.Name == "guarded" && l.refusals > 0 {
			l.refusals--
			return true, apierrors.NewTooManyRequests("Cannot evict pod as it would violate the pod's disruption budget.", 0)
		}
		l.evicted = append(l.evicted, ev.Namespace+"/"+ev.Name)
		return true, l.cs.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("pods"), ev.Namespace, ev.Name)
	})
	s.k.hooks.APIClient = func(k8s.Cluster, kpki.Secrets) (kubernetes.Interface, error) { return l.cs, nil }
	s.k.timing.Poll = 10 * time.Millisecond
	return l
}

// onEviction answers the evictions asked of the API server with evict before the reactors added
// earlier; one evict does not handle passes on to them.
func (l *drainLab) onEviction(evict func(ev *policyv1.Eviction) (handled bool, err error)) {
	l.cs.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		handled, err := evict(action.(k8stesting.CreateAction).GetObject().(*policyv1.Eviction))
		return handled, nil, err
	})
}

// drain drains w1 as the drain hook does, through the plugin's Go, waiting timeout seconds for its
// pods, or the default for 0.
func (l *drainLab) drain(timeout uint32) (*korch.Drained, error) {
	return drainOf(context.Background(), l.s, drainArgs{Node: "w1", Timeout: time.Duration(timeout) * time.Second})
}

// drainOf drains as the drain hook does, and gives the hook's facts.
func drainOf(ctx context.Context, p *Plugin, a drainArgs) (*korch.Drained, error) {
	d, err := p.drain(ctx, a)
	if err != nil {
		return nil, err
	}
	return &korch.Drained{Marked: d.marked, Evicted: d.evicted, Kept: d.kept, Unmanaged: d.unmanaged}, nil
}

func (l *drainLab) uncordon() bool {
	uncordoned, err := l.s.uncordon(context.Background(), "w1")
	if err != nil {
		panic(err)
	}
	return uncordoned
}

func (l *drainLab) node(t *testing.T) *corev1.Node {
	t.Helper()
	n, err := l.cs.CoreV1().Nodes().Get(context.Background(), "w1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (l *drainLab) pods(t *testing.T) []string {
	t.Helper()
	list, err := l.cs.CoreV1().Pods("").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range list.Items {
		names = append(names, p.Namespace+"/"+p.Name)
	}
	slices.Sort(names)
	return names
}

func w1(unschedulable bool) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "w1"}, Spec: corev1.NodeSpec{Unschedulable: unschedulable}}
}

// TestDrain cordons and marks w1, evicts the pods of controllers but DaemonSets, retrying an
// eviction its PodDisruptionBudget refuses, and leaves the rest; draining again changes nothing.
// Uncordoning makes it schedulable again, once.
func TestDrain(t *testing.T) {
	l := newDrainLab(t, 2, w1(false))
	got, err := l.drain(0)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Marked || !slices.Equal(got.Evicted, []string{"default/guarded", "default/web-1"}) ||
		!slices.Equal(got.Kept, []string{"default/done", "kube-flannel/flannel", "kube-system/static-w1"}) || !slices.Equal(got.Unmanaged, []string{"default/bare"}) {
		t.Errorf("drain = %+v", got)
	}
	if n := l.node(t); !n.Spec.Unschedulable || n.Annotations[upgradeCordon] != "true" {
		t.Errorf("w1 is not cordoned and marked: %+v", n)
	}
	if want := []string{"default/bare", "default/done", "default/web-2", "kube-flannel/flannel", "kube-system/static-w1"}; !slices.Equal(l.pods(t), want) {
		t.Errorf("pods %v, want %v", l.pods(t), want)
	}
	if l.refusals != 0 {
		t.Errorf("the budget refused %d evictions less than it was asked", l.refusals)
	}
	if again, err := l.drain(0); err != nil || !again.Marked || len(again.Evicted) != 0 {
		t.Errorf("drain again = %+v, %v", again, err)
	}
	if !l.uncordon() {
		t.Error("w1 was not uncordoned")
	}
	if n := l.node(t); n.Spec.Unschedulable || n.Annotations[upgradeCordon] != "" {
		t.Errorf("w1 stays cordoned: %+v", n)
	}
	if l.uncordon() {
		t.Error("w1 was uncordoned twice")
	}
}

// TestDrainKeepsAnOperatorsCordon leaves a node cordoned before unmarked, and cordoned.
func TestDrainKeepsAnOperatorsCordon(t *testing.T) {
	l := newDrainLab(t, 0, w1(true))
	got, err := l.drain(0)
	if err != nil || got.Marked {
		t.Fatalf("drain = %+v, %v", got, err)
	}
	if l.uncordon() || !l.node(t).Spec.Unschedulable {
		t.Error("the upgrade uncordoned a node an operator cordoned")
	}
}

// TestDrainWaitsForTheBudget gives up when a PodDisruptionBudget never allows the eviction,
// naming the pod and why, and leaves the node cordoned. Another control plane would not do
// better, so this is no timeout.
func TestDrainWaitsForTheBudget(t *testing.T) {
	l := newDrainLab(t, 1000, w1(false))
	_, err := l.drain(1)
	if rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "pods default/guarded still run") || !strings.Contains(err.Error(), "disruption budget") {
		t.Errorf("drain = %v", err)
	}
	if !l.node(t).Spec.Unschedulable {
		t.Error("w1 is not cordoned")
	}
	for _, e := range l.evicted {
		if e == "default/guarded" {
			t.Error("the guarded pod was evicted")
		}
	}
}

func TestDrainRefusals(t *testing.T) {
	l := newDrainLab(t, 0)
	if _, err := l.drain(0); rpc.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("draining an unknown node: %v", err)
	}
	if _, err := drainOf(context.Background(), l.s, drainArgs{}); rpc.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("draining without a node name: %v", err)
	}
	if _, err := l.s.uncordon(context.Background(), ""); rpc.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("uncordoning without a node name: %v", err)
	}
	s, _ := kubernetesNode(t, k8s.KindWorker, true)
	if _, err := drainOf(context.Background(), s, drainArgs{Node: "w1"}); rpc.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("draining through a worker: %v", err)
	}
}

// TestDrainRefused stops at once at evictions the API server refuses for good, naming each pod
// and why, and leaves the node cordoned; another control plane would be refused the same.
func TestDrainRefused(t *testing.T) {
	l := newDrainLab(t, 0, w1(false))
	l.onEviction(func(ev *policyv1.Eviction) (bool, error) {
		switch ev.Name {
		case "web-1":
			return true, apierrors.NewForbidden(policyv1.Resource("evictions"), "web-1", errors.New("not allowed"))
		case "guarded":
			return true, apierrors.NewBadRequest("the eviction is malformed")
		}
		return false, nil
	})
	start := time.Now()
	_, err := l.drain(30)
	if rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "default/web-1: ") || !strings.Contains(err.Error(), "not allowed") ||
		!strings.Contains(err.Error(), "default/guarded: ") || !strings.Contains(err.Error(), "malformed") || !strings.Contains(err.Error(), "stays cordoned") {
		t.Errorf("drain = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the refusal took %v", d)
	}
	if !l.node(t).Spec.Unschedulable {
		t.Error("w1 is not cordoned")
	}
}

// TestDrainRetriesServerErrors asks again after an error of the API server, which may pass.
func TestDrainRetriesServerErrors(t *testing.T) {
	l := newDrainLab(t, 0, w1(false))
	failures := 1
	l.onEviction(func(ev *policyv1.Eviction) (bool, error) {
		if ev.Name != "web-1" || failures == 0 {
			return false, nil
		}
		failures--
		return true, apierrors.NewServiceUnavailable("the API server is busy")
	})
	got, err := l.drain(30)
	if err != nil || !slices.Equal(got.Evicted, []string{"default/guarded", "default/web-1"}) || !slices.Contains(l.evicted, "default/web-1") {
		t.Errorf("drain = %+v, %v; evicted %v", got, err, l.evicted)
	}
}

// TestDrainServerErrorsTimeOut gives up on an eviction the API server keeps failing, as for a pod
// of several PodDisruptionBudgets, once the drain's time is up, naming the pod and why.
func TestDrainServerErrorsTimeOut(t *testing.T) {
	l := newDrainLab(t, 0, w1(false))
	l.onEviction(func(ev *policyv1.Eviction) (bool, error) {
		return ev.Name == "guarded", apierrors.NewInternalError(errors.New("This pod has more than one PodDisruptionBudget, which the eviction subresource does not support."))
	})
	_, err := l.drain(1)
	if rpc.CodeOf(err) != connect.CodeDeadlineExceeded || !strings.Contains(err.Error(), "pods default/guarded still run") || !strings.Contains(err.Error(), "more than one PodDisruptionBudget") {
		t.Errorf("drain = %v", err)
	}
}

// TestDrainTimesOut gives up on pods that were evicted but never stopped: the one case of a
// timeout.
func TestDrainTimesOut(t *testing.T) {
	l := newDrainLab(t, 0, w1(false))
	// Accepted, but the pod keeps running.
	l.onEviction(func(*policyv1.Eviction) (bool, error) { return true, nil })
	_, err := l.drain(1)
	if rpc.CodeOf(err) != connect.CodeDeadlineExceeded || !strings.Contains(err.Error(), "pods default/guarded, default/web-1 still run: they did not stop") {
		t.Errorf("drain = %v", err)
	}
}

// TestDrainCordonsAMarkedNode cordons a node that carries the upgrade's mark but was made
// schedulable by hand, before it evicts anything.
func TestDrainCordonsAMarkedNode(t *testing.T) {
	marked := w1(false)
	marked.Annotations = map[string]string{upgradeCordon: "true"}
	l := newDrainLab(t, 0, marked)
	l.onEviction(func(*policyv1.Eviction) (bool, error) {
		// The clientset is locked while its reactors run; its tracker is not.
		n, err := l.cs.Tracker().Get(corev1.SchemeGroupVersion.WithResource("nodes"), "", "w1")
		if err != nil || !n.(*corev1.Node).Spec.Unschedulable {
			t.Errorf("a pod was evicted from a schedulable node: %v", err)
		}
		return false, nil
	})
	got, err := l.drain(0)
	if err != nil || !got.Marked {
		t.Fatalf("drain = %+v, %v", got, err)
	}
	if n := l.node(t); !n.Spec.Unschedulable || n.Annotations[upgradeCordon] != "true" {
		t.Errorf("w1 is not cordoned and marked: %+v", n)
	}
}

// TestDrainEmptyDir evicts pods with emptyDir volumes only when their data may be lost, and
// names them otherwise before evicting anything.
func TestDrainEmptyDir(t *testing.T) {
	cache := pod("default", "cache", "w1", "ReplicaSet", func(p *corev1.Pod) {
		p.Spec.Volumes = []corev1.Volume{{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
	})
	l := newDrainLab(t, 0, w1(false))
	if err := l.cs.Tracker().Add(cache); err != nil {
		t.Fatal(err)
	}
	_, err := l.drain(0)
	if rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "default/cache") || !strings.Contains(err.Error(), "--set kubernetes.deleteEmptyDir=true") {
		t.Errorf("drain = %v", err)
	}
	if len(l.evicted) != 0 || !l.node(t).Spec.Unschedulable {
		t.Errorf("evicted %v, cordoned %v", l.evicted, l.node(t).Spec.Unschedulable)
	}
	resp, err := drainOf(context.Background(), l.s, drainArgs{Node: "w1", DeleteEmptyDir: true})
	if err != nil || !slices.Contains(resp.Evicted, "default/cache") {
		t.Errorf("drain deleting emptyDir data = %v, %v", resp, err)
	}
}

// TestDrainWaitsForStoppingPods finishes a drain only once the node's pods have stopped: run
// again after it timed out, it waits for the pods it evicted before, without evicting them again,
// as for any pod that terminates already.
func TestDrainWaitsForStoppingPods(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		podsResource := corev1.SchemeGroupVersion.WithResource("pods")
		l := newDrainLab(t, 0, w1(false))
		leaving := pod("kube-flannel", "leaving", "w1", "DaemonSet", func(p *corev1.Pod) {
			now := metav1.Now()
			p.DeletionTimestamp = &now
		})
		if err := l.cs.Tracker().Add(leaving); err != nil {
			t.Fatal(err)
		}
		// Accepted, and the pod starts to stop, slowly.
		l.onEviction(func(ev *policyv1.Eviction) (bool, error) {
			l.mu.Lock()
			l.evicted = append(l.evicted, ev.Namespace+"/"+ev.Name)
			l.mu.Unlock()
			obj, err := l.cs.Tracker().Get(podsResource, ev.Namespace, ev.Name)
			if err != nil {
				return true, err
			}
			p := obj.(*corev1.Pod).DeepCopy()
			now := metav1.Now()
			p.DeletionTimestamp = &now
			return true, l.cs.Tracker().Update(podsResource, p, ev.Namespace)
		})
		stopping := "pods default/guarded, default/web-1, kube-flannel/leaving still run"
		for i := range 2 {
			if _, err := l.drain(1); rpc.CodeOf(err) != connect.CodeDeadlineExceeded || !strings.Contains(err.Error(), stopping) {
				t.Fatalf("drain %d = %v", i, err)
			}
		}
		if want := []string{"default/guarded", "default/web-1"}; !slices.Equal(slices.Sorted(slices.Values(l.evicted)), want) {
			t.Errorf("evicted %v, want each of %v once", l.evicted, want)
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			for _, p := range []string{"default/guarded", "default/web-1", "kube-flannel/leaving"} {
				ns, name, _ := strings.Cut(p, "/")
				if err := l.cs.Tracker().Delete(podsResource, ns, name); err != nil {
					t.Error(err)
				}
			}
		}()
		start := time.Now()
		if _, err := l.drain(10); err != nil {
			t.Fatalf("drain once the pods stopped = %v", err)
		}
		if d := time.Since(start); d < 300*time.Millisecond {
			t.Errorf("the drain finished after %v, before the pods stopped", d)
		}
	})
}

// TestDrainStopsOnceTheFenceRises checks the call's token before each round of evictions: a drain
// whose executor was replaced while it waited for a PodDisruptionBudget stops with the newer
// executor's refusal and asks for no further eviction, and the node stays cordoned.
func TestDrainStopsOnceTheFenceRises(t *testing.T) {
	l := newDrainLab(t, 1000, w1(false))
	var raised atomic.Bool
	asked := 0
	l.onEviction(func(ev *policyv1.Eviction) (bool, error) {
		if ev.Name == "guarded" {
			asked++
			raised.Store(true)
		}
		return false, nil
	})
	ctx := rpc.WithFenceCheck(context.Background(), func() error {
		if raised.Load() {
			return rpc.Reasonf(connect.CodeFailedPrecondition, reason.StaleFence, "fence lab/5 is older than lab/6")
		}
		return nil
	})
	_, err := drainOf(ctx, l.s, drainArgs{Node: "w1", Timeout: 30 * time.Second})
	if rpc.CodeOf(err) != connect.CodeFailedPrecondition || !client.IsReason(err, reason.StaleFence) || !strings.Contains(err.Error(), "stays cordoned") {
		t.Errorf("drain = %v", err)
	}
	if asked != 1 {
		t.Errorf("the guarded pod's eviction was asked %d times, want once", asked)
	}
	if !l.node(t).Spec.Unschedulable {
		t.Error("w1 is not cordoned")
	}
}
