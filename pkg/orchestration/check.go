package orchestration

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/materials"
)

// Problem is what a check found wrong, at the option path of the place, as
// "chalkos.orchestration.phases.beforeReboot.gates[0]: …".
type Problem string

// The bound of an expression's estimated cost, for MaxNodes nodes and lists of 100 elements.
const checkCostLimit = 1_000_000

// defaultMaxNodes is the cluster size cost estimates assume without MaxNodes.
const defaultMaxNodes = 100

// listHint is the size cost estimates assume of every list but cluster.nodes.
const listHint = 100

// Check checks the bundle's descriptor against its hook table and the image's declarations of
// materials, d, nil for an image without them: hook names and effects, the arguments each step
// gives, done reasons, phases and their settings, roles, flags, changes' order, commands,
// operations and rotations, and every expression's type in its place, its cost estimated for MaxNodes nodes. A
// bundle without a descriptor checks its table alone, which Load did.
func Check(b *Bundle, decl *materials.Declarations) []Problem {
	d := b.Descriptor
	if d == nil {
		return nil
	}
	c := &checks{b: b}
	c.hooks(d)
	c.phases(d)
	for _, which := range []struct{ path, name string }{{"coordinator", d.Coordinator}, {"member", d.Member}} {
		if _, ok := d.Roles[which.name]; which.name != "" && !ok {
			c.add(which.path, "no role %s (roles: %s)", which.name, strings.Join(slices.Sorted(maps.Keys(d.Roles)), ", "))
		}
	}
	c.flags(d)
	c.changes(d)
	c.operations(d, decl)
	c.rotations(d, decl)
	c.bootstrap(d)
	c.expressions(d)
	slices.Sort(c.problems)
	return slices.Compact(c.problems)
}

// checks gathers a bundle's problems.
type checks struct {
	b        *Bundle
	problems []Problem
}

func (c *checks) add(path, format string, args ...any) {
	c.problems = append(c.problems, Problem("chalkos.orchestration."+path+": "+fmt.Sprintf(format, args...)))
}

// hook is the schema of the hook a step at path names, or nil after adding its problem.
func (c *checks) hook(path, name string) *hookv1.HookSchema {
	_, s, ok := c.b.Hooks.Hook(name)
	if !ok {
		var names []string
		if c.b.Hooks != nil {
			names = slices.Sorted(maps.Keys(c.b.Hooks.Hooks))
		}
		c.add(path, "no hook %s in chalkos.hooks (it has: %s)", name, strings.Join(names, ", "))
		return nil
	}
	return s
}

// read checks that the hook at path reads alone, as hooks of what are.
func (c *checks) read(path, name, what string) *hookv1.HookSchema {
	s := c.hook(path, name)
	if s != nil && s.Effect != hookv1.HookSchema_EFFECT_READ {
		c.add(path, "hook %s is a write hook; %s are read hooks", name, what)
	}
	return s
}

func (c *checks) hooks(d *Descriptor) {
	if d.Facts != nil {
		c.read("facts", d.Facts.Hook, "facts hooks")
	}
	if d.Plan != nil {
		c.read("plan", d.Plan.Hook, "plan hooks")
	}
	c.status(d.Status)
	if h := d.Health; h != nil {
		for name, steps := range map[string][]Step{"health.node": h.Node, "health.cluster": h.Cluster} {
			for i, s := range steps {
				at := fmt.Sprintf("%s[%d]", name, i)
				c.step(at, s, c.read(at, s.Hook, "health hooks"))
				if name == "health.node" {
					c.nodeHealth(at, s)
				}
				if name == "health.cluster" {
					c.where(at, s)
					// A run's health has no target of its own.
					if s.On.Target {
						c.add(at+".on", "a cluster health hook runs on.anyOf or on.each")
					}
				}
			}
		}
	}
}

// status checks the status hooks: read hooks that take no argument they need, whose facts are
// of the display schema, of the reader role and, for Admin, of the admin role.
func (c *checks) status(s Status) {
	if s.Admin != "" && s.Hook == "" {
		c.add("status.admin", "status.admin adds to status.hook, which is not set")
	}
	for _, h := range []struct{ path, name, role string }{{"status.hook", s.Hook, hook.RoleReader}, {"status.admin", s.Admin, hook.RoleAdmin}} {
		if h.name == "" {
			continue
		}
		schema := c.read(h.path, h.name, "status hooks")
		if schema == nil {
			continue
		}
		if !display.IsSchema(schema.GetFacts()) {
			c.add(h.path, "hook %s gives facts that are not of the display schema %s", h.name, display.APIVersion)
		}
		for _, r := range schema.GetArgs().GetFields()["required"].GetListValue().GetValues() {
			c.add(h.path, "hook %s needs the argument %q; status hooks are called without arguments", h.name, r.GetStringValue())
		}
		if e, _, _ := c.b.Hooks.Hook(h.name); e.Role != h.role {
			c.add(h.path, "hook %s takes the %s role; %s takes the %s role", h.name, e.Role, h.path, h.role)
		}
	}
}

func (c *checks) phases(d *Descriptor) {
	for _, name := range slices.Sorted(maps.Keys(d.Phases)) {
		p := d.Phases[name]
		at := "phases." + name
		if !slices.Contains(Phases, name) {
			c.add(at, "no such phase (they are: %s)", strings.Join(Phases, ", "))
		}
		if slices.Contains(actionPhases, name) && (len(p.Gates) > 0 || p.Timeout != 0 || p.OnTimeout != "" || p.ExpectDegraded != nil) {
			c.add(at, "the %s phase has actions alone", name)
		}
		switch p.OnTimeout {
		case "", "fail":
		case "pause":
			// A run pauses at a node's safe point, which the holds' phases start at, or with the node
			// held at its ready gate, once its ready gates outlast their timeout.
			if slices.Contains(Phases, name) && name != "beforeReboot" && name != "beforeDelivery" && name != "ready" {
				c.add(at+".onTimeout", "only beforeReboot, beforeDelivery and ready pause on a timeout")
			}
			if name == "ready" && p.Timeout <= 0 {
				c.add(at+".timeout", "ready pauses on a timeout it names; give its gates a positive timeout")
			}
		default:
			c.add(at+".onTimeout", "%q; it is pause or fail", p.OnTimeout)
		}
		for i, s := range p.Gates {
			g := fmt.Sprintf("%s.gates[%d]", at, i)
			c.step(g, s, c.read(g, s.Hook, "gates"))
			c.where(g, s)
			if s.Completion {
				c.add(g+".completion", "only afterReboot actions complete")
			}
		}
		for i, s := range p.Actions {
			a := fmt.Sprintf("%s.actions[%d]", at, i)
			c.step(a, s, c.hook(a, s.Hook))
			c.where(a, s)
			if s.Completion && name != "afterReboot" {
				c.add(a+".completion", "only afterReboot actions complete")
			}
			if s.Disruptive != nil {
				c.add(a+".disruptive", "only gates are disruptive")
			}
		}
	}
}

// nodeHealth refuses what a node health hook at path cannot have: chalkd calls it on the booting
// node, before the node knows its cluster, with its arguments alone.
func (c *checks) nodeHealth(path string, s Step) {
	for field, given := range map[string]bool{
		"on": !s.On.IsZero(), "when": s.When != "", "completion": s.Completion, "disruptive": s.Disruptive != nil,
		"done": len(s.Done) > 0, "maxParallel": s.MaxParallel != 0,
	} {
		if given {
			c.add(path+"."+field, "node health hooks run on the booting node; they take no %s", field)
		}
	}
}

// where refuses a step at path that names no place to run on; a node health hook alone runs on
// the booting node without one.
func (c *checks) where(path string, s Step) {
	if s.On.IsZero() {
		c.add(path+".on", "a step of hook %s runs on.target, on.anyOf or on.each", s.Hook)
	}
}

// step checks the arguments and done reasons of the step at path against its hook's schema s.
func (c *checks) step(path string, st Step, s *hookv1.HookSchema) {
	if s == nil {
		return
	}
	props := s.GetArgs().GetFields()["properties"].GetStructValue().GetFields()
	takes := slices.Sorted(maps.Keys(props))
	for _, arg := range slices.Sorted(maps.Keys(st.Args)) {
		if _, ok := props[arg]; !ok {
			c.add(path, "hook %s takes no argument %q (it takes: %s)", st.Hook, arg, strings.Join(takes, ", "))
		}
	}
	for _, r := range s.GetArgs().GetFields()["required"].GetListValue().GetValues() {
		if _, ok := st.Args[r.GetStringValue()]; !ok {
			c.add(path, "hook %s needs the argument %q", st.Hook, r.GetStringValue())
		}
	}
	for i, r := range st.Done {
		if !slices.Contains(s.Reasons, r) {
			c.add(fmt.Sprintf("%s.done[%d]", path, i), "hook %s gives no reason %s (it gives: %s)", st.Hook, r, strings.Join(s.Reasons, ", "))
		}
	}
}

// rotations checks each rotation's key against the image's declarations of materials, d, nil for
// an image without them, its steps' hooks and places, and its finish guards.
func (c *checks) rotations(desc *Descriptor, d *materials.Declarations) {
	for _, name := range slices.Sorted(maps.Keys(desc.Rotations)) {
		r, at := desc.Rotations[name], "rotations."+name
		if problem := rotationTarget(name, d); problem != "" {
			c.add(at, "%s", problem)
		}
		for _, s := range r.steps() {
			path := at + "." + s.path
			var schema *hookv1.HookSchema
			switch {
			case s.path == "before" || s.path == "gate" || strings.HasPrefix(s.path, "finishGuards."):
				schema = c.read(path, s.Hook, "a rotation's before, gate and finishGuards")
			default:
				schema = c.hook(path, s.Hook)
			}
			c.step(path, s.Step, schema)
			switch {
			case s.target && (s.On.AnyOf != "" || s.On.Each != ""):
				c.add(path+".on", "%s runs on the node in turn; it takes on.target or no on", s.path)
			case !s.target && (s.On.IsZero() || s.On.Target):
				c.add(path+".on", "%s runs on.anyOf or on.each", s.path)
			}
			if s.Completion {
				c.add(path+".completion", "only afterReboot actions complete")
			}
			if s.Disruptive != nil {
				c.add(path+".disruptive", "only a phase's gates are disruptive")
			}
		}
		for _, name := range slices.Sorted(maps.Keys(r.FinishGuards)) {
			g, path := r.FinishGuards[name], at+".finishGuards."+name
			if !identifier.MatchString(name) {
				c.add(path, "%q is no name in camel case, such as tokensCurrent", name)
			}
			if g.ExpectWithin < 0 {
				c.add(path+".expectWithin", "a duration is positive")
			}
			if g.Timeout < 0 {
				c.add(path+".timeout", "a duration is positive")
			}
			if g.RefreshOnRetry && r.Refresh == nil {
				c.add(path+".refreshOnRetry", "the rotation has no refresh to run again")
			}
		}
	}
}

// rotationTarget is what is wrong with a rotation's key: it names a material without a group or
// a group of the declarations d; empty when it does.
func rotationTarget(name string, d *materials.Declarations) string {
	var targets []string
	if d != nil {
		for _, m := range slices.Sorted(maps.Keys(d.Materials)) {
			g := d.Materials[m].Group
			switch {
			case m == name && g != "":
				return fmt.Sprintf("%s rotates with its group %s; name the entry %s", name, g, g)
			case g == "":
				targets = append(targets, m)
			case !slices.Contains(targets, g):
				targets = append(targets, g)
			}
		}
	}
	slices.Sort(targets)
	if slices.Contains(targets, name) {
		return ""
	}
	if len(targets) == 0 {
		return fmt.Sprintf("the image's secrets.json declares no materials, so it has no %s to rotate", name)
	}
	return fmt.Sprintf("no material or group %s in the image's secrets.json (it has: %s)", name, strings.Join(targets, ", "))
}

// bootstrap checks bootstrap and join: they go together, bootstrap's actions name hooks of the
// table and a place to run, and its done reasons are reasons one of them gives.
func (c *checks) bootstrap(d *Descriptor) {
	if (d.Bootstrap == nil) != (d.Join == nil) {
		c.add("bootstrap", "bootstrap and join go together: a cluster bootstrapped on one node joins the others")
	}
	b := d.Bootstrap
	if b == nil {
		return
	}
	if len(b.Actions) == 0 {
		c.add("bootstrap.actions", "bootstrap runs at least one action")
	}
	var reasons []string
	for i, st := range b.Actions {
		at := fmt.Sprintf("bootstrap.actions[%d]", i)
		s := c.hook(at, st.Hook)
		c.step(at, st, s)
		c.where(at, st)
		reasons = append(reasons, s.GetReasons()...)
	}
	for i, r := range b.Done {
		if !slices.Contains(reasons, r) {
			c.add(fmt.Sprintf("bootstrap.done[%d]", i), "no action of bootstrap gives the reason %s", r)
		}
	}
}

func (c *checks) flags(d *Descriptor) {
	for _, name := range slices.Sorted(maps.Keys(d.Flags)) {
		f := d.Flags[name]
		at := "flags." + name
		var ok bool
		switch f.Type {
		case "bool":
			_, ok = f.Default.(bool)
		case "int":
			n, isNumber := f.Default.(float64)
			ok = isNumber && n == float64(int64(n))
		case "string":
			_, ok = f.Default.(string)
		default:
			c.add(at+".type", "%s; it is bool, int or string", f.Type)
			continue
		}
		if !ok {
			c.add(at+".default", "gives %s; the flag is %s", jsonType(f.Default), f.Type)
		}
	}
}

// jsonType names the type of a decoded JSON value as CEL does.
func jsonType(v any) string {
	switch v := v.(type) {
	case bool:
		return "bool"
	case float64:
		if v == float64(int64(v)) {
			return "int"
		}
		return "double"
	case string:
		return "string"
	case nil:
		return "null"
	case []any:
		return "list"
	}
	return "map"
}

// changeReads are the changes each change reads through change.<flavor>.<name>; an expression
// that does not parse reads none.
func changeReads(d *Descriptor) (map[string][]string, error) {
	parser, err := cel.NewEnv()
	if err != nil {
		return nil, err
	}
	reads := map[string][]string{}
	for name, expr := range d.Changes {
		a, iss := parser.Parse(expr)
		if iss.Err() != nil {
			continue // the expression's own check reports it
		}
		celast.PreOrderVisit(a.NativeRep().Expr(), celast.NewExprVisitor(func(e celast.Expr) {
			if e.Kind() != celast.SelectKind {
				return
			}
			in := e.AsSelect().Operand()
			if in.Kind() != celast.SelectKind || in.AsSelect().FieldName() != d.Flavor {
				return
			}
			if root := in.AsSelect().Operand(); root.Kind() == celast.IdentKind && root.AsIdent() == "change" {
				if _, ok := d.Changes[e.AsSelect().FieldName()]; ok {
					reads[name] = append(reads[name], e.AsSelect().FieldName())
				}
			}
		}))
	}
	return reads, nil
}

// configReads says which of a node's configs expressions read the documents of: the running one,
// which only the admin role may read, or the desired one.
type configReads struct{ running, desired bool }

// configReadsOf is which configs' documents the checked expression reads: config.documents, by
// name or by literal index, of a node's running config or of its desired one, or a change's
// documents, which compare the two. A value that carries a config whole, such as a node, a list
// of nodes, a change or a config, counts as read where it leaves the expression: as its value, as
// a hook's argument is, or compared with ==, != or in. config.version comes from a node's status.
func configReadsOf(a *celast.AST) configReads {
	var reads configReads
	whole := func(e celast.Expr) {
		r := carries(a.GetType(e.ID()), e)
		reads.running, reads.desired = reads.running || r.running, reads.desired || r.desired
	}
	whole(a.Expr())
	celast.PreOrderVisit(a.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if e.Kind() == celast.CallKind {
			switch e.AsCall().FunctionName() {
			case operators.Equals, operators.NotEquals, operators.In:
				for _, arg := range e.AsCall().Args() {
					whole(arg)
				}
			}
		}
		field, in, ok := fieldOf(e)
		switch {
		case !ok || field != "documents":
		case a.GetType(in.ID()).TypeName() == typeChange:
			reads.running = true
		case a.GetType(in.ID()).TypeName() == typeConfig:
			_, of, _ := fieldOf(in)
			reads.add(desired(of))
		}
	}))
	return reads
}

// namesOf are the variables the expression names: its identifiers, a qualified one by its first
// name, and those its references resolve to. A comprehension's own variables and accumulator are
// among them, which costs nothing.
func namesOf(a *celast.AST) map[string]bool {
	names := map[string]bool{}
	add := func(name string) {
		// A global a comprehension's variable shadows keeps its leading dot: .node.name.
		first, _, _ := strings.Cut(strings.TrimPrefix(name, "."), ".")
		names[first] = true
	}
	celast.PreOrderVisit(a.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if e.Kind() == celast.IdentKind {
			add(e.AsIdent())
		}
	}))
	for _, r := range a.ReferenceMap() {
		if r.Name != "" {
			add(r.Name)
		}
	}
	return names
}

// carries is which configs a value of type t, the value of e, carries whole: a config or a state
// the desired one when e names it so, else the running one; a node, a cluster, an after or a
// change both; a list or a map those of its values.
func carries(t *types.Type, e celast.Expr) configReads {
	switch t.Kind() {
	case types.ListKind:
		return carries(t.Parameters()[0], nil)
	case types.MapKind:
		return carries(t.Parameters()[1], nil)
	case types.StructKind:
	default:
		return configReads{}
	}
	switch t.TypeName() {
	case typeConfig, typeState:
		var r configReads
		if e != nil {
			if _, of, ok := fieldOf(e); ok && t.TypeName() == typeConfig {
				e = of
			}
		}
		r.add(e != nil && desired(e))
		return r
	case typeNode, typeRunningNode, typeClusterNode, typeAfterNode, typeCluster, typeAfterClust, typeAfter, typeChange:
		return configReads{true, true}
	}
	return configReads{}
}

// add counts a read of the desired config, or else the running one.
func (r *configReads) add(desired bool) {
	if desired {
		r.desired = true
	} else {
		r.running = true
	}
}

// fieldOf is the field e reads and the expression it reads it of: a select, or an index with a
// literal key.
func fieldOf(e celast.Expr) (string, celast.Expr, bool) {
	switch e.Kind() {
	case celast.SelectKind:
		return e.AsSelect().FieldName(), e.AsSelect().Operand(), true
	case celast.CallKind:
		call := e.AsCall()
		if call.FunctionName() != operators.Index || len(call.Args()) != 2 || call.Args()[1].Kind() != celast.LiteralKind {
			return "", nil, false
		}
		key, _ := call.Args()[1].AsLiteral().Value().(string)
		return key, call.Args()[0], true
	}
	return "", nil, false
}

// desired reports whether e names a node's desired image and config: node.desired, or desired
// in changes.
func desired(e celast.Expr) bool { return named(e, "desired") }

// named reports whether e is the variable called name, or a field of that name, by select or by
// literal index.
func named(e celast.Expr, name string) bool {
	if e == nil {
		return false
	}
	if e.Kind() == celast.IdentKind {
		return e.AsIdent() == name
	}
	field, _, ok := fieldOf(e)
	return ok && field == name
}

// changeOrder are the descriptor's changes in the order they are evaluated: each after the
// changes it reads, else by name. Changes that read each other, which the check refuses, come last.
func changeOrder(d *Descriptor) ([]string, error) {
	reads, err := changeReads(d)
	if err != nil {
		return nil, err
	}
	var order []string
	state := map[string]int{} // 1 while visited, 2 once ordered
	var visit func(name string) bool
	visit = func(name string) bool {
		switch state[name] {
		case 1:
			return false
		case 2:
			return true
		}
		state[name] = 1
		for _, read := range slices.Sorted(slices.Values(reads[name])) {
			if !visit(read) {
				return false
			}
		}
		state[name] = 2
		order = append(order, name)
		return true
	}
	var cyclic []string
	for _, name := range slices.Sorted(maps.Keys(d.Changes)) {
		if !visit(name) {
			cyclic = append(cyclic, name)
		}
	}
	for _, name := range cyclic {
		if state[name] != 2 {
			state[name] = 2
			order = append(order, name)
		}
	}
	return order, nil
}

// changes refuses changes that read each other through change.<flavor>.<name>.
func (c *checks) changes(d *Descriptor) {
	reads, err := changeReads(d)
	if err != nil {
		c.add("changes", "%v", err)
		return
	}
	reach := func(from string) map[string]bool {
		seen := map[string]bool{}
		next := slices.Clone(reads[from])
		for len(next) > 0 {
			n := next[0]
			next = next[1:]
			if !seen[n] {
				seen[n] = true
				next = append(next, reads[n]...)
			}
		}
		return seen
	}
	reached := map[string]map[string]bool{}
	for name := range d.Changes {
		reached[name] = reach(name)
	}
	done := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(d.Changes)) {
		if done[name] || !reached[name][name] {
			continue
		}
		var cycle []string
		for _, other := range slices.Sorted(maps.Keys(d.Changes)) {
			if reached[name][other] && reached[other][name] {
				cycle = append(cycle, other)
				done[other] = true
			}
		}
		switch len(cycle) {
		case 1:
			c.add("changes", "%s reads itself", cycle[0])
		default:
			c.add("changes", "%s and %s read each other", strings.Join(cycle[:len(cycle)-1], ", "), cycle[len(cycle)-1])
		}
	}
}

func (c *checks) expressions(d *Descriptor) {
	e, err := newEnvs(c.b)
	if err != nil {
		c.add("facts", "%v", err)
		return
	}
	for _, clash := range e.clashes {
		c.add("health.cluster", "%s", clash)
	}
	maxNodes := uint64(d.MaxNodes)
	if maxNodes == 0 {
		maxNodes = defaultMaxNodes
	}
	for _, x := range expressionsOf(d) {
		if x.expr == "" {
			c.add(x.path, "%v", errEmpty)
			continue
		}
		env, err := e.envOf(c.b, x.place, x.op)
		if err != nil {
			c.add(x.path, "%v", err)
			continue
		}
		checked, iss := env.Compile(x.expr)
		if iss.Err() != nil {
			c.add(x.path, "%v", iss.Err())
			continue
		}
		if x.op != "" {
			c.laterSteps(x, checked.NativeRep())
			c.materialsRead(x, d.Operations[x.op].DerivesFrom, checked.NativeRep())
		}
		out := checked.OutputType()
		switch {
		case x.arg != "":
			if want, ok := c.argType(x.hook, x.arg); ok && !takes(want, out) {
				c.add(x.path, "gives %s; hook %s takes %s", out, x.hook, strings.Join(want, " or "))
			}
		case x.want != nil && !out.IsExactType(x.want) && !out.IsExactType(types.DynType):
			c.add(x.path, "gives %s; it must give %s", out, x.want)
		}
		est, err := env.EstimateCost(checked, estimator{maxNodes: maxNodes})
		if err != nil {
			c.add(x.path, "%v", err)
		} else if est.Max > checkCostLimit {
			c.add(x.path, "its cost reaches %d with %d nodes, more than %d; simplify it or lower maxNodes", est.Max, maxNodes, checkCostLimit)
		}
	}
}

// argType is the JSON Schema types of the argument arg of hook, false when the hook or its
// argument is unknown, which other checks report, or the schema names no type.
func (c *checks) argType(hook, arg string) ([]string, bool) {
	_, s, ok := c.b.Hooks.Hook(hook)
	if !ok {
		return nil, false
	}
	prop, ok := s.GetArgs().GetFields()["properties"].GetStructValue().GetFields()[arg]
	if !ok {
		return nil, false
	}
	var names []string
	switch t := prop.GetStructValue().GetFields()["type"].GetKind().(type) {
	case *structpb.Value_StringValue:
		names = []string{t.StringValue}
	case *structpb.Value_ListValue:
		for _, v := range t.ListValue.GetValues() {
			names = append(names, v.GetStringValue())
		}
	}
	return names, len(names) > 0
}

// takes reports whether a value of the CEL type out is one of the JSON Schema types want.
func takes(want []string, out *types.Type) bool {
	if out.IsExactType(types.DynType) {
		return true
	}
	for _, w := range want {
		var ok bool
		switch w {
		case "string":
			ok = out.Kind() == types.StringKind
		case "integer":
			ok = out.Kind() == types.IntKind || out.Kind() == types.UintKind
		case "number":
			ok = out.Kind() == types.IntKind || out.Kind() == types.UintKind || out.Kind() == types.DoubleKind
		case "boolean":
			ok = out.Kind() == types.BoolKind
		case "array":
			ok = out.Kind() == types.ListKind
		case "object":
			ok = out.Kind() == types.MapKind || out.Kind() == types.StructKind
		case "null":
			ok = out.Kind() == types.NullTypeKind
		}
		if ok {
			return true
		}
	}
	return false
}

// estimator bounds cluster.nodes at maxNodes and every other list, map and string at listHint.
type estimator struct{ maxNodes uint64 }

func (e estimator) EstimateSize(n cost.AstNode) *cost.SizeEstimate {
	if p := n.Path(); len(p) == 2 && p[0] == "cluster" && p[1] == "nodes" {
		return &cost.SizeEstimate{Min: 0, Max: e.maxNodes}
	}
	return &cost.SizeEstimate{Min: 0, Max: listHint}
}

func (estimator) EstimateCallCost(string, string, *cost.AstNode, []cost.AstNode) *cost.CallEstimate {
	return nil
}
