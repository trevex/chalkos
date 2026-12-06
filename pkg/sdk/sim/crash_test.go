package sim

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// An executor that crashes right after db-3 took its activation leaves its record Running; a
// resume ten minutes later continues it: db-3 is not drained again, and every node is upgraded.
// Nothing reaches a node from the crashed view, and the crashed run's trail ends at the crash.
func TestCrashAndResume(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "crash.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	r := Simulate(t, sc)
	// The crash came as db-3 took its activation, before the run said so.
	if trail := r.Trail("first"); strings.Contains(trail, "run Running") || strings.Contains(trail, "db-3: activated") || !strings.Contains(trail, "db-3: beforeReboot action drain") {
		t.Errorf("the crashed run's trail:\n%s", trail)
	}
	crash, resume := mustAt(t, r.Events("lab"), "crash alice"), mustAt(t, r.Events("lab"), "resume first")
	if resume != crash+10*time.Minute {
		t.Errorf("resumed at %v, crashed at %v", resume, crash)
	}
	if !strings.Contains(r.Trail("again"), "run Succeeded") {
		t.Errorf("the resume's trail:\n%s", r.Trail("again"))
	}
}

// A stop asks the run to stop at its next safe point, and it ends Stopped; a lease that lapsed
// stops the run from sending anything more.
func TestStopAndLeaseLapse(t *testing.T) {
	sc := lab(t)
	sc.Runs[0].Stop = mustTrigger(t, "boot db-1")
	r := Simulate(t, sc)
	r.Expect(t, RunEnds("upgrade", engine.Stopped).Reason("requested"), NotRebooted("db-3", "db-2"))

	sc = lab(t)
	sc.Runs[0].LeaseLapses = mustTrigger(t, "boot db-1")
	r = Simulate(t, sc)
	if rec := r.Record("upgrade"); rec == nil || rec.State == engine.Succeeded {
		t.Errorf("the run whose lease lapsed: %+v\n%s", rec, r.Trail("upgrade"))
	}
	r.Expect(t, NotRebooted("db-3", "db-2"))
}

// A crash of a run that is not running, and a resume of nothing, say so.
func TestCrashProblems(t *testing.T) {
	sc := lab(t)
	sc.Runs = append(sc.Runs, Run{Name: "later", Cluster: "lab", Kind: engine.KindReboot, Nodes: []string{"db-1"}, At: mustTrigger(t, "run upgrade succeeded"), Crash: mustTrigger(t, "reboot db-1")})
	_, problems := simulate(t, sc)
	if !slices.Contains(problems, "run later: its crash came while it did not run") {
		t.Errorf("problems %q", problems)
	}
	sc = lab(t)
	sc.Runs = append(sc.Runs, Run{Name: "again", Resume: "upgrade", At: mustTrigger(t, "run upgrade succeeded")})
	r := Simulate(t, sc)
	if !strings.HasPrefix(r.Trail("again"), "nothing to resume: the store of executor upgrade keeps no unfinished run") {
		t.Errorf("a resume of a run that succeeded:\n%s", r.Trail("again"))
	}
	if r.Events("lab")[0].Kind == simnode.KindCrash {
		t.Error("a crash before any run")
	}
	sc.Runs[1].Resume = "nope"
	if err := sc.Validate(); err == nil || !strings.Contains(err.Error(), "runs[1].resume: no run nope before it, nor a cluster from a record, to resume") {
		t.Errorf("a resume of no run: %v", err)
	}
}
