package rules

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/cost"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// A rule's cost limit. The build estimates a rule's cost with the sizes its kind's schema bounds
// lists, maps and strings to, and sizeHint elements in those it does not bound, so two nested loops
// over a kind's documents fit and three exceed the limit. A node stops a rule at the same limit on
// the documents it meets.
const (
	sizeHint  = 256
	costLimit = 10_000_000
)

// Program is a rule compiled for the kind or field that declares it.
type Program struct {
	schema.Rule
	// Kind is the kind that declares the rule.
	Kind schema.Kind
	// Path is the field's path below the document, such as spec.ipFamilies; nil for a rule of
	// the kind.
	Path []string
	// Facts are the names of the facts the rule and its message read, sorted.
	Facts []string
	// Transition tells whether a field's rule reads oldSelf, so it runs only where the running
	// config holds the field.
	Transition bool

	check, message cel.Program
	// checkFields and messageFields are the fields of the kind's schema the rule and its message
	// read, as SchemaTypes.fieldsRead gives them, which an error of their evaluation may name.
	checkFields, messageFields []string
}

// Where names the kind or field that declares the rule.
func (p *Program) Where() string {
	if p.Path == nil {
		return p.Kind.Kind
	}
	return p.Kind.Kind + " " + strings.Join(p.Path, ".")
}

// Set is the compiled rules of an image's schemas, in the order of the kinds, each kind's own
// rules first and then its fields' by path.
type Set struct {
	Programs []*Program
}

// Compile compiles the rules every schema of s declares: a kind's own, then its fields' by path.
// A rule binds self to the value at its path, which a list item or map value lacks, so a rule
// below one is refused and belongs on the list or the map. A field's rule applies outside spec
// too. It reports every rule that does not compile, each naming the kind or field that declares
// it. Without s it compiles none.
func Compile(s *schema.Schemas) (*Set, error) {
	set := &Set{}
	if s == nil {
		return set, nil
	}
	var errs []error
	// Kind names are unique within an image, so document() names a kind by its name alone.
	apiVersions := map[string]string{}
	for _, k := range s.Kinds() {
		apiVersions[k.Kind] = k.APIVersion
	}
	for _, k := range s.Kinds() {
		kt, err := NewSchemaTypes(k.Kind)
		if err != nil {
			return nil, err
		}
		add := func(path []string, s *jsonschema.Schema, rules []schema.Rule) {
			for _, r := range rules {
				p, err := compile(apiVersions, kt, k, path, s, r)
				if err != nil {
					errs = append(errs, err)
					continue
				}
				set.Programs = append(set.Programs, p)
			}
		}
		s.WalkSchema(k.APIVersion, k.Kind, func(n schema.Node) bool {
			a := n.Annotations()
			if len(n.Field) == 0 && len(a.KindRules) > 0 {
				add(nil, n.Schema, a.KindRules)
			}
			switch {
			case len(a.Rules) == 0:
			case len(n.Field) == 0:
				errs = append(errs, fmt.Errorf("%s: x-chalkos-rules at the schema's root; a kind declares its own rules in x-chalkos-kind", k.Kind))
			case slices.Contains(n.Field, schema.ItemStep) || slices.Contains(n.Field, schema.ValueStep):
				errs = append(errs, fmt.Errorf("%s %s: a rule below a list item or a map value has no path to bind self to; declare it on the list or the map", k.Kind, n.Path))
			default:
				add(slices.Clone(n.Field), n.Schema, a.Rules)
			}
			return true
		})
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return set, nil
}

// compile compiles a rule of the kind k, of its field at path or, with a nil path, of the kind.
// Every rule sees config, oldConfig and node, and document(kind, name) over config; a kind's rules
// documents and oldDocuments, maps of names to documents of the schema s; a field's self and
// oldSelf, values of s; and each fact it names as facts.<name>. kt holds the types of k's schema.
func compile(apiVersions map[string]string, kt *SchemaTypes, k schema.Kind, path []string, s *jsonschema.Schema, r schema.Rule) (*Program, error) {
	p := &Program{Rule: r, Kind: k, Path: path}
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%s: rule %q: %s", p.Where(), r.Rule, fmt.Sprintf(format, args...))
	}
	self := kt.Of(s, path)
	estimate := fieldEstimator(s)
	opts := []cel.EnvOption{documents(apiVersions), cel.CustomTypeProvider(kt), kt.indexes()}
	if path == nil {
		estimate = kindEstimator(s)
		docs := cel.MapType(cel.StringType, self)
		opts = append(opts, cel.Variable("documents", docs), cel.Variable("oldDocuments", docs))
	} else {
		opts = append(opts, cel.Variable("self", self), cel.Variable("oldSelf", self))
	}
	base, err := newEnv("config", "oldConfig")
	if err == nil {
		base, err = base.Extend(opts...)
	}
	if err != nil {
		return nil, err
	}
	e, parsed, facts, err := parseRule(base, []string{"facts"}, r.Rule, r.MessageExpression)
	if err != nil {
		return nil, fail("%v", err)
	}
	check, message := parsed[0], parsed[1]
	p.Facts = facts
	if p.check, p.checkFields, err = program(e, check, cel.BoolType, estimate); err != nil {
		return nil, fail("%v", err)
	}
	if message != nil {
		if p.message, p.messageFields, err = program(e, message, cel.StringType, estimate); err != nil {
			return nil, fail("messageExpression: %v", err)
		}
	}
	p.Transition = path != nil && reads(check, "oldSelf")
	return p, nil
}

// parseRule parses rule and the further expressions srcs in base, and extends base with each fact
// they read as <ident>.<name> for every one of idents. The rule must not be empty; an empty further
// expression has a nil AST; the facts' names come back sorted.
func parseRule(base *cel.Env, idents []string, rule string, srcs ...string) (*cel.Env, []*cel.Ast, []string, error) {
	if strings.TrimSpace(rule) == "" {
		return nil, nil, nil, errors.New("the rule is empty")
	}
	parsed := make([]*cel.Ast, 1+len(srcs))
	var facts []string
	for i, src := range append([]string{rule}, srcs...) {
		if src == "" {
			continue
		}
		a, iss := base.Parse(src)
		if iss.Err() != nil {
			return nil, nil, nil, iss.Err()
		}
		names, err := factNames(a, idents...)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, n := range names {
			if !slices.Contains(facts, n) {
				facts = append(facts, n)
			}
		}
		parsed[i] = a
	}
	slices.Sort(facts)
	opts := make([]cel.EnvOption, 0, len(idents)*len(facts))
	for _, n := range facts {
		for _, ident := range idents {
			opts = append(opts, cel.Variable(ident+"."+n, cel.DynType))
		}
	}
	e, err := base.Extend(opts...)
	if err != nil {
		return nil, nil, nil, err
	}
	return e, parsed, facts, nil
}

// program checks a parsed expression, which must yield want or dyn, and limits its cost as est
// estimates it. In the
// environment of a kind's rule it returns the fields of the kind's schema the expression reads,
// as SchemaTypes.fieldsRead does.
func program(e *cel.Env, parsed *cel.Ast, want *cel.Type, est estimator) (cel.Program, []string, error) {
	checked, iss := e.Check(parsed)
	if iss.Err() != nil {
		return nil, nil, iss.Err()
	}
	var fields []string
	if kt, ok := e.CELTypeProvider().(*SchemaTypes); ok {
		var err error
		if fields, err = kt.fieldsRead(checked); err != nil {
			return nil, nil, err
		}
	}
	if out := checked.OutputType(); !out.IsExactType(want) && !out.IsExactType(cel.DynType) {
		return nil, nil, fmt.Errorf("yields %s, not %s", out, want)
	}
	cost, err := e.EstimateCost(checked, est)
	if err != nil {
		return nil, nil, err
	}
	if cost.Max > costLimit {
		return nil, nil, fmt.Errorf("costs up to %d, more than the limit of %d, with %d elements in each list, map and string whose schema sets no maxItems, maxProperties or maxLength", cost.Max, costLimit, sizeHint)
	}
	prg, err := e.Program(checked, cel.CostLimit(costLimit))
	return prg, fields, err
}

// estimator estimates the size of a value a rule reads from the schema its path leads to: a
// list's maxItems, a string's maxLength or an object's maxProperties, and sizeHint where the
// schema sets no bound or the path leads to none. It estimates the keys and elements of a list or
// map the same way down to sizeDepth levels, the deepest nesting the kinds' documents reach; CEL
// counts a container whose element size it cannot tell as unbounded.
type estimator struct {
	// roots are the schemas of the variables a rule reads by name: self and oldSelf of a field's
	// rule, and documents and oldDocuments of a kind's, a map of the kind's documents. Without
	// them every size is sizeHint.
	roots map[string]*jsonschema.Schema
}

const sizeDepth = 8

// kindEstimator is the estimator of a rule of the kind whose document schema is doc.
func kindEstimator(doc *jsonschema.Schema) estimator {
	docs := &jsonschema.Schema{AdditionalProperties: doc}
	return estimator{roots: map[string]*jsonschema.Schema{"documents": docs, "oldDocuments": docs}}
}

// fieldEstimator is the estimator of a rule of the field whose schema is s.
func fieldEstimator(s *jsonschema.Schema) estimator {
	return estimator{roots: map[string]*jsonschema.Schema{"self": s, "oldSelf": s}}
}

func (e estimator) EstimateSize(n cost.AstNode) *cost.SizeEstimate {
	// A new estimate each time: the checker keeps and merges the estimates it is given.
	path := n.Path()
	if len(path) == 0 {
		return sizeOf(nil, sizeDepth)
	}
	s := e.roots[path[0]]
	for _, step := range path[1:] {
		s = stepInto(s, step)
	}
	return sizeOf(s, sizeDepth)
}

func (estimator) EstimateCallCost(string, string, *cost.AstNode, []cost.AstNode) *cost.CallEstimate {
	return nil
}

// sizeOf is the size of a value of s, nil for a value of no known schema, and of its keys and
// elements down to depth levels.
func sizeOf(s *jsonschema.Schema, depth int) *cost.SizeEstimate {
	s = valueSchema(s)
	size := &cost.SizeEstimate{Min: 0, Max: sizeHint}
	var elem *jsonschema.Schema
	if s != nil {
		size.Max = boundOf(s)
		elem = s.Items2020
		if extra, ok := s.AdditionalProperties.(*jsonschema.Schema); ok {
			elem = extra
		}
	}
	if depth > 0 {
		size.Key = sizeOf(nil, depth-1)
		size.Elem = sizeOf(elem, depth-1)
	}
	return size
}

// boundOf is the most elements of a value of s: the largest bound of the types s allows, a list's
// maxItems, a string's maxLength and an object's maxProperties, sizeHint for one it does not bound,
// and sizeHint where s allows none of them.
func boundOf(s *jsonschema.Schema) uint64 {
	types := []string{"array", "string", "object"}
	if s.Types != nil {
		types = s.Types.ToStrings()
	}
	bounds := map[string]*int{"array": s.MaxItems, "string": s.MaxLength, "object": s.MaxProperties}
	most, sized := uint64(0), false
	for _, t := range types {
		bound, ok := bounds[t]
		if !ok {
			continue
		}
		sized = true
		if bound == nil {
			return sizeHint
		}
		most = max(most, uint64(max(*bound, 0)))
	}
	if !sized {
		return sizeHint
	}
	return most
}

// stepInto is the schema below s at a step of a CEL cost path: a field's name, @items, @values,
// @indices, or @keys, which is a list's items where CEL loops over a dyn value; nil where it knows
// none.
func stepInto(s *jsonschema.Schema, step string) *jsonschema.Schema {
	s = valueSchema(s)
	if s == nil {
		return nil
	}
	extra, _ := s.AdditionalProperties.(*jsonschema.Schema)
	switch step {
	case "@items":
		return s.Items2020
	case "@values":
		return extra
	case "@keys":
		return s.Items2020
	case "@indices":
		return nil
	}
	if p, ok := s.Properties[step]; ok {
		return p
	}
	return extra
}

// valueSchema is s with its $ref followed, or the one branch of an anyOf other than null, as
// nullOr writes; nil for any other anyOf.
func valueSchema(s *jsonschema.Schema) *jsonschema.Schema {
	if s == nil {
		return nil
	}
	s = schema.Resolve(s)
	if len(s.AnyOf) == 0 {
		return s
	}
	var branch *jsonschema.Schema
	for _, b := range s.AnyOf {
		r := schema.Resolve(b)
		if r.Types != nil && slices.Equal(r.Types.ToStrings(), []string{"null"}) {
			continue
		}
		if branch != nil {
			return nil
		}
		branch = r
	}
	return valueSchema(branch)
}

// factNames returns the facts a parsed expression reads, each as <ident>.<name> for one of
// idents, such as facts. Facts are read by name alone, so a node loads exactly the facts its
// rules name; any other use of facts, such as facts["share"], has() or facts itself, is refused.
func factNames(a *cel.Ast, idents ...string) ([]string, error) {
	var names []string
	selected := map[int64]bool{}
	var bad error
	celast.PreOrderVisit(a.NativeRep().Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if e.Kind() != celast.SelectKind {
			return
		}
		sel := e.AsSelect()
		op := sel.Operand()
		if op.Kind() != celast.IdentKind || !slices.Contains(idents, op.AsIdent()) {
			return
		}
		if sel.IsTestOnly() {
			bad = fmt.Errorf("has() does not apply to %s: a fact the node cannot find reads as null", op.AsIdent())
		}
		selected[op.ID()] = true
		if !slices.Contains(names, sel.FieldName()) {
			names = append(names, sel.FieldName())
		}
	}))
	celast.PreOrderVisit(a.NativeRep().Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if e.Kind() == celast.IdentKind && slices.Contains(idents, e.AsIdent()) && !selected[e.ID()] && bad == nil {
			bad = fmt.Errorf("%s are read by name, as %s.<name>", e.AsIdent(), e.AsIdent())
		}
	}))
	return names, bad
}

// reads tells whether a checked expression reads the variable name.
func reads(a *cel.Ast, name string) bool {
	found := false
	celast.PreOrderVisit(a.NativeRep().Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if e.Kind() == celast.IdentKind && e.AsIdent() == name {
			found = true
		}
	}))
	return found
}

// Of is the set's rules of the kinds of apiVersion, as for checking a config's storage alone.
func (s *Set) Of(apiVersion string) *Set {
	out := &Set{}
	for _, p := range s.Programs {
		if p.Kind.APIVersion == apiVersion {
			out.Programs = append(out.Programs, p)
		}
	}
	return out
}
