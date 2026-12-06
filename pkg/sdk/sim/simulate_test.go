package sim

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/sdk/engine"
	"github.com/trevex/chalkos/pkg/sdk/simnode"
)

// The scenario of orchestrationtest's own test gives that test's golden trail.
func TestSimulateGivesTheGoldenTrail(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(sc.Bundle, "expect.golden"))
	if err != nil {
		t.Fatal(err)
	}
	r := Simulate(t, sc)
	if got := r.Trail("upgrade"); got != string(want) {
		t.Errorf("trail:\n%s\nwant:\n%s", got, want)
	}
	if rec := r.Record("upgrade"); rec == nil || rec.State != engine.Succeeded {
		t.Errorf("record %+v", rec)
	}
	var reboots []string
	for _, e := range r.Events("lab") {
		if e.Kind == simnode.KindReboot {
			reboots = append(reboots, e.Node)
			if e.Executor != "upgrade" {
				t.Errorf("%s by executor %q, want the run's", e, e.Executor)
			}
		}
	}
	if !slices.Equal(reboots, []string{"db-1", "db-3", "db-2"}) {
		t.Errorf("reboots %q", reboots)
	}
}

// Groups make nodes, two clusters run at once, and a fault that holds for good is set before the
// run: a node that falls back fails the upgrade of its cluster alone.
func TestSimulateGroupsClustersAndFaults(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sc.Hooks, sc.Health = nil, nil
	sc.Clusters = append(sc.Clusters, Cluster{Name: "lab2", Config: sc.Clusters[0].Config, Nodes: []Node{
		{Name: "lead", Facts: map[string]any{"member": true, "leader": true}},
		{Group: &Group{Name: "w%d", Count: 3}, Facts: map[string]any{"member": true, "leader": false}},
	}})
	sc.Runs = append(sc.Runs, Run{Name: "second", Cluster: "lab2", Kind: engine.KindUpgrade, Image: "acmedb-2"})
	sc.Faults = []Fault{{Node: "w2", Do: FallsBack}}
	r := Simulate(t, sc)
	if rec := r.Record("upgrade"); rec.State != engine.Succeeded {
		t.Errorf("lab's upgrade %s:\n%s", rec.State, r.Trail("upgrade"))
	}
	if rec := r.Record("second"); rec.State == engine.Succeeded || !strings.Contains(r.Trail("second"), "w2") {
		t.Errorf("lab2's upgrade %s:\n%s", rec.State, r.Trail("second"))
	}
	if !slices.ContainsFunc(r.Events("lab2"), func(e simnode.Event) bool { return e.Kind == simnode.KindFallback && e.Node == "w2" }) {
		t.Errorf("no fallback of w2 in %v", r.Events("lab2"))
	}
}

// What Simulate does not do yet is refused before a run.
func TestSupported(t *testing.T) {
	sc := Scenario{
		Runs:   []Run{{Name: "a", Cluster: "lab", At: Trigger{At: 1}}, {Name: "b", Cluster: "lab"}},
		Hooks:  []Answer{{Hook: "drain", Target: "db-1"}},
		Health: []Health{{Answer: "OK", Window: Window{Lasting: 1}}},
		Faults: []Fault{{Node: "db-1", Do: Down, From: "a"}, {Node: "db-1", Do: SlowPull, Lasting: 1}},
	}
	err := sc.supported()
	for _, want := range []string{
		"runs[0].at: a run at a trigger", "runs[1].cluster: a second run on cluster lab", "hooks[0]: an answer for a target",
		"health[0]: health in a window", "faults[0]: a fault at a trigger",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "faults[1]") {
		t.Errorf("a slow pull is refused: %v", err)
	}
}

// The lines of the nodes of a wave that change at once are grouped by node in the wave's order;
// other lines stay where they are.
func TestGroupedLines(t *testing.T) {
	lines := []string{
		"cluster: settle 1m: OK",
		"db-3: installing acmedb-2",
		"db-1: installing acmedb-2",
		"db-3: installed acmedb-2",
		"db-1 runs config 1234abcd",
		"cluster: health OK",
		"db-3: rebooting into acmedb-2",
		"db-2: installing acmedb-2",
		"db-2: installed acmedb-2",
	}
	want := []string{
		"cluster: settle 1m: OK",
		"db-1: installing acmedb-2",
		"db-1 runs config 1234abcd",
		"db-3: installing acmedb-2",
		"db-3: installed acmedb-2",
		"cluster: health OK",
		"db-3: rebooting into acmedb-2",
		"db-2: installing acmedb-2",
		"db-2: installed acmedb-2",
	}
	if got := grouped(lines, [][]string{{"db-1", "db-3"}, {"db-2"}}); !slices.Equal(got, want) {
		t.Errorf("grouped:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
