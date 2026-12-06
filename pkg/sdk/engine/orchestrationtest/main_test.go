package orchestrationtest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/golden"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/sdk/sim"
	"github.com/trevex/chalkos/pkg/sdk/simnode"
)

// TestScript runs the orchestration test of the directory $CHALKOS_ORCHESTRATION_TEST names, which
// holds orchestration.json, hooks.json, script.json and expect.golden, and secrets.json for a
// rotation, writes the trail to $CHALKOS_ORCHESTRATION_OUT when it is set, and fails when the
// trail differs from expect.golden.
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
	if d := golden.Diff(string(want), got); d != "" {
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
	d := golden.Diff(strings.Join(lines, ""), got)
	if !strings.Contains(d, "-db-9: rebooting into acmedb-9\n") || !strings.Contains(d, "+"+changed) {
		t.Errorf("the diff does not name the changed line %q:\n%s", changed, d)
	}
	if d := golden.Diff(got, got); d != "" {
		t.Errorf("a trail differs from itself:\n%s", d)
	}
}

// Refusals of a script that cannot run.
func TestScriptRefusals(t *testing.T) {
	dir := filepath.Join("testdata", "acmedb")
	node := map[string]ScriptNode{"db-1": {Config: "{}"}}
	for _, c := range []struct {
		s    Script
		want string
	}{
		{Script{Run: "upgrade", Nodes: node}, "an upgrade needs an image"},
		{Script{Run: "reboot", Node: "db-2", Nodes: node}, "runs[0].nodes: no node db-2 in cluster lab"},
		{Script{Run: "rollback", Nodes: node}, `run "rollback" is not upgrade, reboot, deliver, rotate or bring-up`},
		{Script{Run: "deliver"}, "clusters[0].nodes: the cluster has no nodes"},
		{Script{Run: "deliver", Nodes: node, Hooks: map[string]map[string][]string{"drain": {"db-2": {"OK"}}}}, "hooks[0].on: no node db-2"},
		{Script{Run: "deliver", Nodes: node, Hooks: map[string]map[string][]string{"dran": {"db-1": {"OK"}}}}, `hooks[0].hook: no hook "dran" in the bundles`},
		{Script{Run: "deliver", Nodes: map[string]ScriptNode{"db-1": {Config: "{}", HookFacts: map[string]map[string]any{"plan": {}}}}}, "clusters[0].nodes[0].hookFacts.plan: no hook plan"},
		{Script{Run: "deliver", Nodes: map[string]ScriptNode{"db-1": {Config: "{}", Status: map[string]map[string]any{"kubernetes": {}}}}}, "nodes.db-1.status.kubernetes: the image is of flavor acmedb"},
	} {
		if _, err := scenario(dir, t.TempDir(), c.s); err == nil || err.Error() != c.want {
			t.Errorf("%+v: %v, want %s", c.s, err, c.want)
		}
	}
	// Health needs a descriptor with cluster health hooks.
	noHealth := t.TempDir()
	if err := os.WriteFile(filepath.Join(noHealth, "orchestration.json"), []byte(`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "facts": {"hook": "facts"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	hooks, err := os.ReadFile(filepath.Join(dir, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noHealth, "hooks.json"), hooks, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scenario(noHealth, t.TempDir(), Script{Run: "deliver", Nodes: node, Health: []string{"OK"}}); err == nil || err.Error() != "health[0]: the bundles' descriptors have no cluster health hook" {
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
		}, []string{"db-1 runs config " + sim.Version(s.Nodes["db-1"].Config) + " already\n", "db-3 keeps config " + sim.Version(s.Nodes["db-3"].Config) + ": the trial is confirmed\n", "run Succeeded\n"}},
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

// A rotation's trail says each phase, each hook's answer, the pauses with their notes, the
// finish's waits in the bubble's time and how the rotation ended.
func TestRotateRun(t *testing.T) {
	dir := t.TempDir()
	echo := hook.Read("echo", func(context.Context, hook.Call, struct {
		Message string `json:"message"`
	}) hook.Result[hook.None] {
		return hook.OK(hook.None{}, "")
	})
	settle := hook.Write("settle", func(context.Context, hook.Call, hook.None) hook.Result[hook.None] { return hook.OK(hook.None{}, "") })
	files := map[string]string{
		"hooks.json": string(simnode.Table(t, "chalktest", echo, settle)),
		"orchestration.json": `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest", "rotations": {"fixture": {
			"gate": {"hook": "echo", "args": {"message": "rotation.phase"}}, "hooks": [{"hook": "settle"}],
			"finishAfter": "duration('10m')", "pauseAfter": ["refresh"], "notes": {"hook": "echo", "on": {"anyOf": "node.name == 'n2'"}, "args": {"message": "'notes'"}}}}}`,
		"secrets.json": `{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "chalktest",
			"materials": {"fixtureKey": {"type": "random", "bytes": 32, "group": "fixture"}}, "shares": [{"to": "true", "key": ["fixtureKey"]}]}`,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := Run(t, dir, Script{Run: "rotate", Target: "fixture", Nodes: map[string]ScriptNode{"n1": {Config: ""}, "n2": {Config: ""}},
		Hooks: map[string]map[string][]string{"settle": {"n1": {"RETRY 5s settling", "OK settled"}}, "echo": {"n2": {"OK recreate the Secret s1"}}}})
	for _, want := range []string{
		"lab/fixture: the accept phase\n",
		"  n1: hooks[0] settle on n1: RETRY \"settling\"\n  n1: hooks[0] settle on n1: OK \"settled\"\n",
		"  n1: gate echo on n1: OK \"\"\n",
		"paused after the refresh phase\n  note: recreate the Secret s1\n",
		"the finish waits: the old value is in use until 2000-01-01T00:10:25Z, 10m0s after the switch\n",
		"rotation lab/fixture is finished: every holder has the new value only\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the trail does not say %q:\n%s", want, got)
		}
	}
}

// A bring-up's trail says the bootstrap on the first node bootstrap selects, with its materials
// first, the cluster ID it records, and each join in the waves of join.order; a node that does
// not join within join.timeout stops it, after that long in the bubble's time.
func TestBringUpRun(t *testing.T) {
	dir := t.TempDir()
	type facts struct {
		ID     string `json:"id"`
		Joined bool   `json:"joined"`
	}
	factsHook := hook.Read("facts", func(context.Context, hook.Call, hook.None) hook.Result[facts] { return hook.OK(facts{}, "") })
	boot := hook.Write("bootstrap", func(context.Context, hook.Call, hook.None) hook.Result[facts] { return hook.OK(facts{}, "") })
	files := map[string]string{
		"hooks.json": string(simnode.Table(t, "chalktest", factsHook, boot)),
		"orchestration.json": `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest", "facts": {"hook": "facts"},
			"roles": {"coordinator": "node.name != 'n3'"},
			"bootstrap": {"select": "role.coordinator", "actions": [{"hook": "bootstrap", "on": "target"}], "clusterId": "string(steps.bootstrap.facts.id)"},
			"join": {"order": [{"select": "role.coordinator", "maxParallel": 1}, {"select": "true"}], "joined": "node.status.chalktest.joined",
				"endpoints": "['api']", "timeout": "1m"}}`,
		"secrets.json": `{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "chalktest",
			"materials": {"key": {"type": "random", "bytes": 32}}, "shares": [{"to": "true", "key": ["key"]}]}`,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	joined := map[string]map[string]any{"chalktest": {"joined": true}}
	nodes := map[string]ScriptNode{
		"n1": {Status: joined, HookFacts: map[string]map[string]any{"bootstrap": {"id": "c1"}}},
		"n2": {Status: map[string]map[string]any{"chalktest": {"joined": false}}},
		"n3": {Status: joined},
	}
	got := Run(t, dir, Script{Run: "bring-up", Nodes: nodes})
	want := "bootstrap lab on n1\n  materials n1\n  bootstrap on n1: OK \"\"\n  store     lab initialized, cluster ID c1\nendpoint  api answer\n  materials n2\n" +
		"bring-up stopped: n2 did not join within 1m0s: joined \"node.status.chalktest.joined\" does not hold (<nil>)\n"
	if got != want {
		t.Errorf("trail:\n%s\nwant:\n%s", got, want)
	}
	nodes["n2"] = ScriptNode{Status: joined}
	got = Run(t, dir, Script{Run: "bring-up", Nodes: nodes})
	for _, want := range []string{"  materials n2\njoin n2: joined\nendpoint  api answer\n  materials n3\njoin n3: joined\nbring-up done\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the trail does not say %q:\n%s", want, got)
		}
	}
}
