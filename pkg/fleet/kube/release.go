package kube

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/poll"
)

// ErrNotReleased is Release's error when the controller did not say Released in time, as one
// that does not know release.
var ErrNotReleased = errors.New("the controller did not release the cluster")

// Release asks the controller to let go of the paused Cluster key, with the annotation
// fleet.chalkos.dev/release, and waits up to timeout, looking every interval, until its Released
// condition is True: then deleting its objects removes no node. A release does not stop a run
// that is in progress, so it first waits for the controller to say, at the Cluster's generation,
// that it runs nothing: Progressing False.
func Release(ctx context.Context, c client.Client, key client.ObjectKey, interval, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var cl v1.Cluster
	get := func(ctx context.Context) error {
		if err := c.Get(ctx, key, &cl); err != nil {
			return err
		}
		if !cl.Spec.Paused {
			return poll.Permanent{Err: fmt.Errorf("Cluster %s is not paused; the controller releases a paused Cluster alone", key.Name)}
		}
		return nil
	}
	if err := poll.Until(ctx, "", timeout, interval, func(ctx context.Context) error {
		if err := get(ctx); err != nil {
			return err
		}
		if p := apimeta.FindStatusCondition(cl.Status.Conditions, v1.ConditionProgressing); p == nil || p.Status != metav1.ConditionFalse || p.ObservedGeneration != cl.Generation {
			return fmt.Errorf("%w within %s: a run of the cluster has not ended: %s", ErrNotReleased, timeout, message(cl.Status.Conditions, v1.ConditionProgressing))
		}
		return nil
	}); err != nil {
		return err
	}
	patch := client.MergeFrom(cl.DeepCopy())
	metav1.SetMetaDataAnnotation(&cl.ObjectMeta, v1.AnnotationRelease, "true")
	if err := c.Patch(ctx, &cl, patch); err != nil {
		return err
	}
	return poll.Until(ctx, "", time.Until(deadline), interval, func(ctx context.Context) error {
		if err := get(ctx); err != nil {
			return err
		}
		if apimeta.IsStatusConditionTrue(cl.Status.Conditions, v1.ConditionReleased) {
			return nil
		}
		return fmt.Errorf("%w within %s: %s", ErrNotReleased, timeout, message(cl.Status.Conditions, v1.ConditionReleased))
	})
}

// DeleteImported deletes the objects of im that exist, with the secrets store's Secret
// StoreSecretName(cluster) and the remove Operations of the cluster: first the MachinePools and
// the standalone Machines, then, once no Machine of the cluster is left, the rest. The Cluster
// must be released, else deleting a Machine runs its remove phase.
func DeleteImported(ctx context.Context, c client.Client, im Import, interval, timeout time.Duration) error {
	ns, cluster := im.Cluster.Namespace, im.Cluster.Name
	del := func(objs ...client.Object) error {
		for _, o := range objs {
			if err := client.IgnoreNotFound(c.Delete(ctx, o)); err != nil {
				return fmt.Errorf("delete %s %s: %w", KindOf(o), o.GetName(), err)
			}
		}
		return nil
	}
	var first []client.Object
	for i := range im.MachinePools {
		first = append(first, &im.MachinePools[i])
	}
	for i := range im.Machines {
		first = append(first, &im.Machines[i])
	}
	if err := del(first...); err != nil {
		return err
	}
	if err := poll.Until(ctx, "", timeout, interval, func(ctx context.Context) error {
		var ms v1.MachineList
		if err := c.List(ctx, &ms, client.InNamespace(ns)); err != nil {
			return err
		}
		for _, m := range ms.Items {
			if m.Spec.ClusterRef.Name != cluster {
				continue
			}
			// A pool's inline machines go with their pool, through their owner reference; one left
			// over goes now.
			if m.DeletionTimestamp == nil {
				if err := del(&m); err != nil {
					return err
				}
			}
			return fmt.Errorf("Machine %s of cluster %s is still there", m.Name, cluster)
		}
		return nil
	}); err != nil {
		return err
	}
	rest := []client.Object{&im.Cluster}
	for i := range im.MachineConfigs {
		rest = append(rest, &im.MachineConfigs[i])
	}
	for i := range im.Secrets {
		rest = append(rest, &im.Secrets[i])
	}
	rest = append(rest, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: StoreSecretName(cluster)}})
	// A Machine deleted before the release left a remove Operation that waits for the paused
	// cluster.
	var ops v1.OperationList
	if err := c.List(ctx, &ops, client.InNamespace(ns)); err != nil {
		return err
	}
	for i, op := range ops.Items {
		if op.Spec.ClusterRef.Name == cluster && op.Spec.Remove != nil {
			rest = append(rest, &ops.Items[i])
		}
	}
	return del(rest...)
}

// KindOf names the kind of an object chalkctl cluster import creates, for messages.
func KindOf(o client.Object) string {
	switch o.(type) {
	case *corev1.Secret:
		return "Secret"
	case *v1.MachineConfig:
		return "MachineConfig"
	case *v1.Cluster:
		return "Cluster"
	case *v1.MachinePool:
		return "MachinePool"
	case *v1.Machine:
		return "Machine"
	case *v1.Operation:
		return "Operation"
	}
	return fmt.Sprintf("%T", o)
}
