package sim

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// invariantOf is the invariant a problem names, as "invariant progress" of a built-in one's
// "invariant progress: ..." and of a model's "invariant quorum of cluster lab broke ...", or the
// problem itself.
func invariantOf(problem string) string {
	rest, ok := strings.CutPrefix(problem, "invariant ")
	if !ok {
		return problem
	}
	end := len(rest)
	for _, sep := range []string{":", " of cluster "} {
		if i := strings.Index(rest, sep); i >= 0 && i < end {
			end = i
		}
	}
	return "invariant " + rest[:end]
}

// Shrink makes the failing seed of an exploration small: it reruns the seed with fewer of the
// faults that fired, by delta debugging over their decisions, then with fewer nodes in the
// clusters' groups, and keeps each step that still breaks the invariant that broke first. It
// gives the shrunk scenario, an exploration of that seed alone whose explore.only names the
// faults that may fire, and the problems of its run; false when the seed does not fail.
func Shrink(t *testing.T, sc Scenario, seed uint64) (Scenario, []string, bool) {
	t.Helper()
	spec := ExploreSpec{}
	if sc.Explore != nil {
		spec = *sc.Explore
	}
	sc.Expect, sc.Golden = nil, ""
	run := func(sc Scenario, only []string) (*Result, []string) {
		s := spec
		s.Only = only
		return simulateWith(t, sc, simOptions{seed: seed, explore: &s})
	}
	r, problems := run(sc, nil)
	if len(problems) == 0 {
		return sc, nil, false
	}
	target := invariantOf(problems[0])
	breaks := func(sc Scenario, only []string) bool {
		_, ps := run(sc, nonNil(only))
		return slices.ContainsFunc(ps, func(p string) bool { return invariantOf(p) == target })
	}
	keys := ddmin(r.faultKeys, func(keys []string) bool { return breaks(sc, keys) })
	for i := range sc.Clusters {
		for j := range sc.Clusters[i].Nodes {
			g := sc.Clusters[i].Nodes[j].Group
			for g != nil && g.Count > 1 {
				smaller := shrunkGroup(sc, i, j, g.Count-1)
				if !breaks(smaller, keys) {
					break
				}
				sc, g = smaller, smaller.Clusters[i].Nodes[j].Group
			}
		}
	}
	spec.Only, spec.Seeds, spec.Schedules = nonNil(keys), fmt.Sprint(seed), 0
	sc.Explore = &spec
	_, problems = run(sc, spec.Only)
	return sc, problems, true
}

// shrunkGroup is sc with group j of cluster i of count nodes.
func shrunkGroup(sc Scenario, i, j, count int) Scenario {
	sc.Clusters = slices.Clone(sc.Clusters)
	sc.Clusters[i].Nodes = slices.Clone(sc.Clusters[i].Nodes)
	g := *sc.Clusters[i].Nodes[j].Group
	g.Count = count
	sc.Clusters[i].Nodes[j].Group = &g
	return sc
}

// ddmin is the smallest subset of keys, by delta debugging, that fails keeps: it removes chunks
// of keys while the rest still fails, halving the chunks until single keys.
func ddmin(keys []string, fails func([]string) bool) []string {
	n := 2
	for len(keys) >= 2 {
		chunk := (len(keys) + n - 1) / n
		reduced := false
		for i := 0; i < len(keys); i += chunk {
			rest := slices.Concat(keys[:i], keys[min(i+chunk, len(keys)):])
			if fails(rest) {
				keys, n, reduced = rest, max(n-1, 2), true
				break
			}
		}
		if !reduced {
			if n >= len(keys) {
				break
			}
			n = min(n*2, len(keys))
		}
	}
	if len(keys) == 1 && fails(nil) {
		return nil
	}
	return keys
}

// WriteScenario writes sc to path as YAML, its paths relative to path's directory.
func WriteScenario(path string, sc Scenario) error {
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return err
	}
	rel := func(p *string) {
		if *p == "" {
			return
		}
		if abs, err := filepath.Abs(*p); err == nil {
			if r, err := filepath.Rel(dir, abs); err == nil {
				*p = r
			}
		}
	}
	sc.APIVersion, sc.Kind = APIVersion, Kind
	sc.Clusters = slices.Clone(sc.Clusters)
	sc.Images = slices.Clone(sc.Images)
	rel(&sc.Bundle)
	rel(&sc.Golden)
	rel(&sc.ModelFile)
	for i := range sc.Images {
		rel(&sc.Images[i].Bundle)
	}
	for i := range sc.Clusters {
		c := &sc.Clusters[i]
		rel(&c.Config)
		c.Nodes = slices.Clone(c.Nodes)
		for j := range c.Nodes {
			rel(&c.Nodes[j].Config)
			rel(&c.Nodes[j].Running)
		}
	}
	data, err := yaml.Marshal(sc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// ResumeAfter are the waits after a crash a sweep resumes after.
func ResumeAfter(d ...time.Duration) []time.Duration { return d }

// CrashSweep runs the scenario clean, then once per side effect of the clean run and wait of
// resumeAfter, [0s, 10m] when empty: the side effect's executor crashes right after the node
// took it, and its run is resumed, as "<run>~resume", after the wait. Each sweep run is a
// subtest, which fails with the invariants that broke, and which check, when set, checks too.
// Unlike a scripted crash, the sweep is exhaustive for single crashes.
func CrashSweep(t *testing.T, sc Scenario, resumeAfter []time.Duration, check func(t *testing.T, r *Result)) {
	t.Helper()
	if len(resumeAfter) == 0 {
		resumeAfter = []time.Duration{0, 10 * time.Minute}
	}
	sc.Expect, sc.Golden = nil, ""
	clean, problems := simulate(t, sc)
	for _, p := range problems {
		t.Errorf("the clean run: %s", p)
	}
	runOf := map[string]Run{}
	for _, r := range sc.runs() {
		if _, ok := runOf[r.executor()]; !ok {
			runOf[r.executor()] = r
		}
	}
	for _, c := range clean.clusters {
		events := clean.history[c]
		for i, e := range events {
			r, ok := runOf[e.Executor]
			if e.Fence == 0 || !ok || r.Cluster != c {
				continue
			}
			sel := Selector{Kind: e.Kind, Node: e.Node}
			if e.Kind == simnode.KindHook {
				sel.Hook = e.Hook
			}
			for _, prior := range events[:i+1] {
				if sel.Matches(prior) {
					sel.Nth++
				}
			}
			for _, wait := range resumeAfter {
				name := fmt.Sprintf("crash-at/%s/resume-%v", sel.String(), wait)
				t.Run(name, func(t *testing.T) {
					s := sc
					s.Runs = slices.Clone(sc.Runs)
					for k := range s.Runs {
						if s.Runs[k].Name == r.Name {
							s.Runs[k].Crash = Trigger{Event: &sel}
						}
					}
					s.Runs = append(s.Runs, Run{Name: r.Name + "~resume", Resume: r.Name,
						At: Trigger{Event: &Selector{Kind: simnode.KindCrash, Executor: r.executor()}, Delay: wait}})
					res, problems := simulate(t, s)
					for _, p := range problems {
						t.Error(p)
					}
					if check != nil {
						check(t, res)
					}
				})
			}
		}
	}
}
