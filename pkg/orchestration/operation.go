package orchestration

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"github.com/santhosh-tekuri/jsonschema/v6"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/rules"
)

// Commands names the flavor's chalkctl commands: the first name is canonical, the others aliases.
type Commands struct {
	Names []string `json:"names"`
}

// Operation is a command of the flavor: Args are its flags (a JSON Schema object whose properties
// become --<name> flags), Steps run in order. CLI marks an operation that only chalkctl runs.
type Operation struct {
	Help string          `json:"help"`
	Args json.RawMessage `json:"args,omitempty"`
	CLI  bool            `json:"cli,omitempty"`
	// DerivesFrom are the managed materials the operation's outputs are made from: an x509-ca it
	// issues from or whose certificates it renders, a signing key whose public key it renders. A
	// rotation of one of them makes the outputs stale; a caller that keeps them runs the
	// operation again. An operation with DerivesFrom calls no hook that writes.
	DerivesFrom []string `json:"derivesFrom,omitempty"`
	Steps       []OpStep `json:"steps"`
}

// OpStep is a hook call (Hook, On, Args) or an engine primitive (Engine with Issue or Render).
// Name is what later steps read it as, steps.<name>, and what the operation's trail calls it; the
// hook's or the engine primitive's name when empty. Output is what of it the operation gives.
type OpStep struct {
	Name   string            `json:"name,omitempty"`
	Hook   string            `json:"hook,omitempty"`
	On     On                `json:"on,omitzero"`
	Args   map[string]string `json:"args,omitempty"`
	Engine string            `json:"engine,omitempty"`
	Issue  *Issue            `json:"issue,omitempty"`
	Render *Render           `json:"render,omitempty"`
	Output *Output           `json:"output,omitempty"`
}

// Key is the step's name, else its hook's or its engine primitive's.
func (s OpStep) Key() string {
	switch {
	case s.Name != "":
		return s.Name
	case s.Hook != "":
		return s.Hook
	}
	return s.Engine
}

// The engine's primitives an operation's step names.
const (
	EngineIssue  = "issue"
	EngineRender = "render"
)

// Issue is a leaf from a managed x509-ca material of the cluster, From. Usages are client and
// server; the subject's fields and Validity are CEL, giving strings and a list of strings.
type Issue struct {
	From     string       `json:"from"`
	Usages   []string     `json:"usages"`
	Subject  IssueSubject `json:"subject"`
	Validity string       `json:"validity"`
}

// IssueSubject is an issued leaf's subject: CEL giving its common name and its organizations.
type IssueSubject struct {
	CommonName    string `json:"commonName"`
	Organizations string `json:"organizations,omitempty"`
}

// RenderFuncs are the functions of a render step's template beside text/template's own: base64
// encodes a value's text as standard base64, as a kubeconfig's certificate-authority-data,
// client-certificate-data and client-key-data take PEM.
var RenderFuncs = template.FuncMap{
	"base64": func(v string) string { return base64.StdEncoding.EncodeToString([]byte(v)) },
}

// Render is a Go text/template shipped in the descriptor, with values given by CEL.
type Render struct {
	Template string            `json:"template"`
	Values   map[string]string `json:"values,omitempty"`
}

// Output is what the operation gives of a step, under Name: a credential, a table, text or JSON,
// written to a file (File) or to standard output.
type Output struct {
	Name string      `json:"name"`
	Type string      `json:"type"`
	File *OutputFile `json:"file,omitempty"`
}

// The types of an operation's output.
const (
	OutputCredential = "credential"
	OutputTable      = "table"
	OutputText       = "text"
	OutputJSON       = "json"
)

// OutputFile is an output's file: the path it is written to without --<output>, and its mode in
// octal, such as "0600".
type OutputFile struct {
	Default string `json:"default"`
	Mode    string `json:"mode"`
}

// FileMode is the mode the output's file is written with: its file's Mode in octal, else 0600
// for a credential and 0644 for another output.
func (o Output) FileMode() (uint32, error) {
	mode := ""
	if o.File != nil {
		mode = o.File.Mode
	}
	switch {
	case mode != "":
	case o.Type == OutputCredential:
		return 0o600, nil
	default:
		return 0o644, nil
	}
	m, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || m > 0o777 {
		return 0, fmt.Errorf("mode %q is no file mode in octal, such as 0600", mode)
	}
	return uint32(m), nil
}

// CoreCommands are chalkctl's own commands, which no flavor command may be named. chalkctl's
// tests keep the list in step with its command tree.
var CoreCommands = []string{"apply", "client", "cluster", "completion", "config", "context", "disks", "gen",
	"help", "install", "logs", "node", "recovery-key", "rotate", "run", "runs", "secrets",
	"secureboot", "status", "storage", "upgrade", "validate", "version"}

// ReservedFlags are the flags chalkctl gives every operation's command besides one per output,
// which no argument or output may be named. chalkctl's tests keep the list in step with them.
var ReservedFlags = []string{"address", "client", "cluster", "context", "file", "help", "identity",
	"overwrite", "runs-dir", "secrets", "take-over", "timeout"}

// word is a command's or an operation's name.
var word = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// identifier is an argument's or an output's name, which CEL reads as args.<name> and chalkctl
// makes the flag FlagName gives.
var identifier = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)

// FlagName is the flag of an argument or an output: its name in kebab case, as --max-moves of
// maxMoves.
func FlagName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('-')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ArgTypes are the JSON Schema types an operation's argument may be, each a flag of chalkctl:
// a string (a duration too), a boolean, an integer or an array of strings.
var argTypes = []string{"array", "boolean", "integer", "string"}

// operations checks the descriptor's commands and operations against its hooks and the
// image's declarations of materials, d, nil for an image without them.
func (c *checks) operations(desc *Descriptor, d *materials.Declarations) {
	if desc.Commands != nil {
		for i, name := range desc.Commands.Names {
			at := fmt.Sprintf("commands.names[%d]", i)
			switch {
			case slices.Contains(CoreCommands, name):
				c.add(at, "%q is a chalkctl command; name the flavor's commands otherwise", name)
			case !word.MatchString(name):
				c.add(at, "%q is no lower-case word, such as acmedb or adb", name)
			case slices.Index(desc.Commands.Names, name) < i:
				c.add(at, "%q is named twice", name)
			}
		}
	}
	if len(desc.Operations) > 0 && (desc.Commands == nil || len(desc.Commands.Names) == 0) {
		c.add("operations", "operations need commands.names, the chalkctl command they run under")
	}
	for _, name := range slices.Sorted(maps.Keys(desc.Operations)) {
		c.operation(name, desc.Operations[name], d)
	}
}

func (c *checks) operation(name string, op Operation, d *materials.Declarations) {
	at := "operations." + name
	if !word.MatchString(name) {
		c.add(at, "%q is no lower-case word, such as rebalance", name)
	}
	if op.Help == "" {
		c.add(at+".help", "an operation says what it does")
	}
	args, err := ArgNames(op)
	if err != nil {
		c.add(at+".args", "%v", err)
	}
	for _, arg := range args {
		if slices.Contains(ReservedFlags, FlagName(arg)) {
			c.add(at+".args."+arg, "chalkctl gives every operation --%s; name the argument otherwise", FlagName(arg))
		}
	}
	for i, m := range op.DerivesFrom {
		if !derivable(d, m) {
			c.add(fmt.Sprintf("%s.derivesFrom[%d]", at, i), "%q is no x509-ca or signing-key material of the image", m)
		}
	}
	if len(op.DerivesFrom) > 0 {
		for _, s := range op.Steps {
			if s.Hook != "" && c.b.Writes(s.Hook) {
				c.add(at+".derivesFrom", "the operation calls %s, a hook that writes; an operation with derivesFrom is run again on its own and must only read", s.Hook)
			}
		}
	}
	if len(op.Steps) == 0 {
		c.add(at+".steps", "an operation has a step at least")
	}
	seen := map[string]bool{}
	outputs := map[string]bool{}
	var issued []string
	for i, s := range op.Steps {
		sat := fmt.Sprintf("%s.steps[%d]", at, i)
		if key := s.Key(); key != "" && seen[key] {
			c.add(sat, "an earlier step is called %s; name this one otherwise", key)
		} else {
			seen[key] = true
		}
		c.opStep(sat, s, d)
		if s.Issue != nil && !slices.Contains(op.DerivesFrom, s.Issue.From) {
			c.add(sat+".issue.from", "%q is not in derivesFrom", s.Issue.From)
		}
		if o := s.Output; o != nil {
			c.output(sat+".output", *o, args, outputs)
			if from := credentialFrom(s, issued); from != "" && o.Type != OutputCredential {
				c.add(sat+".output.type", "%q; it is credential, as the step gives %s", o.Type, from)
			}
		}
		// A render of a credential is one too, whether or not it is an output.
		if credentialFrom(s, issued) != "" {
			issued = append(issued, s.Key())
		}
	}
}

// credentialFrom says what makes the step's value a credential: a leaf it issues, or one of the
// credentials, issued, of earlier steps that its render values read; empty for neither.
func credentialFrom(s OpStep, issued []string) string {
	switch {
	case s.Engine == EngineIssue:
		return "the leaf it issues"
	case s.Engine == EngineRender && s.Render != nil:
		for _, name := range slices.Sorted(maps.Keys(s.Render.Values)) {
			for _, read := range stepsRead(s.Render.Values[name]) {
				if slices.Contains(issued, read) {
					return "the credential of step " + read
				}
			}
		}
	}
	return ""
}

// stepsRead are the steps an expression reads as steps.<name>; none of one that does not parse.
func stepsRead(expr string) []string {
	parser, err := cel.NewEnv()
	if err != nil {
		return nil
	}
	a, iss := parser.Parse(expr)
	if iss.Err() != nil {
		return nil
	}
	var reads []string
	celast.PreOrderVisit(a.NativeRep().Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if field, in, ok := fieldOf(e); ok && in.Kind() == celast.IdentKind && in.AsIdent() == "steps" {
			reads = append(reads, field)
		}
	}))
	return reads
}

func (c *checks) opStep(at string, s OpStep, d *materials.Declarations) {
	switch {
	case s.Hook != "" && s.Engine != "":
		c.add(at, "a step calls a hook or the engine, not both")
		return
	case s.Hook == "" && s.Engine == "":
		c.add(at, "a step calls a hook or the engine (issue or render)")
		return
	case s.Hook != "":
		schema := c.hook(at, s.Hook)
		c.step(at, Step{Hook: s.Hook, Args: s.Args}, schema)
		switch {
		case s.On.Target:
			c.add(at+".on", "an operation has no target; use on.anyOf or on.each")
		case s.On.IsZero():
			c.add(at+".on", "a step of hook %s runs on.anyOf or on.each", s.Hook)
		}
		if s.Issue != nil || s.Render != nil {
			c.add(at, "a hook step takes neither issue nor render")
		}
		return
	}
	if !s.On.IsZero() || len(s.Args) > 0 {
		c.add(at, "an engine step runs in chalkctl; it takes neither on nor args")
	}
	switch s.Engine {
	case EngineIssue:
		if s.Issue == nil || s.Render != nil {
			c.add(at, "an issue step gives issue alone")
			return
		}
		c.issue(at+".issue", *s.Issue, d)
	case EngineRender:
		if s.Render == nil || s.Issue != nil {
			c.add(at, "a render step gives render alone")
			return
		}
		if _, err := template.New("render").Funcs(RenderFuncs).Option("missingkey=zero").Parse(s.Render.Template); err != nil {
			c.add(at+".render.template", "%v", err)
		}
	default:
		c.add(at+".engine", "%q; it is issue or render", s.Engine)
	}
}

func (c *checks) issue(at string, is Issue, d *materials.Declarations) {
	var m materials.Material
	var ok bool
	if d != nil {
		m, ok = d.Materials[is.From]
	}
	if !ok || m.Type != materials.X509CA {
		c.add(at+".from", "%s is no x509-ca material of the image's secrets.json", is.From)
	}
	if len(is.Usages) == 0 {
		c.add(at+".usages", "a leaf is for client or server use, or both")
	}
	for i, u := range is.Usages {
		if u != "client" && u != "server" {
			c.add(fmt.Sprintf("%s.usages[%d]", at, i), "%q; it is client or server", u)
		}
	}
}

// derivable reports whether name is an x509-ca or signing-key material of the declarations d,
// the materials an operation's outputs may derive from.
func derivable(d *materials.Declarations, name string) bool {
	if d == nil {
		return false
	}
	m, ok := d.Materials[name]
	return ok && (m.Type == materials.X509CA || m.Type == materials.SigningKey)
}

func (c *checks) output(at string, o Output, args []string, seen map[string]bool) {
	flag := FlagName(o.Name)
	switch {
	case !identifier.MatchString(o.Name):
		c.add(at+".name", "%q is no name in camel case, such as kubeconfig or caBundle", o.Name)
	case seen[o.Name]:
		c.add(at+".name", "another output is called %s", o.Name)
	case slices.ContainsFunc(args, func(a string) bool { return FlagName(a) == flag }):
		c.add(at+".name", "%s names an argument too; the output's --%s would be both", o.Name, flag)
	case slices.Contains(ReservedFlags, flag):
		c.add(at+".name", "chalkctl gives every operation --%s; name the output otherwise", flag)
	}
	seen[o.Name] = true
	switch o.Type {
	case OutputCredential, OutputTable, OutputText, OutputJSON:
	default:
		c.add(at+".type", "%q; it is credential, table, text or json", o.Type)
	}
	if o.Type == OutputCredential && o.File == nil {
		c.add(at, "a credential is written to a file only; give it file")
	}
	if o.File != nil {
		if o.File.Default == "" {
			c.add(at+".file.default", "an output's file has a default path")
		}
		if _, err := o.FileMode(); err != nil {
			c.add(at+".file.mode", "%v", err)
		}
	}
}

// ArgNames are the names of the operation's arguments, sorted, refusing args that are no JSON
// Schema object of properties chalkctl makes flags of.
func ArgNames(op Operation) ([]string, error) {
	props, err := ArgSchemas(op)
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(props)), nil
}

// ArgSchema is an argument's schema, as far as chalkctl makes a flag of it.
type ArgSchema struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
	Format      string `json:"format,omitempty"`
	Items       *struct {
		Type string `json:"type"`
	} `json:"items,omitempty"`
}

// ArgSchemas are the operation's arguments by name.
func ArgSchemas(op Operation) (map[string]ArgSchema, error) {
	if len(op.Args) == 0 {
		return map[string]ArgSchema{}, nil
	}
	var s struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(op.Args, &s); err != nil {
		return nil, fmt.Errorf("args is no JSON Schema: %w", err)
	}
	if s.Type != "object" {
		return nil, fmt.Errorf("args is a JSON Schema of type object, not %q", s.Type)
	}
	out := map[string]ArgSchema{}
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
		var a ArgSchema
		if err := json.Unmarshal(s.Properties[name], &a); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		switch {
		case !identifier.MatchString(name):
			problems = append(problems, fmt.Sprintf("%q is no name in camel case, such as maxMoves", name))
		case !slices.Contains(argTypes, a.Type):
			problems = append(problems, fmt.Sprintf("%s is of type %q; an argument is a string, boolean, integer or array of strings", name, a.Type))
		case a.Type == "array" && (a.Items == nil || a.Items.Type != "string"):
			problems = append(problems, fmt.Sprintf("%s is an array of other items than strings", name))
		}
		out[name] = a
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return out, nil
}

// laterSteps adds a problem for each steps.<name> the expression at path reads that is no
// earlier step of the operation.
func (c *checks) laterSteps(x expression, a *celast.AST) {
	// steps is read by a literal name alone, so the check knows which steps an expression reads.
	named := map[int64]bool{}
	celast.PreOrderVisit(a.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if _, in, ok := fieldOf(e); ok && in.Kind() == celast.IdentKind && in.AsIdent() == "steps" {
			named[in.ID()] = true
		}
	}))
	celast.PreOrderVisit(a.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if e.Kind() == celast.IdentKind && e.AsIdent() == "steps" && !named[e.ID()] {
			c.add(x.path, "steps is read by a step's name alone, as steps.<name>")
		}
	}))
	celast.PreOrderVisit(a.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		field, in, ok := fieldOf(e)
		if !ok || in.Kind() != celast.IdentKind || in.AsIdent() != "steps" {
			return
		}
		switch {
		case slices.Contains(x.earlier, field):
		case slices.Contains(x.later, field):
			c.add(x.path, "steps.%s is a later step", field)
		default:
			c.add(x.path, "no step %s in the operation", field)
		}
	}))
}

// materialsRead adds a problem for each materials.<name> the operation expression x reads that
// derives does not list, and for materials read by anything but a literal name, which the check
// could not tell.
func (c *checks) materialsRead(x expression, derives []string, a *celast.AST) {
	named := map[int64]bool{}
	celast.PreOrderVisit(a.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		field, in, ok := fieldOf(e)
		if !ok || in.Kind() != celast.IdentKind || in.AsIdent() != "materials" {
			return
		}
		named[in.ID()] = true
		if !slices.Contains(derives, field) {
			c.add(x.path, "reads materials.%s, which derivesFrom does not list", field)
		}
	}))
	celast.PreOrderVisit(a.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if e.Kind() == celast.IdentKind && e.AsIdent() == "materials" && !named[e.ID()] {
			c.add(x.path, "materials is read by a material's name alone, as materials.<name>")
		}
	}))
}

// operationExpressions are the expressions of the descriptor's operations, by operation.
func operationExpressions(d *Descriptor) []expression {
	var xs []expression
	for _, name := range slices.Sorted(maps.Keys(d.Operations)) {
		op := d.Operations[name]
		var keys []string
		for _, s := range op.Steps {
			keys = append(keys, s.Key())
		}
		for i, s := range op.Steps {
			at := fmt.Sprintf("operations.%s.steps[%d]", name, i)
			x := func(path, expr string, place Place, want *types.Type) expression {
				return expression{path: at + path, expr: expr, place: place, want: want, op: name, earlier: keys[:i], later: keys[i:]}
			}
			if s.On.AnyOf != "" {
				xs = append(xs, x(".on.anyOf", s.On.AnyOf, PlaceOperationNode, types.BoolType))
			}
			if s.On.Each != "" {
				xs = append(xs, x(".on.each", s.On.Each, PlaceOperationNode, types.BoolType))
			}
			for _, arg := range slices.Sorted(maps.Keys(s.Args)) {
				e := x(".args."+arg, s.Args[arg], PlaceOperation, nil)
				e.hook, e.arg = s.Hook, arg
				xs = append(xs, e)
			}
			if is := s.Issue; is != nil {
				xs = append(xs, x(".issue.subject.commonName", is.Subject.CommonName, PlaceOperation, types.StringType))
				if is.Subject.Organizations != "" {
					xs = append(xs, x(".issue.subject.organizations", is.Subject.Organizations, PlaceOperation, types.NewListType(types.StringType)))
				}
				xs = append(xs, x(".issue.validity", is.Validity, PlaceOperation, types.StringType))
			}
			if r := s.Render; r != nil {
				for _, v := range slices.Sorted(maps.Keys(r.Values)) {
					xs = append(xs, x(".render.values."+v, r.Values[v], PlaceOperation, nil))
				}
			}
		}
	}
	return xs
}

// The names of the operations' object types.
const (
	typeMaterial   = "chalkos.orchestration.Material"
	typeOpConfig   = "chalkos.orchestration.OperationConfig"
	typeOpCluster  = "chalkos.orchestration.OperationCluster"
	typeOpEndpoint = "chalkos.orchestration.Endpoint"
)

// operationVars are the variables of the operations' places, but args, which each operation
// types from its schema.
func (e *envs) operationVars(obj func(string, map[string]*types.Type) *types.Type) {
	material := obj(typeMaterial, map[string]*types.Type{"cert": types.StringType, "trust": types.StringType, "publicKey": types.StringType})
	e.vars["steps"] = types.NewMapType(types.StringType, types.DynType)
	e.vars["materials"] = types.NewMapType(types.StringType, material)
	e.vars["config:operation"] = obj(typeOpConfig, map[string]*types.Type{"documents": types.DynType})
	e.vars["cluster:operation"] = obj(typeOpCluster, map[string]*types.Type{"name": types.StringType})
	e.vars["endpoints"] = types.NewMapType(types.StringType, obj(typeOpEndpoint, map[string]*types.Type{
		"host": types.StringType, "addresses": types.NewListType(types.StringType),
		"ports": types.NewListType(types.DynType), "urls": types.NewMapType(types.StringType, types.StringType),
	}))
}

// argsType is the CEL type of the operation's args: an object of its arguments, typed from their
// schemas.
func (e *envs) argsType(b *Bundle, op string) (*types.Type, error) {
	if t, ok := e.args[op]; ok {
		return t, nil
	}
	o, ok := b.Descriptor.Operations[op]
	if !ok {
		return nil, fmt.Errorf("no operation %s", op)
	}
	// An operation without arguments has an args of no fields, so args.<name> fails the check.
	raw := o.Args
	if len(raw) == 0 {
		raw = json.RawMessage(`{"type": "object", "properties": {}}`)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	// The arguments are the properties alone, so args.<name> of another name fails the check.
	if m, ok := doc.(map[string]any); ok {
		if _, given := m["additionalProperties"]; !given {
			m["additionalProperties"] = false
		}
	}
	comp := jsonschema.NewCompiler()
	if err := comp.AddResource("args.json", doc); err != nil {
		return nil, err
	}
	s, err := comp.Compile("args.json")
	if err != nil {
		return nil, err
	}
	at := e.provider.Of(s, []string{"args", op})
	e.args[op] = at
	return at, nil
}

// opEnv is the environment of an operation's place.
func (e *envs) opEnv(b *Bundle, place Place, op string) (*cel.Env, error) {
	key := placeKey{place, op}
	if env, ok := e.byOp[key]; ok {
		return env, nil
	}
	args, err := e.argsType(b, op)
	if err != nil {
		return nil, err
	}
	opts := append(rules.BaseEnvOptions(), library(), cel.CustomTypeProvider(e.provider), cel.Variable("args", args))
	for _, v := range placeVars[place] {
		name, _, _ := strings.Cut(v, ":")
		opts = append(opts, cel.Variable(name, e.vars[v]))
	}
	env, err := cel.NewCustomEnv(opts...)
	if err != nil {
		return nil, err
	}
	e.byOp[key] = env
	return env, nil
}

// placeKey is an operation's place, whose args are the operation's.
type placeKey struct {
	place Place
	op    string
}

// Writes reports whether the hook of the bundle's table writes.
func (b *Bundle) Writes(hookName string) bool {
	if b.Hooks == nil {
		return false
	}
	_, s, ok := b.Hooks.Hook(hookName)
	return ok && s.GetEffect() == hookv1.HookSchema_EFFECT_WRITE
}
