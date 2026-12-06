package orchestrationtest

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	"github.com/trevex/chalkos/pkg/sdk/sim"
)

// Run runs the script against a simulated cluster of its nodes, whose images carry dir's
// orchestration.json and hooks.json, and gives the run's trail, as sim.Simulate runs the
// scenario the script is and Result.Trail gives it. A rotation and a bring-up, which sim does
// not run, give rotate's and bringUp's trail, with the materials of dir's secrets.json, in a
// synctest bubble of their own.
func Run(t *testing.T, dir string, s Script) string {
	t.Helper()
	switch s.Run {
	case "rotate":
		return inBubble(t, dir, s, rotate)
	case "bring-up":
		return inBubble(t, dir, s, bringUp)
	}
	sc, err := scenario(dir, t.TempDir(), s)
	if err != nil {
		t.Fatal(err)
	}
	return sim.Simulate(t, sc).Trail(runName)
}

// runName is the name of the script's run in its scenario.
const runName = "run"

// scenario is the script as a scenario of one cluster, lab, and one run, whose nodes' documents
// it writes to files in tmp. It is checked as Simulate checks it.
func scenario(dir, tmp string, s Script) (sim.Scenario, error) {
	hooks, err := os.ReadFile(filepath.Join(dir, "hooks.json"))
	if err != nil {
		return sim.Scenario{}, err
	}
	table, err := hook.ParseTable(hooks)
	if err != nil {
		return sim.Scenario{}, err
	}
	sc := sim.Scenario{Name: "orchestration test", Bundle: dir, Clusters: []sim.Cluster{{Name: "lab"}}}
	write := func(name, text string) (string, error) {
		path := filepath.Join(tmp, name)
		return path, os.WriteFile(path, []byte(text), 0o644)
	}
	for _, name := range slices.Sorted(maps.Keys(s.Nodes)) {
		sn := s.Nodes[name]
		for fl := range sn.Status {
			if fl != table.Flavor {
				return sc, fmt.Errorf("nodes.%s.status.%s: the image is of flavor %s", name, fl, table.Flavor)
			}
		}
		n := sim.Node{Name: name, Facts: sn.Status[table.Flavor], HookFacts: sn.HookFacts}
		if n.Config, err = write(name+".yaml", sn.Config); err != nil {
			return sc, err
		}
		if sn.Running != "" {
			if n.Running, err = write(name+"-running.yaml", sn.Running); err != nil {
				return sc, err
			}
		}
		if sn.Image != nil {
			// Every node runs the image of root 01…, whatever its facts.
			n.Image = "running-" + name
			sc.Images = append(sc.Images, sim.Image{Name: n.Image, Facts: sn.Image, Root: strings.Repeat("01", 32)})
		}
		sc.Clusters[0].Nodes = append(sc.Clusters[0].Nodes, n)
	}
	r := sim.Run{Name: runName, Cluster: "lab", Executor: "orchestration-test", Kind: engine.Kind(s.Run), Flags: sim.Flags{
		MaxUnavailable: s.MaxUnavailable, AllowDisruption: s.AllowDisruption, AllowDegraded: s.AllowDegraded, Set: s.Set,
	}}
	switch r.Kind {
	case engine.KindUpgrade:
		if s.Image == nil {
			return sc, fmt.Errorf("an upgrade needs an image")
		}
		r.Image = s.Image.Name
		sc.Images = append(sc.Images, sim.Image{Name: s.Image.Name, Facts: s.Image.Facts})
	case engine.KindReboot:
		r.Nodes = []string{s.Node}
	case engine.KindDeliver:
	default:
		return sc, fmt.Errorf("run %q is not upgrade, reboot, deliver, rotate or bring-up", s.Run)
	}
	sc.Runs = []sim.Run{r}
	for _, h := range slices.Sorted(maps.Keys(s.Hooks)) {
		for _, node := range slices.Sorted(maps.Keys(s.Hooks[h])) {
			sc.Hooks = append(sc.Hooks, sim.Answer{Hook: h, On: node, Answers: s.Hooks[h][node]})
		}
	}
	if len(s.Health) > 0 {
		sc.Health = []sim.Health{{Answers: s.Health}}
	}
	return sc, sc.Validate()
}

// inBubble reads dir's bundle and secrets.json and runs run, rotate or bringUp, in a synctest
// bubble, whose clock starts at 2000-01-01T00:00:00Z.
func inBubble(t *testing.T, dir string, s Script, run func(t *testing.T, orch, hooks, secrets []byte, s Script) (string, error)) string {
	t.Helper()
	var files [3][]byte
	for i, name := range []string{orchestration.File, hook.TableFile, materials.File} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		files[i] = data
	}
	var trail string
	synctest.Test(t, func(t *testing.T) {
		var err error
		if trail, err = run(t, files[0], files[1], files[2], s); err != nil {
			t.Fatal(err)
		}
	})
	return trail
}
