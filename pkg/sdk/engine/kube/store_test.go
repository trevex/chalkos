package kube_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine/kube"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

var _ engine.Store = (*kube.RunStore)(nil)

var key = client.ObjectKey{Namespace: "fleet", Name: "lab"}

// clusterClient holds the Cluster lab with its status as a subresource, as the API server does.
func clusterClient(t *testing.T, funcs *interceptor.Funcs) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	if err := v1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	b := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&v1.Cluster{}).
		WithObjects(&v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}})
	if funcs != nil {
		b = b.WithInterceptorFuncs(*funcs)
	}
	return b.Build()
}

func cluster(t *testing.T, c client.Client) *v1.Cluster {
	t.Helper()
	var out v1.Cluster
	if err := c.Get(t.Context(), key, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

func record() *engine.Record {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	return &engine.Record{
		APIVersion: engine.APIVersion, ID: "lab-20261208-3", Cluster: "lab", Kind: engine.KindDeliver,
		Executor: "controller/c-0", Fence: engine.RecordFence{Cluster: "lab", Generation: 3, Executor: "controller/c-0"},
		State: engine.Running, Started: now, Updated: now, Current: []string{"n1"},
		Trail: engine.TrailSummary{Last: "n1: delivering", Entries: 4},
		Plan: []engine.Stage{{Stage: "deliver", Delivery: engine.DeliveryLive, Waves: [][]string{{"n1"}},
			Nodes: map[string]*engine.NodeRecord{"n1": {State: engine.Delivering, Step: "ensure-config-delivered"}}}},
	}
}

// The store loads nothing at first, saves a record with its summary in status.run and loads it
// back at the version it saved; a save over another version is a conflict.
func TestRunStoreSavesAndLoadsStatusRun(t *testing.T) {
	c := clusterClient(t, nil)
	s := &kube.RunStore{Client: c, Reader: c, Key: key, Target: "sha256:t"}
	rec, version, err := s.Load(t.Context())
	if err != nil || rec != nil || version != "" {
		t.Fatalf("Load = %v, %q, %v", rec, version, err)
	}
	if version, err = s.Save(t.Context(), record(), ""); err != nil || version != "1" {
		t.Fatalf("Save = %q, %v", version, err)
	}
	run := cluster(t, c).Status.Run
	if run.ID != "lab-20261208-3" || run.Kind != "deliver" || run.Fence != "lab/3" || run.State != "Running" ||
		run.Target != "sha256:t" || run.Last != "n1: delivering" || run.Version != 1 || run.Started == nil {
		t.Errorf("status.run = %+v", run)
	}
	got, version, err := s.Load(t.Context())
	if err != nil || version != "1" || got.ID != "lab-20261208-3" || got.Plan[0].Nodes["n1"].State != engine.Delivering {
		t.Fatalf("Load = %+v, %q, %v", got, version, err)
	}
	if _, err := s.Save(t.Context(), record(), ""); !errors.Is(err, engine.ErrConflict) {
		t.Errorf("Save over a stale version = %v, want ErrConflict", err)
	}
}

// A conflict of another writer of the Cluster's status, such as the reconciler's members, is
// retried: only a record that moved on is an engine conflict.
func TestRunStoreRetriesAnotherWritersConflict(t *testing.T) {
	conflicts := 1
	c := clusterClient(t, &interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if conflicts > 0 {
				conflicts--
				return apierrors.NewConflict(schema.GroupResource{Group: v1.GroupVersion.Group, Resource: "clusters"}, key.Name, errors.New("members changed"))
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})
	s := &kube.RunStore{Client: c, Reader: c, Key: key}
	if _, err := s.Save(t.Context(), record(), ""); err != nil {
		t.Fatal(err)
	}
	if conflicts != 0 || cluster(t, c).Status.Run == nil {
		t.Error("the save was not retried")
	}
}

// Redact rewrites every line a reader of the status sees, and the trail entries OnTrail hears;
// OnSave hears the record as saved. What names nodes, versions and images, and the inputs a
// resume replays, stay as they are.
func TestRunStoreRedacts(t *testing.T) {
	c := clusterClient(t, nil)
	var trail []string
	var saved *engine.Record
	s := &kube.RunStore{Client: c, Reader: c, Key: key,
		Redact:  func(line string) string { return strings.ReplaceAll(line, "s3cret", "<redacted>") },
		OnTrail: func(e engine.TrailEntry) { trail = append(trail, e.Line) },
		OnSave:  func(_ context.Context, rec *engine.Record) { saved = rec },
	}
	rec := record()
	rec.Trail.Last = `n1: field "password": "s3cret" is invalid`
	rec.Plan[0].Nodes["n1"].Error = "s3cret refused"
	rec.Open = []string{"n1: s3cret"}
	rec.Health = &engine.HealthObservation{Result: "Degraded", Reason: "s3cret", Message: "s3cret"}
	if _, err := s.Save(t.Context(), rec, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Trail(t.Context(), engine.TrailEntry{Line: "applied s3cret"}); err != nil {
		t.Fatal(err)
	}
	run := cluster(t, c).Status.Run
	if strings.Contains(string(run.Record.Raw), "s3cret") || strings.Contains(run.Last, "s3cret") {
		t.Errorf("status.run holds the value: %s", run.Record.Raw)
	}
	if trail[0] != "applied <redacted>" || saved.Plan[0].Nodes["n1"].Error != "<redacted> refused" {
		t.Errorf("trail %q, saved %+v", trail, saved.Plan[0].Nodes["n1"])
	}
	if rec.Trail.Last != `n1: field "password": "s3cret" is invalid` {
		t.Error("Save changed the caller's record")
	}

	ids := record()
	ids.Current, ids.Plan[0].Waves = []string{"s3cret"}, [][]string{{"s3cret"}}
	ids.Plan[0].Nodes = map[string]*engine.NodeRecord{"s3cret": {State: engine.Delivering}}
	ids.Plan[0].Versions = map[string]any{"s3cret": "s3cret"}
	ids.Inputs = engine.Inputs{Nodes: []string{"s3cret"}, Documents: map[string]string{"s3cret": "s3cret"},
		Images:  map[string]engine.ImageInput{"s3cret": {Nodes: []string{"s3cret"}, To: "s3cret", Source: "s3cret"}},
		Command: "chalkctl apply --set k8s.mode=s3cret", AllowDegraded: "s3cret",
		Options: engine.Options{"k8s": {"mode": "s3cret"}}, Set: engine.Options{"k8s": {"mode": "s3cret"}}}
	if _, err := s.Save(t.Context(), ids, "1"); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.Load(t.Context()); err != nil || !reflect.DeepEqual(got.Plan, ids.Plan) ||
		!reflect.DeepEqual(got.Inputs, ids.Inputs) || !reflect.DeepEqual(got.Current, ids.Current) {
		t.Errorf("Load = %+v, %v; the identities or inputs changed", got, err)
	}
}

// Another writer whose record moves on while a save retries a conflict wins: the save fails with
// ErrConflict and leaves its record.
func TestRunStoreConflictsWithARecordThatMovedOnInARetry(t *testing.T) {
	var armed bool
	c := clusterClient(t, &interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if !armed {
				return c.SubResource(sub).Update(ctx, obj, opts...)
			}
			armed = false
			var other v1.Cluster
			if err := c.Get(ctx, key, &other); err != nil {
				return err
			}
			other.Status.Run = &v1.ClusterRun{ID: "other", Version: other.Status.Run.Version + 1, Record: &apiextensionsv1.JSON{Raw: []byte(`{"id":"other"}`)}}
			if err := c.Status().Update(ctx, &other); err != nil {
				return err
			}
			return apierrors.NewConflict(schema.GroupResource{Group: v1.GroupVersion.Group, Resource: "clusters"}, key.Name, errors.New("the record moved on"))
		},
	})
	s := &kube.RunStore{Client: c, Reader: c, Key: key}
	version, err := s.Save(t.Context(), record(), "")
	if err != nil {
		t.Fatal(err)
	}
	armed = true
	if _, err := s.Save(t.Context(), record(), version); !errors.Is(err, engine.ErrConflict) {
		t.Errorf("Save = %v, want ErrConflict", err)
	}
	if run := cluster(t, c).Status.Run; run.ID != "other" || run.Version != 2 {
		t.Errorf("status.run = %+v, want the other writer's", run)
	}
}

// engine.Take takes its tokens through the store: each one above the last, saved in status.run.
func TestTakeOnTheRunStore(t *testing.T) {
	c := clusterClient(t, nil)
	s := &kube.RunStore{Client: c, Reader: c, Key: key}
	sim := simnode.New("lab", nil, nil, &simnode.Node{Name: "n1"}, &simnode.Node{Name: "n2"})
	for want := uint64(1); want <= 2; want++ {
		_, taken, err := engine.Take(t.Context(), s, sim, engine.TakeRequest{Cluster: "lab", Executor: "controller/c-0", Read: []string{"n1", "n2"}, Raise: []string{"n1", "n2"}})
		if err != nil {
			t.Fatal(err)
		}
		if taken.Fence.Generation != want || cluster(t, c).Status.Run.Fence != taken.Fence.String() {
			t.Errorf("token %s, status.run.fence %q", taken.Fence, cluster(t, c).Status.Run.Fence)
		}
	}
}
