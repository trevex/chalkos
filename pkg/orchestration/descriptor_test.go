package orchestration

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDecode(t *testing.T) {
	d, err := Decode(descriptorJSON(t))
	if err != nil {
		t.Fatal(err)
	}
	if d.Flavor != "acmedb" || d.Facts.Hook != "facts" || d.Roles["voter"] != "node.status.acmedb.member" {
		t.Errorf("descriptor %+v", d)
	}
	if len(d.Order) != 2 || d.Order[1].Select != "role.leader" || d.Order[1].MaxParallel != 1 {
		t.Errorf("order %+v", d.Order)
	}
	if d.Health.Settle != Duration(2*time.Minute) || d.Health.Cluster[0].On.AnyOf != "role.leader" || d.Health.Node[0].On != (On{}) {
		t.Errorf("health %+v", d.Health)
	}
	br := d.Phases["beforeReboot"]
	if br.Timeout != Duration(10*time.Minute) || br.OnTimeout != "pause" || br.Gates[0].Args["excluding"] != "target.name" {
		t.Errorf("beforeReboot %+v", br)
	}
	if !br.Actions[0].On.Target || br.Actions[0].When != "role.leader" {
		t.Errorf("action %+v", br.Actions[0])
	}
}

func TestDecodeRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ json, want string }{
		"version": {`{"apiVersion": "orchestration.chalkos.dev/v1beta1", "flavor": "acmedb"}`,
			"orchestration.json is of orchestration.chalkos.dev/v1beta1; this chalkos reads orchestration.chalkos.dev/v1alpha1"},
		"unknown field": {`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "phases": {"beforeReboot": {"gate": []}}}`,
			`unknown field "gate"`},
		"both anyOf and each": {`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "phases": {"ready": {"gates": [{"hook": "x", "on": {"anyOf": "a", "each": "b"}}]}}}`,
			"on: give one of anyOf and each"},
		"duration": {`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "phases": {"ready": {"timeout": "2 minutes"}}}`,
			`time: unknown unit " minutes"`},
		"no flavor": {`{"apiVersion": "orchestration.chalkos.dev/v1alpha1"}`, "orchestration.json names no flavor"},
		// A rotation no longer pauses: a descriptor that still says so does not load.
		"pauseAfter": {`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "a", "rotations": {"k": {"pauseAfter": ["refresh"]}}}`,
			`unknown field "pauseAfter"`},
		"notes": {`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "a", "rotations": {"k": {"notes": {"hook": "h", "on": {"anyOf": "true"}}}}}`,
			`unknown field "notes"`},
		"finishGate": {`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "a", "rotations": {"k": {"finishGate": {"hook": "h", "on": {"anyOf": "true"}}}}}`,
			`unknown field "finishGate"`},
		"trailing": {`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "a"} {}`, "data after the JSON value"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Decode([]byte(tc.json))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestOnRoundTrip(t *testing.T) {
	for _, s := range []string{`"target"`, `{"anyOf":"role.voter"}`, `{"each":"true"}`} {
		var o On
		if err := json.Unmarshal([]byte(s), &o); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(o)
		if err != nil || string(out) != s {
			t.Errorf("%s: %s %v", s, out, err)
		}
	}
}

func TestDurations(t *testing.T) {
	for in, want := range map[string]time.Duration{`"2m"`: 2 * time.Minute, `"10s"`: 10 * time.Second} {
		var d Duration
		if err := json.Unmarshal([]byte(in), &d); err != nil || time.Duration(d) != want {
			t.Errorf("%s: %v %v", in, time.Duration(d), err)
		}
	}
	var d Duration
	if err := json.Unmarshal([]byte(`"2 minutes"`), &d); err == nil {
		t.Error("2 minutes was read")
	}
}

// A finish guard is a step with its own durations and switches; overridable is true unless set
// false.
func TestDecodeFinishGuards(t *testing.T) {
	d, err := Decode([]byte(`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "a", "rotations": {"k": {"finishGuards": {
		"drained": {"hook": "drained", "on": {"anyOf": "true"}, "expectWithin": "30m", "timeout": "5m", "refreshOnRetry": true, "overridable": false},
		"current": {"hook": "current", "on": {"each": "true"}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	g := d.Rotations["k"].FinishGuards
	drained, current := g["drained"], g["current"]
	if drained.Hook != "drained" || drained.On.AnyOf != "true" || drained.ExpectWithin != Duration(30*time.Minute) ||
		drained.Timeout != Duration(5*time.Minute) || !drained.RefreshOnRetry || drained.CanOverride() {
		t.Errorf("drained %+v", drained)
	}
	if current.Hook != "current" || current.On.Each != "true" || !current.CanOverride() {
		t.Errorf("current %+v", current)
	}
}
