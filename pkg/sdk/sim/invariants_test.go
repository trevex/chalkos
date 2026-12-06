package sim

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// hasProblem reports whether a problem begins with prefix.
func hasProblem(problems []string, prefix string) bool {
	return slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, prefix) })
}

// A drain that retries without end changes nothing the progress watchdog counts: after Stall
// the invariant breaks and the run is stopped; disabled, it does not break.
func TestProgress(t *testing.T) {
	sc := lab(t)
	sc.Hooks = append(sc.Hooks, Answer{Hook: "drain", On: "db-1", Answers: []string{"RETRY 5s still draining"}})
	sc.Stall = 2 * time.Minute
	r, problems := simulate(t, sc)
	if !hasProblem(problems, `invariant progress: run upgrade changed nothing for 2m0s, since +`) {
		t.Errorf("problems %q", problems)
	}
	if rec := r.Record("upgrade"); rec == nil || rec.State == engine.Succeeded {
		t.Errorf("the stalled run: %+v", rec)
	}
	sc.Disable = map[string]string{Progress: "the drain retries on purpose", Terminates: "it does not end"}
	sc.Horizon = 30 * time.Minute
	if _, problems := simulate(t, sc); hasProblem(problems, "invariant progress") || hasProblem(problems, "invariant terminates") {
		t.Errorf("problems of disabled invariants %q", problems)
	}
}

// A run that takes longer than Horizon breaks terminates and is stopped.
func TestTerminates(t *testing.T) {
	sc := lab(t)
	sc.Horizon = 3 * time.Minute
	_, problems := simulate(t, sc)
	if !slices.Contains(problems, "invariant terminates: run upgrade did not end within 3m0s of its start") {
		t.Errorf("problems %q", problems)
	}
}

// A node the model holds that no run's record names is an orphan.
func TestNoOrphanHolds(t *testing.T) {
	sc := modelLab(t)
	m := *sc.Model
	m.HoldState = "node.drained"
	sc.Model = &m
	sc.Clusters[0].Nodes[2].State = map[string]any{"drained": true}
	sc.Runs[0] = Run{Name: "boot", Cluster: "lab", Kind: engine.KindReboot, Nodes: []string{"db-1"}}
	_, problems := simulate(t, sc)
	if want := "invariant noOrphanHolds: db-3 is left with a hold the model's holdState sees, and no run's record names it"; !slices.Contains(problems, want) {
		t.Errorf("problems %q lack %q", problems, want)
	}
	if hasProblem(problems, "invariant noOrphanHolds: db-1") {
		t.Errorf("db-1, which the run released, is an orphan: %q", problems)
	}
}

// Nodes taken across waves break maxUnavailable; a request from a crashed executor breaks
// deadExecutors.
func TestTakenAndDeadExecutors(t *testing.T) {
	rt := &runtime{crashed: map[[2]string]bool{}}
	rt.taken("upgrade", &engine.Record{Plan: []engine.Stage{{Stage: "upgrade", Waves: [][]string{{"db-1"}, {"db-2"}}, Nodes: map[string]*engine.NodeRecord{
		"db-1": {State: engine.Rebooting}, "db-2": {State: engine.Holding, Held: true},
	}}}})
	rt.taken("upgrade", &engine.Record{Plan: []engine.Stage{{Stage: "upgrade", Waves: [][]string{{"db-1"}, {"db-2"}}, Nodes: map[string]*engine.NodeRecord{
		"db-1": {State: engine.Releasing, Held: true}, "db-2": {State: engine.Holding, Held: true},
	}}}})
	rt.taken("upgrade", &engine.Record{Plan: []engine.Stage{{Stage: "upgrade", Waves: [][]string{{"db-1", "db-2"}}, Nodes: map[string]*engine.NodeRecord{
		"db-1": {State: engine.Rebooting}, "db-2": {State: engine.Holding, Held: true},
	}}}})
	rt.dead("lab", simnode.Event{Kind: simnode.KindRequest, Node: "db-1", Executor: "alice", Procedure: "Status"})
	rt.dead("lab", simnode.Event{Kind: simnode.KindCrash, Executor: "alice"})
	rt.dead("lab", simnode.Event{Kind: simnode.KindRequest, Node: "db-1", Executor: "bob", Procedure: "Status"})
	rt.dead("lab", simnode.Event{Kind: simnode.KindRequest, Node: "db-1", Executor: "alice", Procedure: "Reboot"})
	want := []string{
		"invariant maxUnavailable: run upgrade has taken db-1, db-2 at once, of waves [1 2] of stage upgrade, at +",
		"invariant deadExecutors: Reboot reached db-1 from executor alice after its crash",
	}
	if len(rt.problems) != 2 || !strings.HasPrefix(rt.problems[0], want[0]) || rt.problems[1] != want[1] {
		t.Errorf("problems %q, want %q", rt.problems, want)
	}
}

// A bubble whose goroutines all block is a deadlock, which bubble gives as an error.
func TestDeadlock(t *testing.T) {
	err := bubble(t, func(t *testing.T) {
		never := make(chan struct{})
		go func() { <-never }()
		<-never
	})
	if err == nil || !strings.HasPrefix(err.Error(), "deadlock") {
		t.Errorf("bubble: %v", err)
	}
}

// Disable names built-in invariants and says why.
func TestDisableValidate(t *testing.T) {
	sc := lab(t)
	sc.Disable = map[string]string{"quorum": "x", Progress: ""}
	err := sc.Validate()
	for _, want := range []string{"disable.quorum: no built-in invariant quorum", "disable.progress: says why it is off"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
}
