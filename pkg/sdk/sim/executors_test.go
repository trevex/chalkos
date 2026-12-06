package sim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// competing is the lab with alice's upgrade and bob's delivery, which starts once db-1 rebooted,
// each of the store given.
func competing(t *testing.T, store string) Scenario {
	sc := lab(t)
	sc.Hooks, sc.Health = nil, nil
	// db-3 runs older documents, which bob's delivery replaces.
	old := filepath.Join(t.TempDir(), "old.yaml")
	if err := os.WriteFile(old, []byte("apiVersion: acmedb.example.org/v1\nkind: Database\nmetadata:\n  name: old\nspec: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sc.Clusters[0].Nodes[2].Running = old
	sc.Runs = []Run{
		{Name: "alice-run", Cluster: "lab", Executor: "alice", Kind: engine.KindUpgrade, Image: "acmedb-2", Store: store},
		{Name: "bob-run", Cluster: "lab", Executor: "bob", Kind: engine.KindDeliver, At: mustTrigger(t, "reboot db-1"), Store: store},
	}
	return sc
}

// With stores of their own, only the nodes' fences arbitrate: bob's delivery takes a newer fence,
// alice's run is fenced out, and no node accepts a side effect of an older fence after a newer.
func TestCompetingExecutorsOwnStores(t *testing.T) {
	r := Simulate(t, competing(t, ""))
	r.Expect(t, RunEnds("alice-run", engine.FencedOut), RunEnds("bob-run", engine.Succeeded))
	executors := map[uint64]string{}
	for _, e := range r.Events("lab") {
		if e.Fence > 0 {
			executors[e.Fence] = e.Executor
		}
	}
	if executors[1] != "alice" || executors[2] != "bob" {
		t.Errorf("side effects by fence generation: %v, want alice's of 1 and bob's of 2", executors)
	}
}

// With the cluster's shared store, bob's run waits for alice's run lock and then runs: both
// succeed, bob's after alice's.
func TestCompetingExecutorsSharedStore(t *testing.T) {
	r := Simulate(t, competing(t, StoreShared))
	r.Expect(t,
		RunEnds("alice-run", engine.Succeeded),
		RunEnds("bob-run", engine.Succeeded),
		Order("run alice-run succeeded", "run bob-run started"),
	)
}

// A side effect of an older fence after a newer one breaks fences.
func TestFencesInvariant(t *testing.T) {
	rt := &runtime{fences: map[[2]string]uint64{}}
	rt.fenced("lab", simnode.Event{Kind: simnode.KindStage, Node: "db-1", Executor: "bob", Fence: 3})
	rt.fenced("lab", simnode.Event{Kind: simnode.KindReboot, Node: "db-1", Executor: "alice", Fence: 2})
	rt.fenced("lab", simnode.Event{Kind: simnode.KindReboot, Node: "db-2", Executor: "alice", Fence: 2})
	if len(rt.problems) != 1 || !strings.HasPrefix(rt.problems[0], `invariant fences: db-1 accepted "reboot db-1" of executor alice with fence generation 2, after one of generation 3`) {
		t.Errorf("problems %q", rt.problems)
	}
}
