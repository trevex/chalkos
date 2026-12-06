package sim

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// modelLab is testdata/model-upgrade.yaml without its expectations, for a test to change.
func modelLab(t *testing.T) Scenario {
	t.Helper()
	sc, err := Load(filepath.Join("testdata", "model-upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sc.Expect = nil
	return sc
}

// With acmedb's model, the leader's facts follow the model's state: db-2 leads, goes last and
// hands its lead off; each voter catches up after its boot, which the health hook reports, so
// the run pauses after each node. The sometimes invariant held.
func TestModelUpgrade(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "model-upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	r := Simulate(t, sc)
	if !r.Sometimes()["a pause happened"] {
		t.Errorf("sometimes %v", r.Sometimes())
	}
}

// A scripted answer replaces the model's for the calls it matches: health answers OK, so the
// run never pauses.
func TestScriptedAnswersOverrideTheModel(t *testing.T) {
	sc := modelLab(t)
	sc.Health = []Health{{Answer: "OK"}}
	r := Simulate(t, sc)
	r.Expect(t, NotCalled("health").Result("DENIED"), RunEnds("upgrade", engine.Succeeded))
	if strings.Contains(r.Trail("upgrade"), "paused") {
		t.Errorf("the run paused:\n%s", r.Trail("upgrade"))
	}
}

// An invariant that breaks, and an expression that fails, are problems of the simulation that
// name when and where.
func TestModelProblems(t *testing.T) {
	sc := modelLab(t)
	m := *sc.Model
	m.Invariants = append(slices.Clone(m.Invariants), Invariant{Name: "db-2 leads", Always: `cluster.leader == "db-2"`})
	m.Hooks = maps.Clone(m.Hooks)
	m.Hooks["drain"] = []HookRule{{When: "args.nope == 1"}}
	sc.Model = &m
	_, problems := simulate(t, sc)
	// The time of the break depends on when health let the run go on, so the test names its
	// event alone.
	broke := slices.ContainsFunc(problems, func(p string) bool {
		return strings.HasPrefix(p, "invariant db-2 leads of cluster lab broke at +") &&
			strings.HasSuffix(p, `, after "hook leader-transfer on db-2 for db-2 with {\"away\":\"db-2\"}: OK"`)
	})
	if !broke || !slices.Contains(problems, "model.hooks.drain[0].when: no such key: nope, on drain on db-1") {
		t.Errorf("problems %q", problems)
	}
}

// A model and its uses are checked before the simulation, each problem by its path.
func TestModelValidate(t *testing.T) {
	sc := modelLab(t)
	m := *sc.Model
	m.Flavor = "other"
	m.Hooks = map[string][]HookRule{
		"nope":   {{}},
		"drain":  {{When: "node.", Answer: "MAYBE", Set: map[string]string{"node.cordoned": "true", "nodes.x": "1"}}},
		"quorum": {{Set: map[string]string{"target.drained": "true"}}},
	}
	m.Events = map[string][]Reaction{"explode": {{}}, "boot": {{Set: map[string]string{"target.drained": "true"}}}}
	m.Let = map[string]string{"voters": "nodes", "lead": "voters[0]", "node": "1"}
	m.Invariants = []Invariant{{Name: "x"}}
	sc.Model = &m
	sc.Clusters[0].State = map[string]any{"leeder": "db-1"}
	sc.Expect = []Expectation{State("lab", "cluster.")}
	err := sc.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{
		`model.flavor: "other" is not the bundle's flavor acmedb`,
		"model.hooks.nope: no hook nope in the bundles",
		"model.hooks.drain[0].when: ",
		`model.hooks.drain[0].answer: "MAYBE" is not OK`,
		"model.hooks.drain[0].set.node.cordoned: the model's state declares no node.cordoned",
		"model.hooks.drain[0].set.nodes.x: sets cluster.<field>, node.<field>",
		"model.events.explode: no event explode a model reacts to",
		"model.events.boot[0].set.target.drained: sets cluster.<field>, node.<field>",
		"model.let.lead: ",
		"model.let.node: node is a variable of the model already",
		"model.invariants[0]: takes a name and always or sometimes",
		"clusters[0].state.leeder: the model's state declares no leeder",
		"expect[0].state.expr: ",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "model.hooks.quorum") {
		t.Errorf("a hook's rule may set target.<field>:\n%v", err)
	}
	sc = lab(t)
	sc.Clusters[0].State = map[string]any{"leader": "db-1"}
	sc.Expect = []Expectation{State("lab", "true")}
	if err := sc.Validate(); err == nil || !strings.Contains(err.Error(), "clusters[0].state: state needs a model") || !strings.Contains(err.Error(), "expect[0].state: a state expectation needs a model") {
		t.Errorf("state without a model: %v", err)
	}
}
