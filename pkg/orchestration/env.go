package orchestration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/chalkos-dev/chalkos/pkg/rules"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// Place is where an expression of a descriptor sits, which decides the variables it sees.
type Place int

const (
	PlaceRoles       Place = iota // roles: node, flags
	PlaceChanges                  // changes: node (no status), running, desired, change, flags
	PlaceOrder                    // order.select, order.when: node, role, target, change, cluster, flags
	PlaceStep                     // a step's when, args, on.anyOf/each, disruptive: node, role, target, change, cluster, flags
	PlaceHealth                   // health.expect: facts, cluster, flags
	PlaceExpect                   // expectDegraded.when: facts, target, cluster, flags
	PlaceConstraint               // constraints: cluster (with after), change, flags
	PlaceConsistency              // consistency: cluster, flags
	PlaceStage                    // a plan stage's select: node, role, cluster, stage, flags
	PlaceStageRule                // a plan stage's requires and done: cluster, stage, flags
	PlaceStatus                   // status.columns: node, role
	PlaceNodeHealth               // a node health hook's args: node and target, the booting node's name alone
	// An operation's steps: args, steps, materials, config, cluster, endpoints, flags.
	PlaceOperation
	// An operation's on.anyOf and on.each: those of PlaceOperation, node and role.
	PlaceOperationNode
	// A rotation's each and its steps' and finish guards' on, when and args: node, role, target,
	// cluster, rotation (target, phase, materials, switched, refreshed).
	PlaceRotation
	PlaceRotationFinish // a rotation's finishAfter: cluster, rotation
	PlaceBootstrap      // bootstrap's select, its actions' on, when and args, clusterId: node, role, target, cluster, steps
	PlaceJoined         // join's joined and countsForQuorum, bootstrap's clusterIdOf: node, role
	PlaceRevoke         // the revoke phase's actions' on, when and args: node, role, entry, cluster
	PlaceEndpoints      // join's endpoints: cluster
)

// The cost of evaluating one expression is bounded at evalCostLimit, a hundredfold of what the
// check allows for MaxNodes nodes.
const evalCostLimit = 10_000_000

// The names of the descriptor's object types.
const (
	typeNode        = "chalkos.orchestration.Node"
	typeRunningNode = "chalkos.orchestration.RunningNode"
	typeClusterNode = "chalkos.orchestration.ClusterNode"
	typeAfterNode   = "chalkos.orchestration.AfterNode"
	typeConfig      = "chalkos.orchestration.Config"
	typeState       = "chalkos.orchestration.State"
	typeAfter       = "chalkos.orchestration.After"
	typeStatus      = "chalkos.orchestration.Status"
	typeMaterials   = "chalkos.orchestration.Materials"
	typeChange      = "chalkos.orchestration.Change"
	typeChanges     = "chalkos.orchestration.Changes"
	typeCluster     = "chalkos.orchestration.Cluster"
	typeAfterClust  = "chalkos.orchestration.AfterCluster"
	typeFacts       = "chalkos.orchestration.Facts"
	typeFlags       = "chalkos.orchestration.Flags"
	typeStage       = "chalkos.orchestration.Stage"
	typeBootingNode = "chalkos.orchestration.BootingNode"
	typeRotation    = "chalkos.orchestration.Rotation"
	typeEntry       = "chalkos.orchestration.Entry"
)

// envs are the environments of a bundle's places, which share their types.
type envs struct {
	provider *provider
	vars     map[string]*types.Type
	// clashes are the facts two health hooks give: "a and b both give facts.leader".
	clashes []string
	byPlace map[Place]*cel.Env
	// args are each operation's args type, and byOp the environments of its places.
	args map[string]*types.Type
	byOp map[placeKey]*cel.Env
}

// placeVars are the variables each place sees; the type of change and cluster differ by place.
var placeVars = map[Place][]string{
	PlaceRoles:          {"node", "flags"},
	PlaceChanges:        {"node:running", "running", "desired", "change", "flags"},
	PlaceOrder:          {"node", "role", "target", "change", "cluster", "flags"},
	PlaceStep:           {"node", "role", "target", "change", "cluster", "flags"},
	PlaceHealth:         {"facts", "cluster", "flags"},
	PlaceExpect:         {"facts", "target", "cluster", "flags"},
	PlaceConstraint:     {"cluster:after", "change", "flags"},
	PlaceConsistency:    {"cluster", "flags"},
	PlaceStage:          {"node", "role", "cluster", "stage", "flags"},
	PlaceStageRule:      {"cluster", "stage", "flags"},
	PlaceStatus:         {"node", "role"},
	PlaceNodeHealth:     {"node:booting", "target:booting"},
	PlaceOperation:      {"steps", "materials", "config:operation", "cluster:operation", "endpoints", "flags"},
	PlaceOperationNode:  {"node:declared", "role", "steps", "materials", "config:operation", "cluster:operation", "endpoints", "flags"},
	PlaceRotation:       {"node", "role", "target", "cluster", "rotation"},
	PlaceRotationFinish: {"cluster", "rotation"},
	PlaceBootstrap:      {"node", "role", "target", "cluster", "steps"},
	PlaceJoined:         {"node", "role"},
	PlaceRevoke:         {"node", "role", "entry", "cluster"},
	PlaceEndpoints:      {"cluster"},
}

// Env is the environment the expressions of place are checked and evaluated in, typed from the
// bundle's facts and health hooks' schemas and its descriptor's changes and flags.
func Env(b *Bundle, place Place) (*cel.Env, error) {
	e, err := newEnvs(b)
	if err != nil {
		return nil, err
	}
	return e.env(place)
}

func newEnvs(b *Bundle) (*envs, error) {
	d := b.Descriptor
	if d == nil {
		d = &Descriptor{}
	}
	st, err := rules.NewSchemaTypes("chalkos.orchestration")
	if err != nil {
		return nil, err
	}
	p := &provider{SchemaTypes: st, objects: map[string]map[string]*types.Type{}}
	obj := func(name string, fields map[string]*types.Type) *types.Type {
		p.objects[name] = fields
		return types.NewObjectType(name)
	}
	facts := types.DynType
	if d.Facts != nil {
		if s, err := factsSchema(b, d.Facts.Hook); err != nil {
			return nil, err
		} else if s != nil {
			facts = st.Of(s, []string{"status", d.Flavor})
		}
	}
	config := obj(typeConfig, map[string]*types.Type{"version": types.StringType, "documents": types.NewListType(types.DynType)})
	state := obj(typeState, map[string]*types.Type{"image": types.DynType, "config": config})
	status := obj(typeStatus, map[string]*types.Type{d.Flavor: facts})
	role := types.NewMapType(types.StringType, types.BoolType)
	changeFields := map[string]*types.Type{}
	for name := range d.Changes {
		changeFields[name] = types.DynType
	}
	change := obj(typeChange, map[string]*types.Type{
		"image":     types.BoolType,
		"documents": types.NewListType(types.DynType),
		d.Flavor:    obj(typeChanges, changeFields),
	})
	after := obj(typeAfter, map[string]*types.Type{"image": types.DynType, "config": config, "change": change})
	nodeFields := map[string]*types.Type{"name": types.StringType, "image": types.DynType, "config": config, "desired": state}
	running := obj(typeRunningNode, maps.Clone(nodeFields))
	nodeFields["status"] = status
	nodeFields["materials"] = obj(typeMaterials, map[string]*types.Type{
		"cluster": types.StringType, "storeVersion": types.IntType,
		"materials": types.NewMapType(types.StringType, types.NewMapType(types.StringType, types.DynType)),
	})
	node := obj(typeNode, maps.Clone(nodeFields))
	nodeFields["role"] = role
	clusterNode := obj(typeClusterNode, maps.Clone(nodeFields))
	nodeFields["after"] = after
	afterNode := obj(typeAfterNode, nodeFields)
	cluster := obj(typeCluster, map[string]*types.Type{"name": types.StringType, "nodes": types.NewListType(clusterNode)})
	afterCluster := obj(typeAfterClust, map[string]*types.Type{"name": types.StringType, "nodes": types.NewListType(afterNode)})
	flagFields := map[string]*types.Type{}
	for name, f := range d.Flags {
		flagFields[name] = flagType(f.Type)
	}
	e := &envs{provider: p, byPlace: map[Place]*cel.Env{}, args: map[string]*types.Type{}, byOp: map[placeKey]*cel.Env{}}
	factsType, err := e.healthFacts(b, d, st, obj)
	if err != nil {
		return nil, err
	}
	// chalkd knows no more of the node it boots when it runs the node health hooks.
	booting := obj(typeBootingNode, map[string]*types.Type{"name": types.StringType})
	e.vars = map[string]*types.Type{
		"node":           node,
		"node:booting":   booting,
		"target:booting": booting,
		"node:running":   running,
		"target":         node,
		"running":        state,
		"desired":        state,
		"role":           role,
		"change":         change,
		"cluster":        cluster,
		"cluster:after":  afterCluster,
		"facts":          factsType,
		"flags":          obj(typeFlags, flagFields),
		"stage":          obj(typeStage, map[string]*types.Type{"name": types.StringType, "versions": types.NewMapType(types.StringType, types.DynType)}),
		// An operation's node is known by its desired documents alone, its status empty.
		"node:declared": node,
		"entry": obj(typeEntry, map[string]*types.Type{
			"name": types.StringType, "issuedBefore": types.TimestampType, "retired": types.BoolType,
		}),
		"rotation": obj(typeRotation, map[string]*types.Type{
			"target": types.StringType, "phase": types.StringType, "materials": types.NewListType(types.StringType),
			"switched": types.TimestampType, "refreshed": types.TimestampType,
		}),
	}
	e.operationVars(obj)
	return e, nil
}

// healthFacts is the type of facts: an object of the top-level facts of the health.cluster
// hooks, or dyn without one.
func (e *envs) healthFacts(b *Bundle, d *Descriptor, st *rules.SchemaTypes, obj func(string, map[string]*types.Type) *types.Type) (*types.Type, error) {
	if d.Health == nil || len(d.Health.Cluster) == 0 {
		return types.DynType, nil
	}
	fields := map[string]*types.Type{}
	from := map[string]string{}
	for _, step := range d.Health.Cluster {
		s, err := factsSchema(b, step.Hook)
		if err != nil {
			return nil, err
		}
		if s == nil {
			continue
		}
		s = schema.Resolve(s)
		for _, prop := range slices.Sorted(maps.Keys(s.Properties)) {
			if other, ok := from[prop]; ok && other != step.Hook {
				e.clashes = append(e.clashes, fmt.Sprintf("hooks %s and %s both give facts.%s", other, step.Hook, prop))
				continue
			}
			from[prop] = step.Hook
			fields[prop] = st.Of(s.Properties[prop], []string{"facts", prop})
		}
	}
	return obj(typeFacts, fields), nil
}

// factsSchema is the compiled facts schema of the hook name, nil for a hook the table lacks.
func factsSchema(b *Bundle, name string) (*jsonschema.Schema, error) {
	_, s, ok := b.Hooks.Hook(name)
	if !ok {
		return nil, nil
	}
	return compileSchema(s.Facts)
}

// compileSchema compiles a hook's JSON Schema for typing: a value that may be null is typed as
// its other type, as CEL has no nullable lists or maps.
func compileSchema(s *structpb.Struct) (*jsonschema.Schema, error) {
	if s == nil {
		return nil, nil
	}
	data, err := s.MarshalJSON()
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("facts.json", withoutNull(doc)); err != nil {
		return nil, err
	}
	return c.Compile("facts.json")
}

// withoutNull is a JSON Schema with "type": ["T", "null"] as "type": "T".
func withoutNull(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[k] = withoutNull(e)
		}
		if t, ok := v["type"].([]any); ok {
			kept := slices.DeleteFunc(slices.Clone(t), func(e any) bool { return e == "null" })
			if len(kept) == 1 {
				out["type"] = kept[0]
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = withoutNull(e)
		}
		return out
	}
	return v
}

func flagType(t string) *types.Type {
	switch t {
	case "bool":
		return types.BoolType
	case "int":
		return types.IntType
	case "string":
		return types.StringType
	}
	return types.DynType
}

// envOf is the environment of place, of the operation op for an operation's place.
func (e *envs) envOf(b *Bundle, place Place, op string) (*cel.Env, error) {
	if op != "" {
		return e.opEnv(b, place, op)
	}
	return e.env(place)
}

func (e *envs) env(place Place) (*cel.Env, error) {
	if env, ok := e.byPlace[place]; ok {
		return env, nil
	}
	names, ok := placeVars[place]
	if !ok || place == PlaceOperation || place == PlaceOperationNode {
		return nil, fmt.Errorf("no place %d", place)
	}
	opts := append(rules.BaseEnvOptions(), library(), cel.CustomTypeProvider(e.provider))
	for _, v := range names {
		name, _, _ := strings.Cut(v, ":")
		opts = append(opts, cel.Variable(name, e.vars[v]))
	}
	env, err := cel.NewCustomEnv(opts...)
	if err != nil {
		return nil, err
	}
	e.byPlace[place] = env
	return env, nil
}

// provider declares the descriptor's object types beside the schema types. As with rules' types,
// values stay JSON maps, which evaluation selects from by key.
type provider struct {
	*rules.SchemaTypes
	objects map[string]map[string]*types.Type
}

func (p *provider) FindStructType(name string) (*types.Type, bool) {
	if _, ok := p.objects[name]; ok || name == versionType.TypeName() {
		return types.NewTypeTypeWithParam(types.NewObjectType(name)), true
	}
	return p.SchemaTypes.FindStructType(name)
}

func (p *provider) FindStructFieldNames(name string) ([]string, bool) {
	if fields, ok := p.fields(name); ok {
		return slices.Sorted(maps.Keys(fields)), true
	}
	return p.SchemaTypes.FindStructFieldNames(name)
}

func (p *provider) FindStructFieldType(name, field string) (*types.FieldType, bool) {
	if fields, ok := p.fields(name); ok {
		t, ok := fields[field]
		if !ok {
			return nil, false
		}
		return &types.FieldType{Type: t}, true
	}
	return p.SchemaTypes.FindStructFieldType(name, field)
}

func (p *provider) fields(name string) (map[string]*types.Type, bool) {
	if name == versionType.TypeName() {
		return versionFields, true
	}
	f, ok := p.objects[name]
	return f, ok
}

// Program is an expression compiled in its place.
type Program struct {
	Place Place
	Expr  string
	prg   cel.Program
	// reads are the configs whose documents the expression reads; out the type it gives.
	reads configReads
	out   *types.Type
	// names are the variables the expression names, the only ones an evaluation converts.
	names map[string]bool
}

type programKey struct {
	place    Place
	op, expr string
}

// Compiled are a bundle's expressions, compiled once.
type Compiled struct {
	Bundle *Bundle
	// ChangeOrder are the descriptor's changes in the order they are evaluated: each after the
	// changes it reads.
	ChangeOrder []string
	// ReadsConfig is set when an expression reads the documents of a node's running config, which
	// only the admin role may read of a node, and ReadsDesiredConfig when one reads those of its
	// desired config, which a cluster known without its documents takes from the running one.
	ReadsConfig, ReadsDesiredConfig bool
	envs                            *envs
	byKey                           map[programKey]*Program
}

// Compile compiles every expression of the bundle's descriptor in its place. An expression that
// does not compile is the check derivation's to refuse; Compile returns its first error.
func Compile(b *Bundle) (*Compiled, error) {
	e, err := newEnvs(b)
	if err != nil {
		return nil, err
	}
	c := &Compiled{Bundle: b, envs: e, byKey: map[programKey]*Program{}}
	for _, x := range expressionsOf(b.Descriptor) {
		p, err := c.program(x.place, x.op, x.expr)
		if err != nil {
			return nil, fmt.Errorf("chalkos.orchestration.%s: %w", x.path, err)
		}
		// An operation's node is its declared one, which no run reads of the node.
		if x.op == "" {
			c.ReadsConfig = c.ReadsConfig || p.reads.running
			c.ReadsDesiredConfig = c.ReadsDesiredConfig || p.reads.desired
		}
	}
	// A bundle of a hook table alone has no descriptor to order the changes of.
	if b.Descriptor == nil {
		return c, nil
	}
	if c.ChangeOrder, err = changeOrder(b.Descriptor); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Compiled) program(place Place, op, expr string) (*Program, error) {
	key := programKey{place, op, expr}
	if p, ok := c.byKey[key]; ok {
		return p, nil
	}
	if expr == "" {
		return nil, errEmpty
	}
	env, err := c.envs.envOf(c.Bundle, place, op)
	if err != nil {
		return nil, err
	}
	checked, iss := env.Compile(expr)
	if iss.Err() != nil {
		return nil, iss.Err()
	}
	prg, err := env.Program(checked, cel.CostLimit(evalCostLimit))
	if err != nil {
		return nil, err
	}
	p := &Program{Place: place, Expr: expr, prg: prg, reads: configReadsOf(checked.NativeRep()), out: checked.OutputType(), names: namesOf(checked.NativeRep())}
	c.byKey[key] = p
	return p, nil
}

// Eval evaluates the expression expr of place with vars, JSON-like values (map[string]any,
// []any, string, bool, float64, int64), and returns its value as such a value. An expression the
// descriptor does not hold is compiled on first use.
func (c *Compiled) Eval(place Place, expr string, vars map[string]any) (any, error) {
	return c.EvalOp(place, "", expr, vars)
}

// EvalOp is Eval of an expression of the operation op, PlaceOperation or PlaceOperationNode.
func (c *Compiled) EvalOp(place Place, op, expr string, vars map[string]any) (any, error) {
	out, err := c.eval(place, op, expr, vars)
	if err != nil {
		return nil, err
	}
	return native(out)
}

// Duration is Eval of an expression that gives a duration, such as a rotation's finishAfter.
func (c *Compiled) Duration(place Place, expr string, vars map[string]any) (time.Duration, error) {
	out, err := c.eval(place, "", expr, vars)
	if err != nil {
		return 0, err
	}
	d, ok := out.(types.Duration)
	if !ok {
		return 0, fmt.Errorf("%s gives %s, not a duration", expr, out.Type().TypeName())
	}
	return d.Duration, nil
}

func (c *Compiled) eval(place Place, op, expr string, vars map[string]any) (ref.Val, error) {
	p, err := c.program(place, op, expr)
	if err != nil {
		return nil, err
	}
	// Only the variables the expression names are converted: a step's "on" that does not read
	// the cluster does not copy every node of it.
	in := make(map[string]any, len(p.names))
	for k, v := range vars {
		if p.names[k] {
			in[k] = schema.MapJSON(v, celLeaf)
		}
	}
	out, _, err := p.prg.Eval(in)
	return out, err
}

// Bool is Eval of an expression that gives a bool.
func (c *Compiled) Bool(place Place, expr string, vars map[string]any) (bool, error) {
	return c.BoolOp(place, "", expr, vars)
}

// BoolOp is EvalOp of an expression that gives a bool.
func (c *Compiled) BoolOp(place Place, op, expr string, vars map[string]any) (bool, error) {
	v, err := c.EvalOp(place, op, expr, vars)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s gives %T, not a bool", expr, v)
	}
	return b, nil
}

// celLeaf reads a whole number as an int, as CEL compares ints with ints.
func celLeaf(v any) any {
	switch v := v.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		f, _ := v.Float64()
		return f
	case float64:
		if v == float64(int64(v)) {
			return int64(v)
		}
	case int:
		return int64(v)
	}
	return v
}

// native is a CEL value as a JSON-like value; a version is its string.
func native(v ref.Val) (any, error) {
	switch v := v.(type) {
	case version:
		return v.String(), nil
	case types.Bool:
		return bool(v), nil
	case types.Int:
		return int64(v), nil
	case types.Uint:
		return uint64(v), nil
	case types.Double:
		return float64(v), nil
	case types.String:
		return string(v), nil
	case types.Null:
		return nil, nil
	case traits.Mapper:
		out := map[string]any{}
		for it := v.Iterator(); it.HasNext() == types.True; {
			k := it.Next()
			key, ok := k.(types.String)
			if !ok {
				return nil, fmt.Errorf("a map key of type %s", k.Type().TypeName())
			}
			e, err := native(v.Get(k))
			if err != nil {
				return nil, err
			}
			out[string(key)] = e
		}
		return out, nil
	case traits.Lister:
		var out []any
		for it := v.Iterator(); it.HasNext() == types.True; {
			e, err := native(it.Next())
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, nil
	}
	return nil, errors.New("a value of type " + v.Type().TypeName() + " has no JSON form")
}

// expression is an expression of a descriptor: where it is, as an option path below
// chalkos.orchestration, its place, and the type it must give, any with nil. An argument's
// names its step's hook and the argument. Expr is empty for a required expression left empty.
type expression struct {
	path, expr string
	place      Place
	want       *types.Type
	hook, arg  string
	// op is the operation of an operation's expression, and earlier and later the steps before
	// its step and from it on.
	op             string
	earlier, later []string
}

// errEmpty is the problem of a required expression left empty.
var errEmpty = errors.New("the expression is empty")

// expressionsOf lists the descriptor's expressions in the order of their paths: the optional
// ones given, and every required one.
func expressionsOf(d *Descriptor) []expression {
	if d == nil {
		return nil
	}
	var xs []expression
	need := func(path, expr string, place Place, want *types.Type) {
		xs = append(xs, expression{path: path, expr: expr, place: place, want: want})
	}
	add := func(path, expr string, place Place, want *types.Type) {
		if expr != "" {
			need(path, expr, place, want)
		}
	}
	step := func(at string, s Step, place Place) {
		add(at+".on.anyOf", s.On.AnyOf, place, types.BoolType)
		add(at+".on.each", s.On.Each, place, types.BoolType)
		add(at+".when", s.When, place, types.BoolType)
		for _, name := range slices.Sorted(maps.Keys(s.Args)) {
			xs = append(xs, expression{path: at + ".args." + name, expr: s.Args[name], place: place, hook: s.Hook, arg: name})
		}
		if s.Disruptive != nil {
			need(at+".disruptive.when", s.Disruptive.When, place, types.BoolType)
			need(at+".disruptive.reason", s.Disruptive.Reason, place, types.StringType)
		}
	}
	steps := func(path string, steps []Step) {
		for i, s := range steps {
			step(fmt.Sprintf("%s[%d]", path, i), s, PlaceStep)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.Roles)) {
		need("roles."+name, d.Roles[name], PlaceRoles, types.BoolType)
	}
	for _, name := range slices.Sorted(maps.Keys(d.Changes)) {
		need("changes."+name, d.Changes[name], PlaceChanges, nil)
	}
	for i, w := range d.Order {
		need(fmt.Sprintf("order[%d].select", i), w.Select, PlaceOrder, types.BoolType)
		add(fmt.Sprintf("order[%d].when", i), w.When, PlaceOrder, types.BoolType)
	}
	if h := d.Health; h != nil {
		// A node health hook takes its arguments alone, which the check refuses otherwise.
		for i, s := range h.Node {
			for _, name := range slices.Sorted(maps.Keys(s.Args)) {
				xs = append(xs, expression{path: fmt.Sprintf("health.node[%d].args.%s", i, name), expr: s.Args[name], place: PlaceNodeHealth, hook: s.Hook, arg: name})
			}
		}
		steps("health.cluster", h.Cluster)
		add("health.expect", h.Expect, PlaceHealth, types.BoolType)
	}
	for _, name := range slices.Sorted(maps.Keys(d.Phases)) {
		p := d.Phases[name]
		steps("phases."+name+".gates", p.Gates)
		if name == "revoke" {
			for i, st := range p.Actions {
				step(fmt.Sprintf("phases.revoke.actions[%d]", i), st, PlaceRevoke)
			}
		} else {
			steps("phases."+name+".actions", p.Actions)
		}
		if p.ExpectDegraded != nil {
			need("phases."+name+".expectDegraded.when", p.ExpectDegraded.When, PlaceExpect, types.BoolType)
		}
	}
	rule := func(path string, rs []Rule, place Place) {
		for i, r := range rs {
			need(fmt.Sprintf("%s[%d].rule", path, i), r.Rule, place, types.BoolType)
			need(fmt.Sprintf("%s[%d].message", path, i), r.Message, place, types.StringType)
		}
	}
	rule("constraints", d.Constraints, PlaceConstraint)
	rule("consistency", d.Consistency, PlaceConsistency)
	for i, c := range d.Status.Columns {
		need(fmt.Sprintf("status.columns[%d].value", i), c.Value, PlaceStatus, nil)
	}
	for _, name := range slices.Sorted(maps.Keys(d.Rotations)) {
		r, at := d.Rotations[name], "rotations."+name
		add(at+".each", r.Each, PlaceRotation, types.BoolType)
		for _, s := range r.steps() {
			step(at+"."+s.path, s.Step, PlaceRotation)
		}
		add(at+".finishAfter", r.FinishAfter, PlaceRotationFinish, types.DurationType)
	}
	if b := d.Bootstrap; b != nil {
		need("bootstrap.select", b.Select, PlaceBootstrap, types.BoolType)
		for i, st := range b.Actions {
			step(fmt.Sprintf("bootstrap.actions[%d]", i), st, PlaceBootstrap)
		}
		need("bootstrap.clusterId", b.ClusterID, PlaceBootstrap, types.StringType)
		add("bootstrap.clusterIdOf", b.ClusterIDOf, PlaceJoined, types.StringType)
	}
	if j := d.Join; j != nil {
		for i, w := range j.Order {
			need(fmt.Sprintf("join.order[%d].select", i), w.Select, PlaceOrder, types.BoolType)
			add(fmt.Sprintf("join.order[%d].when", i), w.When, PlaceOrder, types.BoolType)
		}
		need("join.joined", j.Joined, PlaceJoined, types.BoolType)
		add("join.countsForQuorum", j.CountsForQuorum, PlaceJoined, types.BoolType)
		if j.ExpectDegraded != nil {
			need("join.expectDegraded.when", j.ExpectDegraded.When, PlaceExpect, types.BoolType)
		}
		add("join.endpoints", j.Endpoints, PlaceEndpoints, types.NewListType(types.StringType))
	}
	return append(xs, operationExpressions(d)...)
}
