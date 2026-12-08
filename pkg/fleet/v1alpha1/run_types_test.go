package v1alpha1_test

import (
	"encoding/json"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// roundTrip marshals in to JSON and back into out.
func roundTrip(t *testing.T, in, out any) {
	t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatal(err)
	}
}

// A Cluster's run and a Machine's update survive JSON, with the engine's record kept as it was
// written, and a deep copy shares none of them with the original.
func TestRunStatusRoundTripsAndCopies(t *testing.T) {
	now := metav1.Now().Rfc3339Copy()
	c := &v1alpha1.Cluster{Status: v1alpha1.ClusterStatus{Run: &v1alpha1.ClusterRun{
		ID: "prod-20261208-42", Kind: "deliver", Executor: "controller/c-0", Fence: "prod/42",
		State: "Running", Started: &now, Updated: &now, Target: "sha256:t", Current: []string{"n1"},
		Last: "n1: delivering", Version: 3,
		Record: &apiextensionsv1.JSON{Raw: []byte(`{"apiVersion":"engine.chalkos.dev/v1alpha1","id":"prod-20261208-42"}`)},
	}}}
	m := &v1alpha1.Machine{Status: v1alpha1.MachineStatus{
		OS:     &v1alpha1.MachineOS{RootHash: "ab", DesiredRootHash: "cd"},
		Update: &v1alpha1.MachineUpdate{Run: "prod-20261208-42", Delivery: "live", State: "Trial", Step: "ensure-confirmed", Dispatched: &now},
	}}

	var back v1alpha1.Cluster
	roundTrip(t, c, &back)
	if got := string(back.Status.Run.Record.Raw); got != string(c.Status.Run.Record.Raw) {
		t.Errorf("record = %s", got)
	}
	if back.Status.Run.Version != 3 || back.Status.Run.Current[0] != "n1" || !back.Status.Run.Started.Equal(&now) {
		t.Errorf("run = %+v", back.Status.Run)
	}
	var mback v1alpha1.Machine
	roundTrip(t, m, &mback)
	if *mback.Status.Update != (v1alpha1.MachineUpdate{Run: "prod-20261208-42", Delivery: "live", State: "Trial", Step: "ensure-confirmed", Dispatched: mback.Status.Update.Dispatched}) ||
		!mback.Status.Update.Dispatched.Equal(&now) || mback.Status.OS.DesiredRootHash != "cd" {
		t.Errorf("machine status = %+v, %+v", mback.Status.Update, mback.Status.OS)
	}

	cc := c.DeepCopy()
	cc.Status.Run.Record.Raw[2] = 'X'
	cc.Status.Run.Current[0] = "n2"
	if c.Status.Run.Record.Raw[2] == 'X' || c.Status.Run.Current[0] != "n1" {
		t.Error("the deep copy of a Cluster shares its run")
	}
	mc := m.DeepCopy()
	mc.Status.Update.State = "Done"
	mc.Status.OS.DesiredRootHash = "ef"
	if m.Status.Update.State != "Trial" || m.Status.OS.DesiredRootHash != "cd" {
		t.Error("the deep copy of a Machine shares its update or OS")
	}
}

// A Fleet's pinned images survive JSON, and a deep copy shares none of them with the original.
func TestFleetImagesRoundTripAndCopy(t *testing.T) {
	now := metav1.Now().Rfc3339Copy()
	f := &v1alpha1.Fleet{Status: v1alpha1.FleetStatus{Images: map[string]v1alpha1.ResolvedImage{
		"node-metal": {Reference: "ghcr.io/example/node-metal:v1", Digest: "sha256:aa", ResolvedAt: &now},
	}}}

	var back v1alpha1.Fleet
	roundTrip(t, f, &back)
	got := back.Status.Images["node-metal"]
	if got.Reference != "ghcr.io/example/node-metal:v1" || got.Digest != "sha256:aa" || !got.ResolvedAt.Equal(&now) {
		t.Errorf("images = %+v", back.Status.Images)
	}

	fc := f.DeepCopy()
	img := fc.Status.Images["node-metal"]
	img.Digest = "sha256:bb"
	fc.Status.Images["node-metal"] = img
	fc.Status.Images["other"] = v1alpha1.ResolvedImage{}
	if f.Status.Images["node-metal"].Digest != "sha256:aa" || len(f.Status.Images) != 1 {
		t.Error("the deep copy of a Fleet shares its images")
	}
}
