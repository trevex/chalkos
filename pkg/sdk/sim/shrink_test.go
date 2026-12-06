package sim

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// ddmin keeps the keys whose set still fails, and no more.
func TestDdmin(t *testing.T) {
	keys := strings.Split("a b c d e f g h", " ")
	got := ddmin(keys, func(k []string) bool { return slices.Contains(k, "c") && slices.Contains(k, "f") })
	if !slices.Equal(got, []string{"c", "f"}) {
		t.Errorf("ddmin kept %q, want c and f", got)
	}
}

// An exploration whose model breaks once a node is down shrinks to one fault, a node down, on
// one node of the group; the shrunk scenario, written and loaded again, breaks the same.
func TestShrink(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "explore.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := *sc.Model
	m.Invariants = append(slices.Clone(m.Invariants), Invariant{Name: "never down", Always: "!nodes.exists(n, n.faulted)"})
	sc.Model = &m
	sc.Explore.Faults = FaultRates{Down: Rate{Rate: 0.2, Lasting: []time.Duration{time.Minute}}, HookRetry: 0.3}
	var shrunk Scenario
	var problems []string
	ok := false
	for seed := uint64(1); !ok && seed <= 20; seed++ {
		shrunk, problems, ok = Shrink(t, sc, seed)
	}
	if !ok {
		t.Fatal("no seed of 1-20 failed")
	}
	if only := shrunk.Explore.Only; len(only) != 1 || !strings.HasPrefix(only[0], "minute/") {
		t.Errorf("shrunk to faults %q, want one node down", only)
	}
	// The group keeps the nodes up to the one that is down, db-N of minute/M/db-N/down.
	if g, only := shrunk.Clusters[0].Nodes[0].Group, shrunk.Explore.Only; len(only) == 1 && !strings.Contains(only[0], fmt.Sprintf("/db-%d/", g.Count)) {
		t.Errorf("shrunk to %d nodes for %q", g.Count, only)
	}
	if len(problems) == 0 || invariantOf(problems[0]) != "invariant never down" {
		t.Errorf("the shrunk scenario's problems %q", problems)
	}

	path := filepath.Join(t.TempDir(), "failures", "explore-5.yaml")
	if err := WriteScenario(path, shrunk); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	again.Model = &m
	if err := again.Validate(); err != nil {
		t.Fatal(err)
	}
	seeds, _ := ParseSeeds(again.Explore.Seeds)
	if _, ps := simulateWith(t, again, simOptions{seed: seeds[0], explore: again.Explore}); !slices.Equal(ps, problems) {
		t.Errorf("the written scenario breaks with %q, want %q", ps, problems)
	}
}

// A crash sweep crashes the upgrade's executor right after each side effect of a clean run and
// resumes it: every resume succeeds and every node is rebooted.
func TestCrashSweep(t *testing.T) {
	sc := lab(t)
	runs := 0
	CrashSweep(t, sc, ResumeAfter(0), func(t *testing.T, r *Result) {
		runs++
		r.Expect(t, RunEnds("upgrade~resume", engine.Succeeded), Rebooted("db-1", "db-2", "db-3"))
	})
	if runs < 15 {
		t.Errorf("the sweep ran %d crashes, want one per side effect", runs)
	}
}
