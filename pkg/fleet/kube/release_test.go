package kube

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// importedLab is a fake API server holding the objects of the fixture cluster lab, its secrets
// store, the pool's inline machine n1 as the controller makes it, holding the remove finalizer,
// and a remove Operation that waits for the paused cluster.
func importedLab(t *testing.T) (client.Client, Import) {
	t.Helper()
	im, err := FromCluster(importFixture(t), "chalkos", fileValues{})
	if err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(Scheme()).WithStatusSubresource(&v1.Cluster{}, &v1.Machine{}).Build()
	objs := append(im.Create(),
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: StoreSecretName("lab"), Namespace: "chalkos"}},
		&v1.Machine{ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "chalkos", Finalizers: []string{"fleet.chalkos.dev/remove"}},
			Spec: v1.MachineSpec{ClusterRef: v1.LocalRef{Name: "lab"}, PoolRef: v1.LocalRef{Name: "lab"}}},
		&v1.Operation{ObjectMeta: metav1.ObjectMeta{Name: "n2-remove", Namespace: "chalkos"},
			Spec: v1.OperationSpec{ClusterRef: v1.LocalRef{Name: "lab"}, Remove: &v1.NameOperation{Name: "n2"}}},
	)
	for _, o := range objs {
		if err := c.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	return c, im
}

// Release waits for the cluster's run to end, annotates the paused Cluster and returns once the
// controller says Released; then
// DeleteImported deletes the pools and Machines, waits until the last Machine went, and deletes
// the rest.
func TestReleaseAndDelete(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, im := importedLab(t)
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); fakeRelease(ctx, t, c, "chalkos", "lab", 10*time.Second) }()
		// The bubble ends once its goroutines did.
		defer func() { stop(); <-done }()
		if err := Release(t.Context(), c, client.ObjectKey{Namespace: "chalkos", Name: "lab"}, time.Second, time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := DeleteImported(t.Context(), c, im, time.Second, time.Minute); err != nil {
			t.Fatal(err)
		}
		for _, l := range []client.ObjectList{&v1.ClusterList{}, &v1.MachineList{}, &v1.MachinePoolList{}, &v1.MachineConfigList{}, &v1.OperationList{}, &corev1.SecretList{}} {
			if err := c.List(t.Context(), l); err != nil || apimeta.LenList(l) != 0 {
				t.Errorf("%T left: %d, %v", l, apimeta.LenList(l), err)
			}
		}
	})
}

// A controller that does not know release runs nothing on the paused Cluster but never says
// Released: Release says so after its timeout.
func TestReleaseWithoutTheController(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, _ := importedLab(t)
		var cl v1.Cluster
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab"}, &cl); err != nil {
			t.Fatal(err)
		}
		apimeta.SetStatusCondition(&cl.Status.Conditions, metav1.Condition{Type: v1.ConditionProgressing, Status: metav1.ConditionFalse, Reason: "Paused", ObservedGeneration: cl.Generation})
		if err := c.Status().Update(t.Context(), &cl); err != nil {
			t.Fatal(err)
		}
		err := Release(t.Context(), c, client.ObjectKey{Namespace: "chalkos", Name: "lab"}, time.Second, time.Minute)
		if !errors.Is(err, ErrNotReleased) {
			t.Fatalf("err %v, want ErrNotReleased", err)
		}
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: "chalkos", Name: "lab"}, &cl); err != nil || cl.Annotations[v1.AnnotationRelease] != "true" {
			t.Fatalf("Cluster %v, %v: want it annotated", cl.Annotations, err)
		}
	})
}

// fakeRelease stands in for the controller: it ends the cluster's run after runFor, and once the
// Cluster asks for a release, it drops the Machines' finalizers and writes Released. A release
// asked for while the run goes on fails the test.
func fakeRelease(ctx context.Context, t *testing.T, c client.Client, ns, cluster string, runFor time.Duration) {
	end := time.Now().Add(runFor)
	for ctx.Err() == nil {
		time.Sleep(time.Second)
		var cl v1.Cluster
		if c.Get(ctx, client.ObjectKey{Namespace: ns, Name: cluster}, &cl) != nil {
			continue
		}
		running := time.Now().Before(end)
		if running && cl.Annotations[v1.AnnotationRelease] == "true" {
			t.Errorf("the release was asked for while a run went on")
		}
		p := metav1.Condition{Type: v1.ConditionProgressing, Status: metav1.ConditionFalse, Reason: "Paused", ObservedGeneration: cl.Generation}
		if running {
			p.Status, p.Reason = metav1.ConditionTrue, "Running"
		}
		apimeta.SetStatusCondition(&cl.Status.Conditions, p)
		if cl.Annotations[v1.AnnotationRelease] != "true" {
			_ = c.Status().Update(ctx, &cl)
			continue
		}
		var ms v1.MachineList
		_ = c.List(ctx, &ms, client.InNamespace(ns))
		for i := range ms.Items {
			if len(ms.Items[i].Finalizers) > 0 {
				ms.Items[i].Finalizers = nil
				_ = c.Update(ctx, &ms.Items[i])
			}
		}
		apimeta.SetStatusCondition(&cl.Status.Conditions, metav1.Condition{Type: v1.ConditionReleased, Status: metav1.ConditionTrue, Reason: "Released"})
		_ = c.Status().Update(ctx, &cl)
	}
}
