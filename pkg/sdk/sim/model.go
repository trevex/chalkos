package sim

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/ext"
	"go.yaml.in/yaml/v4"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// ModelKind is a model file's kind.
const ModelKind = "Model"

// Model is a hypothesis about how a flavor's hooks behave, written once per flavor: the state it
// keeps for each cluster and node, how hooks answer and change that state, how the state reacts
// to the nodes' events, and the invariants the state keeps. Its expressions are CEL; a scenario's
// scripted answers override its hooks for the calls they match.
//
// An expression sees cluster, the cluster's state; node, the node a hook runs on or an event is
// of; target, the node a call is for; args and attempt, the call's; nodes, every node of the
// cluster; run, the cluster's run under way ({state, kind}); now, the virtual time since the
// start; and each name of Let. A node is its state and the built-ins name, up, rebooting,
// faulted, image, staged, config and trial.
type Model struct {
	APIVersion string `yaml:"apiVersion,omitempty" json:"apiVersion,omitempty"`
	Kind       string `yaml:"kind,omitempty" json:"kind,omitempty"`
	Flavor     string `yaml:"flavor" json:"flavor"`
	// State declares the cluster's and each node's state with its defaults; a scenario's clusters
	// and nodes set other values.
	State ModelState `yaml:"state,omitempty" json:"state,omitzero"`
	// Hooks are each hook's rules, tried in order: the first whose When holds answers. A hook
	// without a rule that holds answers as without a model.
	Hooks map[string][]HookRule `yaml:"hooks,omitempty" json:"hooks,omitempty"`
	// Events are the reactions to the nodes' events by kind, as "reboot" or "boot": each whose
	// When holds sets state, After its delay.
	Events map[string][]Reaction `yaml:"events,omitempty" json:"events,omitempty"`
	// Let names expressions the others use. One may not use another.
	Let map[string]string `yaml:"let,omitempty" json:"let,omitempty"`
	// Invariants are checked after every event.
	Invariants []Invariant `yaml:"invariants,omitempty" json:"invariants,omitempty"`
	// HoldState is whether the run holds node, as `node.drained`: once every run ended, a node it
	// holds must be named in a run's record.
	HoldState string `yaml:"holdState,omitempty" json:"holdState,omitempty"`
}

// ModelState is the state a model declares, with its defaults.
type ModelState struct {
	Cluster map[string]any `yaml:"cluster,omitempty" json:"cluster,omitempty"`
	Node    map[string]any `yaml:"node,omitempty" json:"node,omitempty"`
}

// HookRule answers a call when When holds, or always without When: Answer, "OK" when empty, in
// a scripted answer's words, followed by Message's value; Facts gives the facts of a hook that
// answers facts; Set changes state, by "cluster.<field>", "node.<field>" or "target.<field>".
type HookRule struct {
	When    string            `yaml:"when,omitempty" json:"when,omitempty"`
	Answer  string            `yaml:"answer,omitempty" json:"answer,omitempty"`
	Message string            `yaml:"message,omitempty" json:"message,omitempty"`
	Facts   string            `yaml:"facts,omitempty" json:"facts,omitempty"`
	Set     map[string]string `yaml:"set,omitempty" json:"set,omitempty"`
}

// Reaction sets state, by "cluster.<field>" or "node.<field>", After the event when When holds
// then.
type Reaction struct {
	After time.Duration     `yaml:"after,omitempty" json:"after,omitempty"`
	When  string            `yaml:"when,omitempty" json:"when,omitempty"`
	Set   map[string]string `yaml:"set,omitempty" json:"set,omitempty"`
}

// Invariant is a property of the state: Always must hold after every event; Sometimes is one an
// exploration wants to see hold at least once.
type Invariant struct {
	Name      string `yaml:"name" json:"name"`
	Always    string `yaml:"always,omitempty" json:"always,omitempty"`
	Sometimes string `yaml:"sometimes,omitempty" json:"sometimes,omitempty"`
}

// LoadModel reads the model file at path, YAML or JSON, strictly, as Load reads a scenario.
func LoadModel(path string) (*Model, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Model
	if err := yaml.Load(data, &m, yaml.WithKnownFields(), yaml.WithUniqueKeys(), yaml.WithSingleDocument()); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if m.APIVersion != APIVersion || m.Kind != ModelKind {
		return nil, fmt.Errorf("%s: apiVersion and kind are %s, %s, not %s, %s", path, m.APIVersion, m.Kind, APIVersion, ModelKind)
	}
	return &m, nil
}

// MustLoadModel is LoadModel that fails t on an error.
func MustLoadModel(t testing.TB, path string) *Model {
	t.Helper()
	m, err := LoadModel(path)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The variables of a model's expressions.
var modelVars = []string{"cluster", "node", "target", "args", "attempt", "nodes", "run", "now"}

// compiled is a model with its expressions compiled.
type compiled struct {
	m     *Model
	lets  map[string]cel.Program
	progs map[string]cel.Program
	// state is the environment of a state expectation: cluster, nodes and now.
	state *cel.Env
}

// compile compiles the model's expressions against the hooks the scenario's bundles have, and
// gives each error with its field's path; the compiled model is given with the errors too, for
// the scenario's state expectations to compile against.
func (m *Model) compile(hooks map[string]bool, flavor string) (*compiled, error) {
	var e errs
	if m.Flavor != flavor {
		e.add("model.flavor", "%q is not the bundle's flavor %s", m.Flavor, flavor)
	}
	opts := []cel.EnvOption{ext.Strings(), ext.Lists()}
	for _, v := range modelVars {
		t := cel.DynType
		switch v {
		case "attempt":
			t = cel.IntType
		case "now":
			t = cel.DurationType
		}
		opts = append(opts, cel.Variable(v, t))
	}
	base, err := cel.NewEnv(opts...)
	if err != nil {
		return nil, err
	}
	c := &compiled{m: m, lets: map[string]cel.Program{}, progs: map[string]cel.Program{}}
	if c.state, err = cel.NewEnv(ext.Strings(), ext.Lists(), cel.Variable("cluster", cel.DynType), cel.Variable("nodes", cel.DynType), cel.Variable("now", cel.DurationType)); err != nil {
		return nil, err
	}
	env := base
	for _, name := range slices.Sorted(maps.Keys(m.Let)) {
		if slices.Contains(modelVars, name) {
			e.add("model.let."+name, "%s is a variable of the model already", name)
		}
		if env, err = env.Extend(cel.Variable(name, cel.DynType)); err != nil {
			return nil, err
		}
	}
	compile := func(env *cel.Env, path, expr string) {
		if expr == "" {
			return
		}
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			e.add(path, "%v", iss.Err())
			return
		}
		p, err := env.Program(ast)
		if err != nil {
			e.add(path, "%v", err)
			return
		}
		c.progs[path] = p
	}
	for name, expr := range m.Let {
		// A let sees the variables, not the other lets.
		compile(base, "model.let."+name, expr)
		c.lets[name] = c.progs["model.let."+name]
	}
	set := func(path string, s map[string]string, target bool) {
		for key, expr := range s {
			scope, field, _ := strings.Cut(key, ".")
			var declared map[string]any
			switch {
			case scope == "cluster":
				declared = m.State.Cluster
			case scope == "node" || scope == "target" && target:
				declared = m.State.Node
			default:
				e.add(path+".set."+key, "sets cluster.<field>, node.<field> or, in a hook's rule, target.<field>")
				continue
			}
			if _, ok := declared[field]; !ok {
				e.add(path+".set."+key, "the model's state declares no %s.%s", strings.Replace(scope, "target", "node", 1), field)
			}
			compile(env, path+".set."+key, expr)
		}
	}
	for hook, rules := range m.Hooks {
		if !hooks[hook] {
			e.add("model.hooks."+hook, "no hook %s in the bundles", hook)
		}
		for i, r := range rules {
			path := fmt.Sprintf("model.hooks.%s[%d]", hook, i)
			compile(env, path+".when", r.When)
			compile(env, path+".message", r.Message)
			compile(env, path+".facts", r.Facts)
			if word, _, _ := strings.Cut(r.Answer, " "); r.Answer != "" && !slices.Contains(results, word) {
				e.add(path+".answer", "%q is not %s", r.Answer, strings.Join(results, ", "))
			}
			set(path, r.Set, true)
		}
	}
	for kind, reactions := range m.Events {
		if !slices.Contains(nodeKinds, simnode.Kind(kind)) || kind == string(simnode.KindPull) || kind == string(simnode.KindHang) {
			e.add("model.events."+kind, "no event %s a model reacts to", kind)
		}
		for i, r := range reactions {
			path := fmt.Sprintf("model.events.%s[%d]", kind, i)
			compile(env, path+".when", r.When)
			set(path, r.Set, false)
		}
	}
	compile(env, "model.holdState", m.HoldState)
	for i, inv := range m.Invariants {
		path := fmt.Sprintf("model.invariants[%d]", i)
		if inv.Name == "" || (inv.Always == "") == (inv.Sometimes == "") {
			e.add(path, "takes a name and always or sometimes")
		}
		compile(env, path+".always", inv.Always)
		compile(env, path+".sometimes", inv.Sometimes)
	}
	return c, errors.Join(e...)
}

// eval evaluates the program of path with vars and the lets.
func (c *compiled) eval(path string, vars map[string]any) (ref.Val, error) {
	for name, p := range c.lets {
		v, _, err := p.Eval(vars)
		if err != nil {
			return nil, fmt.Errorf("model.let.%s: %w", name, err)
		}
		vars[name] = v
	}
	v, _, err := c.progs[path].Eval(vars)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

// holds evaluates the condition of path, true without one.
func (c *compiled) holds(path string, vars map[string]any) (bool, error) {
	if _, ok := c.progs[path]; !ok {
		return true, nil
	}
	v, err := c.eval(path, vars)
	if err != nil {
		return false, err
	}
	b, ok := v.(types.Bool)
	if !ok {
		return false, fmt.Errorf("%s is %s, not a bool", path, v.Type())
	}
	return bool(b), nil
}

// native is v as a Go value of JSON's kinds.
func native(v ref.Val) (any, error) {
	if v.Type() == types.DurationType {
		return v.Value(), nil
	}
	pb, err := v.ConvertToNative(reflect.TypeFor[*structpb.Value]())
	if err != nil {
		return nil, err
	}
	return pb.(*structpb.Value).AsInterface(), nil
}
