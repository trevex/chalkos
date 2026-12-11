package sim

import (
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// disruption is the acmedb lab with a disruption d of db-1 whose infrastructure does what h says,
// and no scripted answers.
func disruption(t *testing.T, h HandOver) Scenario {
	t.Helper()
	sc := lab(t)
	sc.Hooks, sc.Health = nil, nil
	sc.Runs = []Run{{Name: "d", Cluster: "lab", Kind: engine.KindDisrupt, Nodes: []string{"db-1"}, HandOver: &h}}
	return sc
}

// count is how many of the events sel selects.
func count(t *testing.T, events []simnode.Event, sel string) int {
	t.Helper()
	tr := mustTrigger(t, sel)
	n := 0
	for _, e := range events {
		if tr.Event.Matches(e) {
			n++
		}
	}
	return n
}

// interrupted is how many reboots of db-1 its infrastructure made, and executed how many the
// engine sent.
func interrupted(events []simnode.Event) (interrupted, executed int) {
	for _, e := range events {
		switch {
		case e.Kind != simnode.KindReboot || e.Node != "db-1":
		case e.Executor == "" && e.Detail == "interrupted":
			interrupted++
		default:
			executed++
		}
	}
	return interrupted, executed
}

// A disruption whose node keeps its boot, as after a live migration, holds and releases it once,
// and reboots nothing.
func TestDisruptLiveBoot(t *testing.T) {
	r := Simulate(t, disruption(t, HandOver{Do: HandOverKeep, For: 2 * time.Minute}))
	r.Expect(t, RunEnds("d", engine.Succeeded), NotRebooted("db-1"), Released("db-1"),
		Called("drain").On("db-1").Times(1), Called("uncordon").On("db-1").Times(1),
		Order("hook drain on db-1", "run d handed over db-1", "hook uncordon on db-1"))
}

// A disruption whose infrastructure reboots the node finds it healthy in its new boot, without a
// Reboot of the engine's.
func TestDisruptReboots(t *testing.T) {
	r := Simulate(t, disruption(t, HandOver{Do: HandOverReboot, For: 3 * time.Minute}))
	r.Expect(t, RunEnds("d", engine.Succeeded), Released("db-1"), Order("run d handed over db-1", "reboot db-1", "boot db-1", "hook uncordon on db-1"))
	if in, ex := interrupted(r.Events("lab")); in != 1 || ex != 0 {
		t.Errorf("%d interrupted reboots, %d of the engine's", in, ex)
	}
}

// A request withdrawn before approval releases the node at once, without the wait for its health.
func TestDisruptWithdrawn(t *testing.T) {
	r := Simulate(t, disruption(t, HandOver{Do: HandOverWithdraw}))
	r.Expect(t, RunEnds("d", engine.Succeeded).Reason("not handed over"), Released("db-1"), NotRebooted("db-1"),
		Trail("d", "db-1: handed over", "db-1: not handed over; released"))
	if trail := r.Trail("d"); strings.Contains(trail, "found healthy") {
		t.Errorf("the run waited for db-1:\n%s", trail)
	}
}

// An executor that crashes during the drain hands nothing over; its resume holds the node again
// and hands it over once.
func TestDisruptCrashedBeforeHandOver(t *testing.T) {
	sc := disruption(t, HandOver{Do: HandOverKeep, For: time.Minute})
	sc.Runs[0].Crash = mustTrigger(t, "hook drain on db-1")
	sc.Runs = append(sc.Runs, Run{Name: "again", Resume: "d", At: mustTrigger(t, "crash d +1m")})
	r := Simulate(t, sc)
	r.Expect(t, Record("d", "plan[0].nodes.db-1.state", "Holding"), RunEnds("again", engine.Succeeded), Released("db-1"))
	if n := count(t, r.Events("lab"), "run d handed over db-1"); n != 0 {
		t.Errorf("the crashed run handed db-1 over %d times", n)
	}
	if n := count(t, r.Events("lab"), "run again handed over db-1"); n != 1 {
		t.Errorf("the resume handed db-1 over %d times", n)
	}
}

// An executor that crashes after the hand-over leaves the node handed over and held; its resume
// hands it over again, which waits for the interruption under way, and does not drain it again.
func TestDisruptResumedAtHandedOver(t *testing.T) {
	sc := disruption(t, HandOver{Do: HandOverReboot, For: 3 * time.Minute})
	sc.Runs[0].Crash = mustTrigger(t, "run d handed over db-1 +10s")
	sc.Runs = append(sc.Runs, Run{Name: "again", Resume: "d", At: mustTrigger(t, "crash d +1m")})
	r := Simulate(t, sc)
	r.Expect(t, Record("d", "plan[0].nodes.db-1.state", "HandedOver"), Record("d", "plan[0].nodes.db-1.held", true),
		RunEnds("again", engine.Succeeded).Resumed(true), Released("db-1"),
		Called("drain").On("db-1").Times(1), Trail("again", "db-1: was handed over before the run was resumed"))
	if n := count(t, r.Events("lab"), "run again handed over db-1"); n != 1 {
		t.Errorf("the resume handed db-1 over %d times", n)
	}
	if in, ex := interrupted(r.Events("lab")); in != 1 || ex != 0 {
		t.Errorf("%d interrupted reboots, %d of the engine's", in, ex)
	}
}

// A quorum gate that denies fails the run before anything held db-1 or handed it over.
func TestDisruptQuorumDenies(t *testing.T) {
	sc := disruption(t, HandOver{Do: HandOverKeep, For: time.Minute})
	sc.Hooks = []Answer{{Hook: "quorum", Answers: []string{"DENIED LAGGING db-3 is behind"}}}
	r := Simulate(t, sc)
	r.Expect(t, RunEnds("d", engine.Failed), NotCalled("drain"), NotCalled("uncordon"))
	if n := count(t, r.Events("lab"), "run d handed over db-1"); n != 0 {
		t.Errorf("handed db-1 over %d times", n)
	}
}

// A disrupt run takes one node and a handOver, which no other kind takes.
func TestDisruptValidation(t *testing.T) {
	for _, c := range []struct {
		change func(r *Run)
		want   string
	}{
		{func(r *Run) { r.Nodes = nil }, "runs[0].nodes: a disruption takes one node, not 0"},
		{func(r *Run) { r.HandOver = nil }, "runs[0].handOver: a disruption needs handOver"},
		{func(r *Run) { r.HandOver.Do = "unplug" }, `runs[0].handOver.do: "unplug" is not reboot, keep or withdraw`},
		{func(r *Run) { r.Kind = engine.KindReboot }, "runs[0].handOver: only a disrupt run takes handOver"},
	} {
		sc := disruption(t, HandOver{Do: HandOverKeep})
		c.change(&sc.Runs[0])
		if err := sc.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Validate = %v, want %s", err, c.want)
		}
	}
}
