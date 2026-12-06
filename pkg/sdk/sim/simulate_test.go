package sim

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// The acmedb upgrade gives its golden trail and shows each of
// its expectations; its reboots are of the run's executor.
func TestSimulateUpgrade(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	r := Simulate(t, sc)
	for _, e := range r.Events("lab") {
		if e.Kind == simnode.KindReboot && e.Executor != "upgrade" {
			t.Errorf("%s by executor %q, want the run's", e, e.Executor)
		}
	}
}

// lab is testdata/upgrade.yaml without its expectations and golden, for a test to change.
func lab(t *testing.T) Scenario {
	t.Helper()
	sc, err := Load(filepath.Join("testdata", "upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sc.Expect, sc.Golden = nil, ""
	return sc
}

// Groups make nodes, two clusters run at once, and a fault that holds for good is set before the
// run: a node that falls back fails the upgrade of its cluster alone.
func TestSimulateGroupsClustersAndFaults(t *testing.T) {
	sc := lab(t)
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

// A ready gate that pauses on its timeout pauses the acmedb upgrade at db-1's ready gate, with db-1
// held on its new image, and the run goes on once the gate passes.
func TestSimulateReadyPause(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "ready-pause.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	Simulate(t, sc)
}
