package engine

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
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
