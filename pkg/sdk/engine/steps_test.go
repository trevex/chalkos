package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/sdk"
	"github.com/trevex/chalkos/pkg/sdk/engine/enginetest"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/testwait"
)

// quorumGate is spec's beforeReboot gate: quorum on another voter, excluding the target.
const quorumGate = `{"hook": "quorum", "on": {"anyOf": "role.voter && node.name != target.name"}, "args": {"excluding": "target.name"}}`

// leaderTransfer is spec's beforeReboot action: leader-transfer on a leader target.
const leaderTransfer = `{"hook": "leader-transfer", "on": "target", "when": "role.leader", "args": {"away": "target.name"}}`

// A gate that denies is asked again until it passes; then the node reboots.
func TestGateDeniedRetriesUntilTimeout(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`]}}`)
		nodes := acmeNodes(3, "")
		nodes[1].Script = map[string][]string{"quorum": {"DENIED LAGGING behind", "DENIED LAGGING behind", "OK"}}
		c, e, out := acmeLab(t, d, nodes...)
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		want := []string{
			`quorum on db-2 for db-1 with {"excluding":"db-1"} (attempt 1): DENIED LAGGING behind`,
			`quorum on db-2 for db-1 with {"excluding":"db-1"} (attempt 2): DENIED LAGGING behind`,
			`quorum on db-2 for db-1 with {"excluding":"db-1"} (attempt 3): OK`,
		}
		if got := callsOf(c, "quorum"); !slices.Equal(got, want) {
			t.Errorf("calls %q, want %q", got, want)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) {
			t.Errorf("reboots %q", got)
		}
		// Each answer is said once while the gate is retried.
		if !out.has(`db-1: beforeReboot gate quorum on db-2: DENIED acmedb/LAGGING "behind"`) || strings.Count(out.String(), "DENIED acmedb/LAGGING") != 1 {
			t.Errorf("lines:\n%s", out)
		}
	})
}

// A gate denied until the phase's timeout fails the node, which is not rebooted.
func TestGateTimeoutFails(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`], "timeout": "1m"}}`)
		nodes := acmeNodes(3, "")
		nodes[1].Script = map[string][]string{"quorum": {"DENIED LAGGING behind"}}
		c, e, out := acmeLab(t, d, nodes...)
		start := time.Now()
		rec, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err == nil || !strings.Contains(err.Error(), "quorum on db-2 denied it: acmedb/LAGGING: behind") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if waited := time.Since(start); waited < time.Minute || waited > 2*time.Minute {
			t.Errorf("the gate was asked for %v, want its timeout of 1m", waited)
		}
		if nr := rec.Plan[0].Nodes["db-1"]; rec.State != Failed || nr.State != NodeFailed || !strings.Contains(nr.Error, "quorum") {
			t.Errorf("record %s, db-1 %+v", rec.State, nr)
		}
		if got := reboots(c); len(got) != 0 {
			t.Errorf("reboots %q", got)
		}
	})
}

// A gate's timeout in a phase that pauses on one fails the node until pauses come with cluster
// health, and says so.
func TestGateTimeoutPauseFailsForNow(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`], "timeout": "1m", "onTimeout": "pause"}}`)
		nodes := acmeNodes(3, "")
		nodes[1].Script = map[string][]string{"quorum": {"DENIED LAGGING behind"}}
		c, e, _ := acmeLab(t, d, nodes...)
		_, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err == nil || !strings.Contains(err.Error(), "the phase pauses the run on a timeout, which comes with cluster health") {
			t.Errorf("err = %v", err)
		}
	})
}

// An action that denies ends the run with its reason.
func TestActionDeniedFails(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [`+leaderTransfer+`]}}`)
		nodes := acmeNodes(3, "")
		nodes[1].Script = map[string][]string{"leader-transfer": {"DENIED NOT_NOW busy"}}
		c, e, out := acmeLab(t, d, nodes...)
		_, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-2"))
		if err == nil || !strings.Contains(err.Error(), "leader-transfer on db-2 denied it: acmedb/NOT_NOW: busy") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if got := callsOf(c, "leader-transfer"); len(got) != 1 {
			t.Errorf("calls %q, want one", got)
		}
	})
}

// An action that answers RETRY is asked again after its delay.
func TestActionRetries(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [`+leaderTransfer+`]}}`)
		nodes := acmeNodes(3, "")
		nodes[1].Script = map[string][]string{"leader-transfer": {"RETRY 2s moving", "RETRY 2s moving", "OK moved"}}
		c, e, out := acmeLab(t, d, nodes...)
		start := time.Now()
		var at []time.Duration
		e.Say = func(format string, args ...any) {
			out.say(format, args...)
			if line, ok := args[0].(string); ok && len(args) == 1 && strings.Contains(line, "action leader-transfer") {
				at = append(at, time.Since(start))
			}
		}
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-2")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "leader-transfer"); len(got) != 3 {
			t.Errorf("calls %q, want three", got)
		}
		// Two answers differ, RETRY and OK: the second line comes 4s after the first.
		if len(at) != 2 || at[1]-at[0] != 4*time.Second {
			t.Errorf("answers said at %v, want 4s apart", at)
		}
	})
}

// A denial whose reason the step's done lists counts as OK.
func TestDoneReasonCountsAsOK(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "leader-transfer", "on": "target", "args": {"away": "target.name"}, "done": ["NOT_NOW"]}]}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"leader-transfer": {"DENIED NOT_NOW not the leader"}}
		c, e, out := acmeLab(t, d, nodes...)
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) {
			t.Errorf("reboots %q", got)
		}
	})
}

// The gates run again after an action ran, not when every action was skipped by its when.
func TestGatesRerunAfterAnAction(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "gate", "on": "target"}], "actions": [`+leaderTransfer+`]}}`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1", "db-2")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		gates := map[string]int{}
		for _, call := range callsOf(c, "gate") {
			gates[strings.Fields(call)[2]]++
		}
		if gates["db-1"] != 1 || gates["db-2"] != 2 {
			t.Errorf("gate calls by node %v, want db-1 once and the leader db-2 twice", gates)
		}
	})
}

// A step on anyOf pins the node it asked in the record, which a resumed run asks again first. A
// run that ended without releasing the node, as one that crashed, holds it again under the same
// steps, so the drain it ran is replayed rather than run again.
func TestAnyOfPinsAcrossResume(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`], "actions": [{"hook": "drain", "on": "target"}]},
			"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true}]}}`)
		nodes := acmeNodes(3, "")
		nodes[1].Down = true
		c, e, _ := acmeLab(t, d, nodes...)
		store := &MemoryStore{}
		e.Store = store
		// The run ends after the drain as a crash would: nothing more is sent, not even the release.
		ctx, crash := context.WithCancelCause(t.Context())
		c.OnCall = func(hook, _ string) {
			if hook == "drain" {
				crash(ErrFenced)
			}
		}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		if _, err := runIn(ctx, e, req); err == nil {
			t.Fatal("the crashed run passed")
		}
		rec := e.Record()
		const step = "upgrade/db-1/beforeReboot/gates[0]/quorum"
		if i := slices.IndexFunc(rec.Choices, func(c Choice) bool { return c.Step == step }); i < 0 || rec.Choices[i].Node != "db-3" {
			t.Fatalf("choices %+v, want the quorum pinned to db-3", rec.Choices)
		}
		if got := callsOf(c, "uncordon"); len(got) != 0 {
			t.Fatalf("the crashed run released db-1: %q", got)
		}
		unlock := c.Lock()
		c.OnCall = nil
		nodes[1].Down = false
		unlock()
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		req.Resume = rec
		if _, err := resumeIn(t.Context(), e2, req); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		// The resumed run asks db-3 again, before and after the drain, although db-2 answers now.
		quorum := callsOf(c, "quorum")
		if len(quorum) != 3 || slices.ContainsFunc(quorum, func(call string) bool { return !strings.HasPrefix(call, "quorum on db-3 ") }) {
			t.Errorf("quorum calls %q, want each on db-3", quorum)
		}
		if got := callsOf(c, "drain"); len(got) != 2 || !strings.Contains(got[1], "(replayed)") {
			t.Errorf("drain calls %q, want the resume's replayed", got)
		}
	})
}

// A node held again in the same run, after a stop released it and a resume continued, runs its
// hold's and its release's write hooks anew rather than getting the results of the hold before.
func TestHeldAgainRunsItsHooksAgain(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}]},
			"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true}]}}`)
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		store := &MemoryStore{}
		e.Store = store
		ctx, stop := context.WithCancel(t.Context())
		c.OnCall = func(hook, _ string) {
			if hook == "drain" {
				stop()
			}
		}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		if _, err := runIn(ctx, e, req); err == nil {
			t.Fatal("the stopped run passed")
		}
		rec := e.Record()
		if got := rec.Plan[0].Nodes["db-1"]; got.Holds != 1 || len(callsOf(c, "uncordon")) != 1 {
			t.Fatalf("after the stop db-1 %+v, uncordon calls %q", got, callsOf(c, "uncordon"))
		}
		unlock := c.Lock()
		c.OnCall = nil
		unlock()
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		req.Resume = rec
		if _, err := resumeIn(t.Context(), e2, req); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, hook := range []string{"drain", "uncordon"} {
			got := callsOf(c, hook)
			if len(got) != 2 || slices.ContainsFunc(got, func(call string) bool { return strings.Contains(call, "(replayed)") }) {
				t.Errorf("%s calls %q, want two that ran", hook, got)
			}
		}
	})
}

// Two steps of one hook in a phase are two steps: each its own result and its own pin.
func TestStepsOfOneHook(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {
			"gates": [{"hook": "quorum", "on": {"anyOf": "node.name == 'db-2'"}, "args": {"excluding": "target.name"}},
			          {"hook": "quorum", "on": {"anyOf": "node.name == 'db-3'"}, "args": {"excluding": "target.name"}}],
			"actions": [{"hook": "leader-transfer", "on": "target", "args": {"away": "target.name"}},
			            {"hook": "leader-transfer", "on": "target", "args": {"away": "'nobody'"}}]}}`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		rec, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "leader-transfer"); len(got) != 2 || slices.ContainsFunc(got, func(call string) bool { return strings.Contains(call, "(replayed)") }) {
			t.Errorf("leader-transfer calls %q, want two that ran", got)
		}
		want := []Choice{{Step: "upgrade/db-1/beforeReboot/gates[0]/quorum", Node: "db-2"}, {Step: "upgrade/db-1/beforeReboot/gates[1]/quorum", Node: "db-3"}}
		if !slices.Equal(rec.Choices, want) {
			t.Errorf("choices %+v, want %+v", rec.Choices, want)
		}
	})
}

// An action on each stops at the first node that denies it: no later batch starts.
func TestEachActionStopsAtADenial(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": {"each": "role.voter"}, "maxParallel": 1}]}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"drain": {"DENIED NOT_NOW pods stay"}}
		c, e, _ := acmeLab(t, d, nodes...)
		_, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-2"))
		if err == nil || !strings.Contains(err.Error(), "drain on db-1 denied it") {
			t.Errorf("err = %v", err)
		}
		if got := callsOf(c, "drain"); len(got) != 1 {
			t.Errorf("drain calls %q, want db-1's alone", got)
		}
	})
}

// A step on each runs on every node it selects, one after the other.
func TestEachRunsOnEveryMatch(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "caught-up", "on": {"each": "role.voter"}, "maxParallel": 1}]}}`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		want := []string{"caught-up on db-1 for db-1 (attempt 1): OK", "caught-up on db-2 for db-1 (attempt 2): OK", "caught-up on db-3 for db-1 (attempt 3): OK"}
		if got := callsOf(c, "caught-up"); !slices.Equal(got, want) {
			t.Errorf("calls %q, want %q", got, want)
		}
	})
}

// A hook that fails rather than answers stops the run at its step at once; a resume calls it
// again.
func TestHookFailedStopsTheRun(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "gate", "on": "target"}]}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"gate": {"FAILED it crashed", "OK"}}
		c, e, out := acmeLab(t, d, nodes...)
		store := &MemoryStore{}
		e.Store = store
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		rec, err := runAll(t, e, req)
		if err == nil || !strings.Contains(err.Error(), "gate on db-1") || !strings.Contains(err.Error(), "it crashed") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if rec.State != Failed || len(callsOf(c, "gate")) != 1 {
			t.Fatalf("record %s, calls %q", rec.State, callsOf(c, "gate"))
		}
		_, e2, out2 := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		req.Resume = rec
		planned, err := e2.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		ctx, _, err := e2.Resume(t.Context(), planned)
		if err == nil {
			err = e2.Run(ctx)
		}
		if err != nil || len(callsOf(c, "gate")) != 2 {
			t.Errorf("resume: %v, calls %q\n%s", err, callsOf(c, "gate"), out2)
		}
	})
}

// The descriptor's order makes the waves: the voters that lead not, one at a time, then the
// leader.
func TestWavesFromOrder(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"order": [{"select": "role.voter && !role.leader", "maxParallel": 1}, {"select": "role.leader", "maxParallel": 1}]`)
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		rec, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d)))
		if err != nil {
			t.Fatal(err)
		}
		if got := rec.Plan[0].Waves; !equalWaves(got, [][]string{{"db-1"}, {"db-3"}, {"db-2"}}) {
			t.Errorf("waves %q", got)
		}
	})
}

// An order entry whose when holds for none of its nodes is skipped: they fall into the batched
// wave, as a run that changes no image puts the coordinators with the others.
func TestWaveWhenSkipped(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"order": [{"select": "role.leader", "maxParallel": 1, "when": "change.image"}]`)
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		names := c.Cluster().NodeNames()
		rec, err := e.Plan(t.Context(), Request{Kind: KindDeliver, Nodes: names, All: names, MaxUnavailable: 3})
		if err != nil {
			t.Fatal(err)
		}
		if got := rec.Plan[0].Waves; !equalWaves(got, [][]string{{"db-1", "db-2", "db-3"}}) {
			t.Errorf("delivery waves %q", got)
		}
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial = c, c.Dial
		req := acmeUpgrade(c, acmeImage(t, d))
		req.MaxUnavailable = 3
		rec, err = e2.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := rec.Plan[0].Waves; !equalWaves(got, [][]string{{"db-2"}, {"db-1", "db-3"}}) {
			t.Errorf("upgrade waves %q", got)
		}
	})
}

// Roles come from the facts hook's answer: a step whose when reads role.leader runs for the
// leader alone, and the record names each node's role.
func TestRolesFromFacts(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"coordinator": "leader", "phases": {"beforeReboot": {"actions": [`+leaderTransfer+`]}}`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "db-3")...)
		rec, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d)))
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "leader-transfer"); len(got) != 1 || !strings.HasPrefix(got[0], `leader-transfer on db-3 for db-3 with {"away":"db-3"}`) {
			t.Errorf("calls %q", got)
		}
		for name, want := range map[string]string{"db-1": "member", "db-2": "member", "db-3": "coordinator"} {
			if got := rec.Plan[0].Nodes[name].Role; got != want {
				t.Errorf("%s's role %q, want %q", name, got, want)
			}
		}
	})
}

// A hold whose action failed part way gets its phase's completion actions; the error stays the
// action's and the record says the node failed at its hold.
func TestFailedHoldCompletes(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}]},
			"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true}, {"hook": "leader-transfer", "on": "target", "args": {"away": "target.name"}}]}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"drain": {"DENIED NOT_NOW pods stay"}}
		c, e, out := acmeLab(t, d, nodes...)
		rec, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err == nil || !strings.Contains(err.Error(), "drain on db-1 denied it") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if got := callsOf(c, "uncordon"); len(got) != 1 {
			t.Errorf("uncordon calls %q, want one", got)
		}
		if got := callsOf(c, "leader-transfer"); len(got) != 0 {
			t.Errorf("an ordinary afterReboot action ran: %q", got)
		}
		if nr := rec.Plan[0].Nodes["db-1"]; nr.State != NodeFailed || nr.Step != "hold" || nr.Held {
			t.Errorf("db-1 %+v", nr)
		}
	})
}

// A flavor with a descriptor and one with a Go policy run side by side, each node held by its
// own flavor's rules.
func TestDescriptorAndGoPolicySideBySide(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "gate", "on": "target"}]}}`)
		nodes := append(acmeNodes(1, "db-1"), &enginetest.Node{Name: "cp1", Flavor: "test", Running: root(1), Version: "v1"})
		c, e, out := acmeLab(t, d, nodes...)
		l := &lab{t: t}
		l.gate = func(_ context.Context, _ Exec, node string) error {
			l.record("gate %s", node)
			return nil
		}
		e.Flavors = flavor.Set{testFlavor{l}}
		req := acmeUpgrade(c, acmeImage(t, d))
		req.Images["cp1"] = testImage{name: "next", root: root(2)}
		if _, err := runAll(t, e, req); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := l.taken(); !slices.Equal(got, []string{"gate cp1"}) {
			t.Errorf("the Go policy's hooks %q", got)
		}
		if got := callsOf(c, "gate"); len(got) != 1 || !strings.HasPrefix(got[0], "gate on db-1 ") {
			t.Errorf("the descriptor's hooks %q", got)
		}
		if got := reboots(c); len(got) != 2 {
			t.Errorf("reboots %q", got)
		}
	})
}

// Every node a delivery gives its config passes its beforeDelivery gates first and its delivered
// gates after: on trial until the trial's deadline, then confirmed; for good, until the phase's
// timeout, whose failure stops the run before the next node.
func TestDeliveredGatesOfEveryNode(t *testing.T) {
	phases := `"phases": {"beforeDelivery": {"gates": [{"hook": "gate", "on": "target"}]},
		"delivered": {"gates": [{"hook": "caught-up", "on": "target"}], "timeout": "1m"}}`
	t.Run("for good", func(t *testing.T) {
		testwait.Bubble(t, func(t *testing.T) {
			d := acmeDescriptor(t, phases)
			nodes := acmeNodes(3, "")
			nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
			c, e, out := acmeLab(t, d, nodes...)
			names := c.Cluster().NodeNames()
			_, err := runAll(t, e, Request{Kind: KindDeliver, Nodes: names, Named: names, All: names})
			if err == nil || !strings.Contains(err.Error(), "caught-up on db-1 denied it") {
				t.Fatalf("err = %v\n%s", err, out)
			}
			if got := c.Events(); !slices.Contains(got, "apply db-1") || slices.Contains(got, "apply db-2") {
				t.Errorf("events %q, want db-1's delivery alone", got)
			}
			if got := callsOf(c, "gate"); len(got) != 1 {
				t.Errorf("beforeDelivery gate calls %q", got)
			}
		})
	})
	t.Run("on trial", func(t *testing.T) {
		testwait.Bubble(t, func(t *testing.T) {
			d := acmeDescriptor(t, phases)
			nodes := acmeNodes(3, "")
			nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind", "OK"}}
			c, e, out := acmeLab(t, d, nodes...)
			names := c.Cluster().NodeNames()
			if _, err := runAll(t, e, Request{Kind: KindDeliver, Nodes: names, Named: names, All: names, Try: time.Minute}); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			for _, name := range names {
				if !slices.Contains(c.Events(), "confirm "+name) {
					t.Errorf("%s not confirmed: %q", name, c.Events())
				}
			}
			if got := callsOf(c, "caught-up"); len(got) != 4 || len(callsOf(c, "gate")) != 3 {
				t.Errorf("delivered gate calls %q, beforeDelivery %q", got, callsOf(c, "gate"))
			}
		})
	})
}

// An action on anyOf asks the node it pinned again on a resume, although the selector no longer
// matches it: that node ran it, so it is replayed there rather than run on another.
func TestAnyOfActionKeepsItsNode(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "leader-transfer", "on": {"anyOf": "role.leader"}, "args": {"away": "target.name"}}]}}`)
		nodes := acmeNodes(3, "")
		c, e, _ := acmeLab(t, d, nodes...)
		store := &MemoryStore{}
		e.Store = store
		ctx, crash := context.WithCancelCause(t.Context())
		c.OnCall = func(hook, _ string) {
			if hook == "leader-transfer" {
				crash(ErrFenced)
			}
		}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		if _, err := runIn(ctx, e, req); err == nil {
			t.Fatal("the crashed run passed")
		}
		rec := e.Record()
		// db-3 leads now.
		unlock := c.Lock()
		c.OnCall = nil
		nodes[1].Facts["leader"], nodes[2].Facts["leader"] = false, true
		unlock()
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		req.Resume = rec
		if _, err := resumeIn(t.Context(), e2, req); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "leader-transfer"); len(got) != 2 || !strings.HasPrefix(got[1], "leader-transfer on db-2 (replayed)") {
			t.Errorf("leader-transfer calls %q, want db-2's replayed", got)
		}
	})
}

// A step on anyOf whose arguments do not evaluate for a node fails there, rather than going on to
// the next node.
func TestAnyOfStopsAtArgumentsThatFail(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "leader-transfer", "on": {"anyOf": "role.voter && node.name != target.name"}, "args": {"away": "node.name == 'db-2' ? string(1 / (size(node.name) - 4)) : 'x'"}}]}}`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		_, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err == nil || !strings.Contains(err.Error(), "leader-transfer's argument away") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if got := callsOf(c, "leader-transfer"); len(got) != 0 {
			t.Errorf("leader-transfer calls %q", got)
		}
	})
}

// A gate on each that one node denies while another asks for a later look is asked again no
// sooner than that.
func TestEachGateWaitsTheDelayAskedFor(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "quorum", "on": {"each": "node.name != target.name"}, "args": {"excluding": "target.name"}}]}}`)
		nodes := acmeNodes(3, "")
		nodes[1].Script = map[string][]string{"quorum": {"RETRY 10s", "OK"}}
		nodes[2].Script = map[string][]string{"quorum": {"DENIED LAGGING behind", "OK"}}
		c, e, out := acmeLab(t, d, nodes...)
		var at []time.Time
		c.OnCall = func(hook, node string) {
			if hook == "quorum" && node == "db-3" {
				at = append(at, time.Now())
			}
		}
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if len(at) != 2 || at[1].Sub(at[0]) < 10*time.Second {
			t.Errorf("db-3 was asked at %v, want a second time 10s after the first", at)
		}
	})
}

// A hold that failed part way gets its completion actions also when an ordinary afterReboot
// action's when does not evaluate: the completion leaves the ordinary actions out unasked.
func TestFailedHoldCompletesPastOrdinaryActions(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}]},
			"afterReboot": {"actions": [{"hook": "leader-transfer", "on": "target", "when": "1 / (size(target.name) - 4) == 1", "args": {"away": "target.name"}},
				{"hook": "uncordon", "on": "target", "completion": true}]}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"drain": {"DENIED NOT_NOW pods stay"}}
		c, e, out := acmeLab(t, d, nodes...)
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err == nil || !strings.Contains(err.Error(), "drain on db-1 denied it") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if got := callsOf(c, "uncordon"); len(got) != 1 {
			t.Errorf("uncordon calls %q, want one", got)
		}
	})
}

// A release that failed part way is resumed under its hold's steps: the completion action that
// ran is replayed, and the hold is counted once.
func TestResumedReleaseReplaysItsSteps(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}]},
			"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true},
				{"hook": "leader-transfer", "on": "target", "completion": true, "args": {"away": "target.name"}}]}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"leader-transfer": {"FAILED broken", "OK"}}
		c, e, out := acmeLab(t, d, nodes...)
		store := &MemoryStore{}
		e.Store = store
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		rec, err := runAll(t, e, req)
		if err == nil || !strings.Contains(err.Error(), "leader-transfer on db-1") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		req.Resume = rec
		rec, err = resumeIn(t.Context(), e2, req)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "uncordon"); len(got) != 2 || !strings.Contains(got[1], "(replayed)") {
			t.Errorf("uncordon calls %q, want the resume's replayed", got)
		}
		if got := callsOf(c, "drain"); len(got) != 1 {
			t.Errorf("drain calls %q, want one", got)
		}
		if got := rec.Plan[0].Nodes["db-1"].Holds; got != 1 {
			t.Errorf("db-1's holds %d, want 1", got)
		}
	})
}

// A descriptor's ready gates are asked until the phase's timeout, not the run's.
func TestReadyGatesEndAtTheirTimeout(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"ready": {"gates": [{"hook": "caught-up", "on": "target"}], "timeout": "1m"}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
		c, e, out := acmeLab(t, d, nodes...)
		start := time.Now()
		_, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err == nil || !strings.Contains(err.Error(), "its ready gates did not pass within 1m0s") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if waited := time.Since(start); waited > 3*time.Minute {
			t.Errorf("the ready gates were asked for %v", waited)
		}
	})
}

// Changes read each other in the order they depend on, has() included, and a node the run leaves
// alone has them too, over its running state.
func TestChangesOfEveryNode(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"changes": {"aReady": "has(change.acmedb.zReady) && change.acmedb.zReady == 'yes'", "zReady": "'yes'"},
			"constraints": [{"name": "ready", "rule": "cluster.nodes.all(n, n.after.change.acmedb.aReady)", "message": "'a node is not ready'"}]`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		if _, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Errorf("%v\n%s", err, out)
		}
	})
}

// The delivered gates read the node as it runs the config it was delivered.
func TestDeliveredGatesReadTheNodeAgain(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"delivered": {"gates": [{"hook": "caught-up", "on": "target", "when": "node.config.version == 'v2'"}], "timeout": "1m"}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
		c, e, out := acmeLab(t, d, nodes...)
		_, err := runAll(t, e, Request{Kind: KindDeliver, Nodes: []string{"db-1"}, Named: []string{"db-1"}, All: c.Cluster().NodeNames()})
		if err == nil || !strings.Contains(err.Error(), "caught-up on db-1 denied it") {
			t.Fatalf("err = %v\n%s", err, out)
		}
	})
}

// A node that runs the config already, as after a run its delivered gates stopped, passes them
// before the delivery goes on to the next node.
func TestDeliveryRunsTheGatesOfANodeThatRunsTheConfig(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"delivered": {"gates": [{"hook": "caught-up", "on": "target"}], "timeout": "1m"}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Version = "v2"
		nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
		c, e, out := acmeLab(t, d, nodes...)
		names := []string{"db-1", "db-2"}
		_, err := runAll(t, e, Request{Kind: KindDeliver, Nodes: names, Named: names, All: c.Cluster().NodeNames()})
		if err == nil || !strings.Contains(err.Error(), "caught-up on db-1 denied it") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if slices.Contains(c.Events(), "apply db-2") {
			t.Errorf("db-2 got the config: %q", c.Events())
		}
	})
}

// A confirmation without a plan, as config confirm's, runs the delivered gates of the descriptor
// the node runs, and rolls the config back when they fail.
func TestConfirmWithoutAPlanRunsTheDeliveredGates(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"delivered": {"gates": [{"hook": "caught-up", "on": "target"}]}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
		c, e, out := acmeLab(t, d, nodes...)
		if _, err := runAll(t, e, Request{Kind: KindDeliver, Nodes: []string{"db-1"}, Named: []string{"db-1"}, All: c.Cluster().NodeNames(), Try: 5 * time.Minute, NoConfirm: true}); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial = c, c.Dial
		// config confirm raises the fence above the delivery's.
		ctx := client.WithFence(t.Context(), client.Fence{Cluster: "lab", Generation: 100})
		err := e2.ConfirmTrial(ctx, "db-1", "v2", "v1", time.Now().Add(4*time.Minute), false)
		if err == nil || !strings.Contains(err.Error(), "caught-up on db-1 denied it") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if got := c.Events(); slices.Contains(got, "confirm db-1") || !slices.Contains(got, "rollback-config db-1") {
			t.Errorf("events %q", got)
		}
	})
}

// A run of a descriptor that reads no node's config documents reads none, so a client of the
// operator role, which may not read them, reboots a node: a config's version comes from the
// node's status. One that reads the documents is refused.
func TestOperatorRebootsWithoutConfig(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`, {"hook": "gate", "on": "target", "when": "node.config.version == 'v1'"}]}}`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		c.Operator = true
		req := Request{Kind: KindReboot, Nodes: []string{"db-1"}, All: c.Cluster().NodeNames()}
		if _, err := runAll(t, e, req); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) || len(callsOf(c, "gate")) != 1 {
			t.Errorf("reboots %q, gate calls %q", got, callsOf(c, "gate"))
		}
		reads := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "gate", "on": "target", "when": "node.config.documents.size() == 0"}]}}`)
		c2, e2, _ := acmeLab(t, reads, acmeNodes(3, "")...)
		c2.Operator = true
		if _, err := e2.Plan(t.Context(), Request{Kind: KindReboot, Nodes: []string{"db-1"}, All: c2.Cluster().NodeNames()}); err == nil || !strings.Contains(err.Error(), "GetConfig needs the admin role") {
			t.Errorf("err = %v", err)
		}
	})
}

// A node that runs the upgrade's image already, with other config, gets the run's config through
// its beforeDelivery and delivered gates, without a reboot; a resume after its delivered gate
// failed checks the gate again.
func TestAlreadyRunningGetsItsConfigThroughItsGates(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeDelivery": {"gates": [{"hook": "gate", "on": "target"}]},
			"delivered": {"gates": [{"hook": "caught-up", "on": "target"}], "timeout": "1m"}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Running = root(2)
		nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
		c, e, out := acmeLab(t, d, nodes...)
		store := &MemoryStore{}
		e.Store = store
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		v2 := &sdk.Delivery{Encoded: config.Encoded{Text: "v2", Version: "v2"}}
		rec, err := e.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.SetDelivery("db-1", v2, ""); err != nil {
			t.Fatal(err)
		}
		ctx, _, err := e.Start(t.Context(), rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Run(ctx); err == nil || !strings.Contains(err.Error(), "caught-up on db-1 denied it") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if got := c.Events(); !slices.Contains(got, "apply db-1") || len(reboots(c)) != 0 || len(callsOf(c, "gate")) != 1 {
			t.Errorf("events %q", got)
		}
		unlock := c.Lock()
		nodes[0].Script = nil
		unlock()
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		req.Resume = e.Record()
		planned, err := e2.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if err := e2.SetDelivery("db-1", v2, ""); err != nil {
			t.Fatal(err)
		}
		ctx, _, err = e2.Resume(t.Context(), planned)
		if err == nil {
			err = e2.Run(ctx)
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "caught-up"); !strings.HasSuffix(got[len(got)-1], ": OK") {
			t.Errorf("caught-up calls %q, want the resume's OK", got)
		}
		if n := strings.Count(strings.Join(c.Events(), "\n"), "apply db-1"); n != 1 {
			t.Errorf("db-1 got its config %d times", n)
		}
	})
}

// A write on anyOf whose answer was lost after the node took it is asked of that node again,
// which replays it, never of another node: also while the node is not reached for a while after,
// and on a resume, as its record says the call may have reached it.
func TestAnyOfWriteStaysOnItsNode(t *testing.T) {
	for _, unreached := range []int{0, 2} {
		t.Run(fmt.Sprintf("unreached %d", unreached), func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "leader-transfer", "on": {"anyOf": "role.voter && node.name != target.name"}, "args": {"away": "target.name"}}]}}`)
				nodes := acmeNodes(3, "")
				c, e, out := acmeLab(t, d, nodes...)
				lost := false
				c.OnCall = func(hook, node string) {
					if hook == "leader-transfer" && !lost {
						lost = true
						c.Nodes[node].LoseAnswers, c.Nodes[node].Unreached = 1, unreached
					}
				}
				rec, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				got := callsOf(c, "leader-transfer")
				if len(got) != 2 || !strings.HasPrefix(got[0], "leader-transfer on db-2 ") || !strings.HasPrefix(got[1], "leader-transfer on db-2 (replayed)") {
					t.Errorf("leader-transfer calls %q, want db-2's and its replay", got)
				}
				if i := slices.IndexFunc(rec.Choices, func(c Choice) bool { return strings.HasSuffix(c.Step, "/leader-transfer") }); i < 0 || !rec.Choices[i].Sent {
					t.Errorf("choices %+v, want leader-transfer's sent", rec.Choices)
				}
			})
		})
	}
}

// A resumed write whose record says its call may have reached its pinned node is asked of that
// node alone, although another node now matches.
func TestAnyOfSentWriteStaysAcrossResume(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "leader-transfer", "on": {"anyOf": "role.leader"}, "args": {"away": "target.name"}}]}}`)
		nodes := acmeNodes(3, "")
		c, e, _ := acmeLab(t, d, nodes...)
		store := &MemoryStore{}
		e.Store = store
		ctx, crash := context.WithCancelCause(t.Context())
		c.OnCall = func(hook, _ string) {
			if hook == "leader-transfer" {
				crash(ErrFenced)
			}
		}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		if _, err := runIn(ctx, e, req); err == nil {
			t.Fatal("the crashed run passed")
		}
		rec := e.Record()
		// The record said the write sent before its call, which the crash cut short.
		if i := slices.IndexFunc(rec.Choices, func(c Choice) bool { return strings.HasSuffix(c.Step, "/leader-transfer") }); i < 0 || !rec.Choices[i].Sent {
			t.Fatalf("choices %+v, want leader-transfer's sent", rec.Choices)
		}
		unlock := c.Lock()
		c.OnCall = nil
		nodes[1].Facts["leader"], nodes[2].Facts["leader"] = false, true
		unlock()
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		req.Resume = rec
		if _, err := resumeIn(t.Context(), e2, req); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "leader-transfer"); len(got) != 2 || !strings.HasPrefix(got[1], "leader-transfer on db-2 (replayed)") {
			t.Errorf("leader-transfer calls %q, want db-2's replayed", got)
		}
	})
}

// On a cluster known without its documents, a descriptor that reads the desired config reads the
// running one, which the node's config is read for.
func TestPartialClusterReadsDesiredConfig(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "caught-up", "on": "target", "when": "node.desired.config.documents.size() > 0"}]}}`)
		nodes := acmeNodes(3, "")
		for _, n := range nodes {
			n.Config = databaseDoc(3)
		}
		c, e, out := acmeLab(t, d, nodes...)
		c.Partial = true
		if _, err := runAll(t, e, Request{Kind: KindReboot, Nodes: []string{"db-1"}, All: c.Cluster().NodeNames()}); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "caught-up"); len(got) != 1 {
			t.Errorf("caught-up calls %q, want the gate asked", got)
		}
	})
}

// A delivery until deliver gives its nodes the config one at a time, also those its order takes
// together, so it leaves one trial open.
func TestUntilDeliverLeavesOneTrial(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"order": [{"select": "true", "maxParallel": 2}]`)
		c, e, out := acmeLab(t, d, acmeNodes(2, "")...)
		names := c.Cluster().NodeNames()
		rec, err := runAll(t, e, Request{Kind: KindDeliver, Nodes: names, Named: names, All: names, Until: UntilDeliver})
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := c.Events(); slices.Contains(got, "apply db-2 on trial") || !slices.Contains(got, "apply db-1 on trial") {
			t.Errorf("events %q, want db-1's trial alone", got)
		}
		if got := rec.Plan[0].Waves; len(got) != 2 {
			t.Errorf("waves %q, want one node each", got)
		}
	})
}

// An upgrade to an image a node runs already gives it the run's config, through its gates, unless
// it stops at staging, which changes no running node; and again when the activation of that
// config did not finish.
func TestAlreadyRunningConfigByUntil(t *testing.T) {
	for _, tc := range []struct {
		name       string
		until      Until
		version    string
		activation *nodev1.ConfigActivation
		applies    bool
	}{
		{"stage", UntilStage, "v1", nil, false},
		{"activate", UntilActivate, "v1", nil, true},
		{"unfinished activation", UntilReboot, "v2", &nodev1.ConfigActivation{State: nodev1.ActivationState_ACTIVATION_STATE_FAILED, TargetVersion: "v2"}, true},
		{"finished", UntilReboot, "v2", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				d := acmeDescriptor(t, "")
				nodes := acmeNodes(3, "")
				nodes[0].Running, nodes[0].Version, nodes[0].Activation = root(2), tc.version, tc.activation
				c, e, out := acmeLab(t, d, nodes...)
				req := acmeUpgrade(c, acmeImage(t, d), "db-1")
				req.Until = tc.until
				rec, err := e.Plan(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				if err := e.SetDelivery("db-1", &sdk.Delivery{Encoded: config.Encoded{Text: "v2", Version: "v2"}}, ""); err != nil {
					t.Fatal(err)
				}
				var st *nodev1.StatusResponse
				if err := c.Call(t.Context(), "db-1", func(conn *client.Conn) (err error) {
					st, err = conn.Status(t.Context(), &nodev1.StatusRequest{})
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if live := e.DeliversLive("db-1", st); live != (tc.applies && tc.version != "v2") {
					t.Errorf("DeliversLive = %v", live)
				}
				ctx, _, err := e.Start(t.Context(), rec)
				if err != nil {
					t.Fatal(err)
				}
				if err := e.Run(ctx); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				if got := slices.Contains(c.Events(), "apply db-1"); got != tc.applies {
					t.Errorf("db-1 got its config: %v, want %v; events %q", got, tc.applies, c.Events())
				}
			})
		})
	}
}

// A hold whose release failed part way is over: a resume holds the node anew, under new steps,
// rather than replaying the hold that the release already undid.
func TestHoldAfterAFailedReleaseIsNew(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}, {"hook": "member-remove", "on": "target", "args": {"node": "target.name"}}]},
			"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true},
				{"hook": "leader-transfer", "on": "target", "completion": true, "args": {"away": "target.name"}}]}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"member-remove": {"FAILED broken", "OK"}, "leader-transfer": {"FAILED broken", "OK"}}
		c, e, out := acmeLab(t, d, nodes...)
		store := &MemoryStore{}
		e.Store = store
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		rec, err := runAll(t, e, req)
		if err == nil || !strings.Contains(err.Error(), "member-remove on db-1") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		req.Resume = rec
		if rec, err = resumeIn(t.Context(), e2, req); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "drain"); len(got) != 2 || strings.Contains(got[1], "(replayed)") {
			t.Errorf("drain calls %q, want the resume's run anew", got)
		}
		if got := rec.Plan[0].Nodes["db-1"].Holds; got != 2 {
			t.Errorf("db-1's holds %d, want 2", got)
		}
	})
}

// Ready gates that ask for a later look than the phase's timeout fail at the timeout.
func TestReadyRetryEndsAtTheTimeout(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"ready": {"gates": [{"hook": "caught-up", "on": "target"}], "timeout": "1m"}}`)
		nodes := acmeNodes(3, "")
		nodes[0].Script = map[string][]string{"caught-up": {"RETRY 70s", "OK"}}
		c, e, out := acmeLab(t, d, nodes...)
		_, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err == nil || !strings.Contains(err.Error(), "its ready gates did not pass within 1m0s") {
			t.Fatalf("err = %v\n%s", err, out)
		}
	})
}

// What the front end read of a node for another descriptor is read again for the one the run
// follows; a node that cannot be read again is left out.
func TestSuppliedObservationsAreReadAgain(t *testing.T) {
	for _, unreached := range []int{0, 1} {
		t.Run(fmt.Sprintf("unreached %d", unreached), func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				d := acmeDescriptor(t, `"consistency": [{"name": "voters", "rule": "cluster.nodes.all(n, n.role.voter)", "message": "'a node is no voter'"}]`)
				nodes := acmeNodes(3, "")
				c := enginetest.New("lab", nil, acmeHooks(t), nodes...)
				_, e, out := acmeLab(t, d)
				e.Nodes, e.Dial = c, c.Dial
				// The front end reads db-3 before the plan, while its image carries no descriptor.
				o, err := e.Observe(t.Context(), "db-3", true)
				if err != nil {
					t.Fatal(err)
				}
				nodes[2].Unreached = unreached
				req := acmeUpgrade(c, acmeImage(t, d), "db-1")
				req.Observed = map[string]Observation{"db-3": o}
				if _, err := e.Plan(t.Context(), req); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				if _, seen := e.seenAs("db-3"); seen != (unreached == 0) {
					t.Errorf("db-3 seen %v", seen)
				}
			})
		})
	}
}

// flakyStore fails the first save after fail is set.
type flakyStore struct {
	MemoryStore
	fail bool
}

func (s *flakyStore) Save(ctx context.Context, rec *Record, version string) (string, error) {
	if s.fail {
		s.fail = false
		return "", errors.New("disk full")
	}
	return s.MemoryStore.Save(ctx, rec, version)
}

// A pin the record could not save is not taken, so the next try saves it.
func TestPinNotSavedIsNotTaken(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		store := &flakyStore{}
		e.Store = store
		rec, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err != nil {
			t.Fatal(err)
		}
		ctx, _, err := e.Start(t.Context(), rec)
		if err != nil {
			t.Fatal(err)
		}
		store.fail = true
		if err := e.pin(ctx, "step", "db-2", true); err == nil {
			t.Fatal("the failed save passed")
		}
		if c := e.choice("step"); c.Node != "" {
			t.Fatalf("the unsaved pin %+v was taken", c)
		}
		if err := e.pin(ctx, "step", "db-2", true); err != nil {
			t.Fatal(err)
		}
		saved, _, err := store.Load(ctx)
		if err != nil || len(saved.Choices) != 1 || !saved.Choices[0].Sent {
			t.Errorf("saved choices %+v, %v", saved.Choices, err)
		}
	})
}

// A confirmation without a plan evaluates the delivered gates with the flags the run that
// delivered the trial set, as its record keeps them; without that record, with their defaults,
// which it says.
func TestConfirmTakesTheDeliveringRunsFlags(t *testing.T) {
	for _, recorded := range []bool{true, false} {
		t.Run(fmt.Sprintf("recorded %v", recorded), func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				d := acmeDescriptor(t, `"flags": {"checkLag": {"type": "bool", "default": false, "help": "lag"}},
					"phases": {"delivered": {"gates": [{"hook": "caught-up", "on": "target", "when": "flags.checkLag"}]}}`)
				nodes := acmeNodes(3, "")
				nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
				c, e, out := acmeLab(t, d, nodes...)
				rec, err := runAll(t, e, Request{Kind: KindDeliver, Nodes: []string{"db-1"}, Named: []string{"db-1"}, All: c.Cluster().NodeNames(),
					Try: 5 * time.Minute, NoConfirm: true, Set: Options{"acmedb": {"checkLag": "true"}}})
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				var st *nodev1.StatusResponse
				if err := c.Call(t.Context(), "db-1", func(conn *client.Conn) (err error) {
					st, err = conn.Status(t.Context(), &nodev1.StatusRequest{})
					return err
				}); err != nil {
					t.Fatal(err)
				}
				_, e2, out := acmeLab(t, d)
				e2.Nodes, e2.Dial = c, c.Dial
				if recorded {
					set, ok := TrialFlags(rec, "db-1", st.Trial)
					if !ok {
						t.Fatalf("the record %+v names no trial of db-1", rec.Plan[0].Nodes["db-1"])
					}
					e2.ConfirmFlags(rec.ID, set)
				}
				ctx := client.WithFence(t.Context(), client.Fence{Cluster: "lab", Generation: 100})
				err = e2.ConfirmTrial(ctx, "db-1", "v2", "v1", time.Now().Add(4*time.Minute), false)
				if recorded {
					if err == nil || !strings.Contains(err.Error(), "caught-up on db-1 denied it") {
						t.Errorf("err = %v\n%s", err, out)
					}
					return
				}
				if err != nil || !out.has("db-1: no run record names its trial; the acmedb descriptor's flags take their defaults") {
					t.Errorf("err = %v\n%s", err, out)
				}
			})
		})
	}
}
