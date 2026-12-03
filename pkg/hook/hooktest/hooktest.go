// Package hooktest checks that a hook program keeps the hook protocol: what it describes, the
// purity of its standard output, its exit statuses, its handling of deadlines, and that its logs
// and messages never show a credential. A flavor runs Conform in its own tests against its built
// program.
package hooktest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/hook"
)

// Program is a hook program to check: its path, extra environment, and calls to make, with the
// result each must give.
type Program struct {
	Path  string
	Env   []string
	Calls []Call
}

// Call is a call Check makes: the hook, its arguments, the attempt (1 when 0) and the result it
// must give, as "RESULT_OK".
type Call struct {
	Hook    string
	Args    map[string]any
	Attempt uint32
	Want    string
}

// Conform fails t with every problem Check finds.
func Conform(t testing.TB, p Program) {
	t.Helper()
	for _, problem := range Check(t.Context(), p) {
		t.Error(problem)
	}
}

// runTimeout bounds one run of the program; lateTimeout one whose deadline passed.
const (
	runTimeout  = 30 * time.Second
	lateTimeout = 5 * time.Second
)

var hookName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// described is a hook of the program's description, with its compiled facts schema.
type described struct {
	schema *hookv1.HookSchema
	facts  *jsonschema.Schema
}

// Check runs the program as chalkd would and returns its problems, one line each: its
// description, a call of a hook it lacks, input that is no JSON, a call past its deadline, and
// each of p.Calls.
func Check(ctx context.Context, p Program) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	hooks := describe(ctx, p, add)

	unknown := runRequest(&hookv1.RunRequest{Hook: "no-such-hook-1f3a"}, time.Now().Add(time.Minute))
	refused(p.run(ctx, unknown, runTimeout), hook.ExitBadRequest, "a call of a hook it lacks", add)
	refused(p.run(ctx, []byte("this is no JSON"), runTimeout), hook.ExitBadRequest, "input that is no JSON", add)
	if late := lateCall(p, hooks); late != nil {
		o := p.run(ctx, runRequest(late, time.Now().Add(-time.Minute)), lateTimeout)
		if errors.Is(o.err, context.DeadlineExceeded) {
			add("a call past its deadline: still running after %s", lateTimeout)
		} else {
			refused(o, hook.ExitLate, "a call past its deadline", add)
		}
	}

	for _, c := range p.Calls {
		call(ctx, p, c, hooks[c.Hook], add)
	}
	return problems
}

// describe asks the program for its description and checks it.
func describe(ctx context.Context, p Program, add func(string, ...any)) map[string]described {
	req, err := protojson.Marshal(&hookv1.ProgramRequest{ApiVersion: hook.APIVersion,
		Method: hookv1.ProgramRequest_METHOD_DESCRIBE, CallId: "hooktest"})
	if err != nil {
		panic(err)
	}
	resp, ok := p.run(ctx, req, runTimeout).response("describe", add)
	if !ok {
		return nil
	}
	d := resp.GetDescription()
	if d == nil {
		add("describe: the response holds no description")
		return nil
	}
	if !slices.Contains(d.ApiVersions, hook.APIVersion) {
		add("describe: its API versions %q lack %s", d.ApiVersions, hook.APIVersion)
	}
	hooks := map[string]described{}
	for _, s := range d.Hooks {
		at := "describe: hook " + s.Name
		if _, dup := hooks[s.Name]; dup {
			add("%s: described twice", at)
		}
		if !hookName.MatchString(s.Name) {
			add("%s: the name does not match %s", at, hookName)
		}
		if s.Effect != hookv1.HookSchema_EFFECT_READ && s.Effect != hookv1.HookSchema_EFFECT_WRITE {
			add("%s: the effect is %s, not EFFECT_READ or EFFECT_WRITE", at, s.Effect)
		}
		if s.GetTimeout().AsDuration() <= 0 {
			add("%s: the timeout is not positive", at)
		}
		if _, err := compile(s.Args); err != nil {
			add("%s: its arguments' schema: %v", at, err)
		}
		facts, err := compile(s.Facts)
		if err != nil {
			add("%s: its facts' schema: %v", at, err)
		}
		for _, c := range s.Credentials {
			if !strings.HasPrefix(c, "/args/") && !strings.HasPrefix(c, "/facts/") {
				add("%s: the credential %s is under neither /args/ nor /facts/", at, c)
			}
		}
		hooks[s.Name] = described{schema: s, facts: facts}
	}
	return hooks
}

// call makes the call c of the hook h and checks its answer.
func call(ctx context.Context, p Program, c Call, h described, add func(string, ...any)) {
	if h.schema == nil {
		add("%s: the description lacks it", c.Hook)
		return
	}
	args, err := structpb.NewStruct(c.Args)
	if err != nil {
		add("%s: its arguments: %v", c.Hook, err)
		return
	}
	attempt := c.Attempt
	if attempt == 0 {
		attempt = 1
	}
	o := p.run(ctx, runRequest(&hookv1.RunRequest{Hook: c.Hook, Args: args, Attempt: attempt}, time.Now().Add(time.Minute)), runTimeout)
	resp, ok := o.response(c.Hook, add)
	if !ok {
		return
	}
	run := resp.GetRun()
	if run == nil {
		add("%s: the response holds no run", c.Hook)
		return
	}
	if run.Result.String() != c.Want {
		add("%s: answered %s, want %s: %s", c.Hook, run.Result, c.Want, run.Message)
	}
	facts := run.GetFacts()
	if facts == nil && run.Result == hookv1.RunResponse_RESULT_OK {
		facts = &structpb.Struct{}
	}
	if facts != nil && h.facts != nil {
		if err := validate(h.facts, facts); err != nil {
			add("%s: its facts: %v", c.Hook, err)
		}
	}
	if (run.RetryAfter != nil) != (run.Result == hookv1.RunResponse_RESULT_RETRY) {
		add("%s: answered %s with retry_after %v; RESULT_RETRY alone carries one", c.Hook, run.Result, run.GetRetryAfter().AsDuration())
	}
	switch reason := run.GetReason(); {
	case (reason != nil) != (run.Result == hookv1.RunResponse_RESULT_DENIED):
		add("%s: answered %s with reason %v; RESULT_DENIED alone carries one", c.Hook, run.Result, reason)
	case reason != nil:
		name := reason.Reason
		if reason.Domain != "" {
			name = reason.Domain + "/" + name
		}
		if !slices.Contains(h.schema.Reasons, name) {
			add("%s: denied with %s, which it does not declare", c.Hook, name)
		}
	}
	values := map[string]any{"args": structValue(args), "facts": structValue(facts)}
	logged := logStrings(o.stderr)
	for _, pointer := range h.schema.Credentials {
		creds := lookup(values, pointerTokens(pointer))
		if slices.ContainsFunc(creds, func(v string) bool {
			return slices.ContainsFunc(logged, func(l string) bool { return strings.Contains(l, v) })
		}) {
			add("%s: its log shows the credential %s", c.Hook, pointer)
		}
		if slices.ContainsFunc(creds, func(v string) bool { return strings.Contains(run.Message, v) }) {
			add("%s: its message shows the credential %s", c.Hook, pointer)
		}
	}
}

// logStrings is the text a credential must not appear in: the log as written and the string
// values of its JSON lines, which JSON escapes.
func logStrings(log []byte) []string {
	found := []string{string(log)}
	for line := range bytes.Lines(log) {
		var record any
		if json.Unmarshal(line, &record) == nil {
			found = append(found, jsonStrings(record)...)
		}
	}
	return found
}

// jsonStrings is every string in v, a decoded JSON value, keys and values.
func jsonStrings(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case map[string]any:
		var found []string
		for k, e := range v {
			found = append(found, k)
			found = append(found, jsonStrings(e)...)
		}
		return found
	case []any:
		var found []string
		for _, e := range v {
			found = append(found, jsonStrings(e)...)
		}
		return found
	}
	return nil
}

// refused checks that the program refused a call: the exit status want and nothing on standard
// output.
func refused(o outcome, want int, what string, add func(string, ...any)) {
	switch {
	case o.err != nil:
		add("%s: %v", what, o.err)
	case o.status != want:
		add("%s: exit status %d, want %d", what, o.status, want)
	}
	if len(o.stdout) > 0 {
		add("%s: standard output is not empty: %q", what, o.stdout)
	}
}

// lateCall is a call for the deadline check: of the first of p.Calls, or of the first described
// hook by name.
func lateCall(p Program, hooks map[string]described) *hookv1.RunRequest {
	if len(p.Calls) > 0 {
		args, err := structpb.NewStruct(p.Calls[0].Args)
		if err == nil {
			return &hookv1.RunRequest{Hook: p.Calls[0].Hook, Args: args, Attempt: 1}
		}
	}
	if names := slices.Sorted(maps.Keys(hooks)); len(names) > 0 {
		return &hookv1.RunRequest{Hook: names[0], Attempt: 1}
	}
	return nil
}

// runRequest is the ProgramRequest of r with the deadline, as JSON.
func runRequest(r *hookv1.RunRequest, deadline time.Time) []byte {
	b, err := protojson.Marshal(&hookv1.ProgramRequest{ApiVersion: hook.APIVersion, Method: hookv1.ProgramRequest_METHOD_RUN,
		CallId: "hooktest", Deadline: timestamppb.New(deadline), Run: r, Self: "hooktest"})
	if err != nil {
		panic(err)
	}
	return b
}

// outcome is how a run of the program ended; err is set when it could not run or did not exit.
type outcome struct {
	status         int
	stdout, stderr []byte
	err            error
}

// run runs the program with in on standard input.
func (p Program) run(ctx context.Context, in []byte, timeout time.Duration) outcome {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Path)
	cmd.Env = append(os.Environ(), p.Env...)
	// A child that keeps standard output open must not hold up the run past its context.
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(in)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	o := outcome{stdout: stdout.Bytes(), stderr: stderr.Bytes()}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		o.err = ctx.Err()
	case errors.As(err, &exit):
		o.status = exit.ExitCode()
	case err != nil:
		o.err = err
	}
	return o
}

// response is the ProgramResponse of a run that must succeed, which what names in problems.
func (o outcome) response(what string, add func(string, ...any)) (*hookv1.ProgramResponse, bool) {
	switch {
	case o.err != nil:
		add("%s: %v", what, o.err)
		return nil, false
	case o.status != 0:
		add("%s: exit status %d: %s", what, o.status, lastLine(o.stderr))
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(o.stdout))
	var doc json.RawMessage
	if err := dec.Decode(&doc); err != nil {
		add("%s: standard output holds no JSON document", what)
		return nil, false
	}
	if len(bytes.TrimSpace(o.stdout[dec.InputOffset():])) > 0 {
		add("%s: standard output holds more than one JSON document", what)
		return nil, false
	}
	var resp hookv1.ProgramResponse
	if err := protojson.Unmarshal(doc, &resp); err != nil {
		add("%s: the response: %v", what, err)
		return nil, false
	}
	return &resp, true
}

// compile compiles a JSON Schema; no schema is the empty one.
func compile(s *structpb.Struct) (*jsonschema.Schema, error) {
	doc, err := jsonValue(s)
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("schema.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("schema.json")
}

// validate validates s against the schema.
func validate(schema *jsonschema.Schema, s *structpb.Struct) error {
	v, err := jsonValue(s)
	if err != nil {
		return err
	}
	return schema.Validate(v)
}

// jsonValue is s as jsonschema decodes JSON, with exact numbers.
func jsonValue(s *structpb.Struct) (any, error) {
	data, err := s.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(data))
}

// structValue is s as encoding/json decodes it; nil without s.
func structValue(s *structpb.Struct) any {
	if s == nil {
		return nil
	}
	return s.AsMap()
}

// pointerTokens are the unescaped tokens of a JSON pointer (RFC 6901).
func pointerTokens(pointer string) []string {
	tokens := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	for i, t := range tokens {
		tokens[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return tokens
}

// lookup is every non-empty string at the JSON pointer's tokens below v, "*" standing for any
// element of a list or an object.
func lookup(v any, tokens []string) []string {
	if len(tokens) == 0 {
		if s, ok := v.(string); ok && s != "" {
			return []string{s}
		}
		return nil
	}
	var found []string
	switch v := v.(type) {
	case map[string]any:
		if tokens[0] != "*" {
			return lookup(v[tokens[0]], tokens[1:])
		}
		for _, e := range v {
			found = append(found, lookup(e, tokens[1:])...)
		}
	case []any:
		for _, e := range v {
			found = append(found, lookup(e, tokens[1:])...)
		}
	}
	return found
}

// lastLine is the last non-empty line of out.
func lastLine(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return lines[len(lines)-1]
}
