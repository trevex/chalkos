package engine

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
)

// A run's record comes back from its store as it was saved, with camelCase field names, and a
// record of a fence alone carries none of a run's fields.
func TestRecordRoundTrip(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 2, 10, 52, 2, 0, time.UTC)
	rec := &Record{
		APIVersion: APIVersion, ID: "lab-20261202-43", Cluster: "lab", Kind: KindUpgrade,
		Executor: "chalkctl/alice@x1#3f9a", State: Stopped, Started: at, Updated: at,
		Fence: RecordFence{Cluster: "lab", Generation: 43, Executor: "chalkctl/alice@x1#3f9a"},
		Inputs: Inputs{
			Command: "chalkctl upgrade", Until: UntilReboot, MaxUnavailable: 2, Timeout: "10m0s",
			Options:   Options{"test": {"allowDowntime": "true"}},
			Images:    map[string]ImageInput{"lab": {Nodes: []string{"w1"}, To: "ab", Source: "registry.lan/lab@sha256:ab"}},
			Documents: map[string]string{"w1": "v2"}, ConfigWithheld: true,
		},
		Plan: []Stage{{
			Stage: "upgrade", Delivery: DeliveryReboot, State: Stopped, Waves: [][]string{{"w1"}},
			Nodes: map[string]*NodeRecord{"w1": {
				Role: "member", State: Rebooting, Step: "ensure-booted", Held: true, Dispatched: at,
				Expect: &Expect{RootHash: "ab", NotBootID: "b1"},
				Trial:  &TrialRecord{Version: "v2", Previous: "v1", Deadline: at},
			}},
		}},
		Current: []string{"w1"},
		Choices: []Choice{{Step: "upgrade/w1/beforeReboot/drain", Node: "cp1"}},
		Trail:   TrailSummary{Last: "w1: rebooting into lab", Entries: 7},
		Resumes: []Resumed{{At: at, Fence: RecordFence{Cluster: "lab", Generation: 44}}},
		Reason:  "requested",
		Open:    []string{"w1: cordoned"},
	}
	s := &MemoryStore{}
	if _, err := s.Save(ctx, rec, ""); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, rec) {
		t.Errorf("loaded\n%+v\nsaved\n%+v", got, rec)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"maxUnavailable":2`, `"configWithheld":true`, `"notBootId":"b1"`, `"allowDowntime":"true"`, `"delivery":"reboot"`} {
		if !strings.Contains(string(data), field) {
			t.Errorf("the record's JSON lacks %s: %s", field, data)
		}
	}
	bare, err := json.Marshal(&Record{APIVersion: APIVersion, Cluster: "lab", Fence: RecordFence{Cluster: "lab", Generation: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"apiVersion":"engine.chalkos.dev/v1alpha1","cluster":"lab","fence":{"cluster":"lab","generation":1}}`; string(bare) != want {
		t.Errorf("a fence's record is %s, want %s", bare, want)
	}
}

// EndTrial records a trial the run left open as config confirm or config rollback ended it, and
// leaves a record of another trial alone, as of the same config from another one.
func TestEndTrial(t *testing.T) {
	open := func(state RunState) *Record {
		return &Record{ID: "lab-1", State: state, Plan: []Stage{{Stage: "default", State: state, Nodes: map[string]*NodeRecord{
			"n1": {State: Trial, Step: "delivered", Expect: &Expect{Version: "v2"}, Trial: &TrialRecord{Version: "v2", Previous: "v1"}},
		}}}}
	}
	tr := &nodev1.ConfigTrial{Version: "v2", PreviousVersion: "v1"}
	rec := open(Succeeded)
	if !EndTrial(rec, "n1", tr, true) {
		t.Fatal("the confirmation of the run's trial changed nothing")
	}
	if nr := rec.Plan[0].Nodes["n1"]; nr.State != Done || nr.Step != "" || nr.Trial == nil || rec.State != Succeeded {
		t.Errorf("confirmed: run %s, node %+v", rec.State, nr)
	}
	if EndTrial(rec, "n1", tr, true) {
		t.Error("a node Done changed again")
	}

	rec = open(Succeeded)
	if !EndTrial(rec, "n1", tr, false) {
		t.Fatal("the rollback of the run's trial changed nothing")
	}
	if nr := rec.Plan[0].Nodes["n1"]; nr.State != Pending || nr.Step != "" || nr.Trial != nil || nr.Expect != nil || rec.State != RolledBack {
		t.Errorf("rolled back: run %s, node %+v", rec.State, nr)
	}

	// A run stopped at its first delivery stays resumable: the node gets its delivery again.
	rec = open(Stopped)
	if !EndTrial(rec, "n1", tr, false) || rec.State != Stopped || rec.Plan[0].Nodes["n1"].State != Pending {
		t.Errorf("a stopped run's rollback: run %s, node %+v", rec.State, rec.Plan[0].Nodes["n1"])
	}

	for _, tc := range []struct {
		rec               *Record
		name, version, of string
	}{{nil, "n1", "v2", "v1"}, {open(Succeeded), "n2", "v2", "v1"}, {open(Succeeded), "n1", "v3", "v1"}, {open(Succeeded), "n1", "v2", "v3"}} {
		if EndTrial(tc.rec, tc.name, &nodev1.ConfigTrial{Version: tc.version, PreviousVersion: tc.of}, true) {
			t.Errorf("EndTrial(%s, %s from %s) changed a record of another trial", tc.name, tc.version, tc.of)
		}
	}
}
