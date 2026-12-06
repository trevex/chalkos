package orchestrationtest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestScript runs the orchestration test of the directory $CHALKOS_ORCHESTRATION_TEST names, which
// holds orchestration.json, hooks.json, script.json and expect.golden, writes the trail to
// $CHALKOS_ORCHESTRATION_OUT when it is set, and fails when the trail differs from expect.golden.
// Without the variable it runs the package's own test, testdata/acmedb.
func TestScript(t *testing.T) {
	dir := cmp.Or(os.Getenv("CHALKOS_ORCHESTRATION_TEST"), filepath.Join("testdata", "acmedb"))
	got := Run(t, dir, readScript(t, filepath.Join(dir, "script.json")))
	if out := os.Getenv("CHALKOS_ORCHESTRATION_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(filepath.Join(dir, "expect.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if d := diff(string(want), got); d != "" {
		t.Errorf("the trail differs from expect.golden (-golden +trail):\n%s", d)
	}
}

// A golden with a line the trail lacks and without one it has gives a diff naming both.
func TestFailingGolden(t *testing.T) {
	dir := filepath.Join("testdata", "acmedb")
	got := Run(t, dir, readScript(t, filepath.Join(dir, "script.json")))
	lines := strings.SplitAfter(got, "\n")
	changed := lines[3]
	lines[3] = "db-9: rebooting into acmedb-9\n"
	d := diff(strings.Join(lines, ""), got)
	if !strings.Contains(d, "-db-9: rebooting into acmedb-9\n") || !strings.Contains(d, "+"+changed) {
		t.Errorf("the diff does not name the changed line %q:\n%s", changed, d)
	}
	if d := diff(got, got); d != "" {
		t.Errorf("a trail differs from itself:\n%s", d)
	}
}

// Refusals of a script that cannot run.
func TestScriptRefusals(t *testing.T) {
	orch, err := os.ReadFile(filepath.Join("testdata", "acmedb", "orchestration.json"))
	if err != nil {
		t.Fatal(err)
	}
	hooks, err := os.ReadFile(filepath.Join("testdata", "acmedb", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	node := map[string]ScriptNode{"db-1": {Config: "{}"}}
	for _, c := range []struct {
		s    Script
		want string
	}{
		{Script{Run: "upgrade", Nodes: node}, "an upgrade needs an image"},
		{Script{Run: "reboot", Node: "db-2", Nodes: node}, `a reboot needs the node it reboots, not "db-2"`},
		{Script{Run: "rollback", Nodes: node}, `run "rollback" is not upgrade, reboot or deliver`},
		{Script{Run: "deliver"}, "the script has no nodes"},
		{Script{Run: "deliver", Nodes: node, Hooks: map[string]map[string][]string{"drain": {"db-2": {"OK"}}}}, "hooks.drain: no node db-2"},
		{Script{Run: "deliver", Nodes: node, Hooks: map[string]map[string][]string{"dran": {"db-1": {"OK"}}}}, "hooks.dran: the image has no hook dran"},
		{Script{Run: "deliver", Nodes: map[string]ScriptNode{"db-1": {Config: "{}", HookFacts: map[string]map[string]any{"plan": {}}}}}, "nodes.db-1.hookFacts.plan: the image has no hook plan"},
		{Script{Run: "deliver", Nodes: map[string]ScriptNode{"db-1": {Config: "{}", Status: map[string]map[string]any{"kubernetes": {}}}}}, "nodes.db-1.status.kubernetes: the image is of flavor acmedb"},
	} {
		if _, err := newRun(orch, hooks, c.s); err == nil || err.Error() != c.want {
			t.Errorf("%+v: %v, want %s", c.s, err, c.want)
		}
	}
	// Health needs a descriptor with cluster health hooks.
	noHealth := []byte(`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "facts": {"hook": "facts"}}`)
	if _, err := newRun(noHealth, hooks, Script{Run: "deliver", Nodes: node, Health: []string{"OK"}}); err == nil || err.Error() != "health: the descriptor has no cluster health hook" {
		t.Errorf("health without cluster health hooks: %v", err)
	}
}

func readScript(t *testing.T, path string) Script {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var s Script
	if err := dec.Decode(&s); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return s
}

// diff is a line diff of want and got: the lines of their longest common subsequence with a
// space, those only want has with "-" and those only got has with "+"; empty when they are equal.
func diff(want, got string) string {
	if want == got {
		return ""
	}
	a, b := strings.SplitAfter(want, "\n"), strings.SplitAfter(got, "\n")
	// lcs[i][j] is the length of the longest common subsequence of a[i:] and b[j:].
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out strings.Builder
	line := func(prefix, s string) {
		if s != "" {
			fmt.Fprintf(&out, "%s%s", prefix, strings.TrimSuffix(s, "\n")+"\n")
		}
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			line(" ", a[i])
			i, j = i+1, j+1
		case j < len(b) && (i == len(a) || lcs[i][j+1] >= lcs[i+1][j]):
			line("+", b[j])
			j++
		default:
			line("-", a[i])
			i++
		}
	}
	return out.String()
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

// A reboot, a delivery and a plan the engine refuses, on the package's own fixture.
func TestRuns(t *testing.T) {
	dir := filepath.Join("testdata", "acmedb")
	s := readScript(t, filepath.Join(dir, "script.json"))
	s.Health = nil
	for _, c := range []struct {
		name string
		edit func(s *Script)
		want []string
	}{
		{"reboot", func(s *Script) { s.Run, s.Node = "reboot", "db-1" },
			[]string{"wave 1: db-1\n", "db-1: rebooting into ", "db-1: afterReboot action uncordon on db-1: OK \"\"\n", "run Succeeded\n"}},
		{"deliver", func(s *Script) {
			s.Run = "deliver"
			n := s.Nodes["db-3"]
			n.Running = "apiVersion: acmedb.example.org/v1\nkind: Database\nmetadata:\n  name: old\nspec: {}\n"
			s.Nodes["db-3"] = n
		}, []string{"db-1 runs config " + version(s.Nodes["db-1"].Config) + " already\n", "db-3 keeps config " + version(s.Nodes["db-3"].Config) + ": the trial is confirmed\n", "run Succeeded\n"}},
		{"refused", func(s *Script) { s.Set = map[string]map[string]any{"acmedb": {"maxLag": 5}} },
			[]string{"plan refused: "}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := s
			s.Nodes = maps.Clone(s.Nodes)
			c.edit(&s)
			got := Run(t, dir, s)
			for _, want := range c.want {
				if !strings.Contains(got, want) {
					t.Errorf("the trail does not say %q:\n%s", want, got)
				}
			}
		})
	}
}
