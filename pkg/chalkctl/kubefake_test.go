package chalkctl

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/fleet/kube"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// The runtime makes its signal channels at the first signal.Notify, which chalkctl's command tree
// calls; made inside a synctest bubble, they would belong to it, and the runtime's signal goroutine
// outside it could not use them. So the tests' process makes them first.
func init() {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	signal.Stop(sigs)
}

// nodeBehaviour is what the fake controller reads of a node.
type nodeBehaviour struct {
	// running and desired are the config versions it writes; root the root hash of both images.
	running, desired, root string
	// unreachable is the Ready message of a node the controller does not reach.
	unreachable string
	// drift is the reason of a False UpToDate condition.
	drift string
}

// fakeKube is a fake API server with the fleet kinds and a goroutine standing in for the chalkos
// controller: it pins every image, reads the store, makes the pools' inline Machines, which they
// own, writes what nodes says of each node, adds the remove finalizer to Machines it read, and
// releases a Cluster that asks for it. Start it inside testwait.Bubble.
type fakeKube struct {
	client.Client
	nodes map[string]nodeBehaviour
	// noRelease plays a controller that does not know release.
	noRelease bool
}

func newFakeKube(nodes map[string]nodeBehaviour) *fakeKube {
	return newFakeKubeOf(kube.Scheme(), nodes)
}

// newFakeKubeOf is newFakeKube of an API server that knows the kinds of scheme alone, whose
// REST mapper maps each of them as a namespaced kind, as discovery would.
func newFakeKubeOf(scheme *runtime.Scheme, nodes map[string]nodeBehaviour) *fakeKube {
	mapper := apimeta.NewDefaultRESTMapper(nil)
	for gvk := range scheme.AllKnownTypes() {
		mapper.Add(gvk, apimeta.RESTScopeNamespace)
	}
	b := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper)
	if scheme.Recognizes(v1.GroupVersion.WithKind(fleet.KindCluster)) {
		b = b.WithStatusSubresource(&v1.Cluster{}, &v1.Machine{})
	}
	return &fakeKube{Client: b.Build(), nodes: nodes}
}

// start plays the controller every second until the returned stop is called, which returns once
// it stopped, as a bubble needs of its goroutines.
func (f *fakeKube) start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			time.Sleep(time.Second)
			var clusters v1.ClusterList
			_ = f.List(ctx, &clusters)
			for i := range clusters.Items {
				f.cluster(ctx, &clusters.Items[i])
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (f *fakeKube) cluster(ctx context.Context, c *v1.Cluster) {
	ns := c.Namespace
	release := !f.noRelease && c.Spec.Paused && c.Annotations[v1.AnnotationRelease] == "true"
	if !release {
		var pools v1.MachinePoolList
		_ = f.List(ctx, &pools, client.InNamespace(ns))
		for _, p := range pools.Items {
			for name, s := range p.Spec.Machines {
				controller := true
				owner := metav1.OwnerReference{APIVersion: v1.GroupVersion.String(), Kind: fleet.KindMachinePool, Name: p.Name, UID: p.UID, Controller: &controller}
				_ = f.Create(ctx, &v1.Machine{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, OwnerReferences: []metav1.OwnerReference{owner}},
					Spec: v1.MachineSpec{ClusterRef: p.Spec.ClusterRef, PoolRef: v1.LocalRef{Name: p.Name}, MachineSettings: s}})
			}
		}
	}
	var ms v1.MachineList
	_ = f.List(ctx, &ms, client.InNamespace(ns))
	for i := range ms.Items {
		m := &ms.Items[i]
		if m.Spec.ClusterRef.Name != c.Name {
			continue
		}
		b := f.nodes[m.Name]
		if release {
			if len(m.Finalizers) > 0 {
				m.Finalizers = nil
				_ = f.Update(ctx, m)
			}
			continue
		}
		if b.unreachable == "" && len(m.Finalizers) == 0 && m.DeletionTimestamp == nil {
			m.Finalizers = []string{"fleet.chalkos.dev/remove"}
			_ = f.Update(ctx, m)
		}
		m.Status.ObservedGeneration = m.Generation
		m.Status.Phase = v1.MachineRunning
		ready := metav1.Condition{Type: v1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Reachable", Message: "the node answers"}
		up := metav1.Condition{Type: v1.ConditionUpToDate, Status: metav1.ConditionTrue, Reason: "UpToDate"}
		if b.unreachable != "" {
			m.Status.Phase = v1.MachineUnreachable
			ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, "Unreachable", b.unreachable
			up.Status, up.Reason = metav1.ConditionUnknown, "NotObserved"
		}
		if b.drift != "" {
			up.Status, up.Reason = metav1.ConditionFalse, b.drift
		}
		apimeta.SetStatusCondition(&m.Status.Conditions, ready)
		apimeta.SetStatusCondition(&m.Status.Conditions, up)
		if b.unreachable == "" {
			m.Status.OS = &v1.MachineOS{RootHash: b.root, DesiredRootHash: b.root, TrustGeneration: 1}
			m.Status.Config = &v1.MachineConfigVersions{Running: b.running, Desired: b.desired}
		}
		_ = f.Status().Update(ctx, m)
	}
	c.Status.ObservedGeneration = c.Generation
	c.Status.Images = map[string]v1.ResolvedImage{}
	for name, im := range c.Spec.Images {
		c.Status.Images[name] = v1.ResolvedImage{Reference: im.Source.OCI, Digest: "sha256:" + strings.Repeat("9c", 32)}
	}
	apimeta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: "SecretsReady", Status: metav1.ConditionTrue, Reason: "Paused"})
	apimeta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1.ConditionInitialized, Status: metav1.ConditionTrue, Reason: "Bootstrapped"})
	apimeta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1.ConditionProgressing, Status: metav1.ConditionFalse, Reason: "Paused", ObservedGeneration: c.Generation})
	if release {
		apimeta.SetStatusCondition(&c.Status.Conditions, metav1.Condition{Type: v1.ConditionReleased, Status: metav1.ConditionTrue, Reason: "Released"})
	}
	_ = f.Status().Update(ctx, c)
}
