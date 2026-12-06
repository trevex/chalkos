package chalkd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/command"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/hook/runner"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/testwait"
	"github.com/trevex/chalkos/test/fixtures/hooks/fixture"
)

// hookFlavor is the flavor of the hook tests' image.
const hookFlavor = "acmedb"

// fixtureProgram is where the hook tests' table says the fixture program is.
const fixtureProgram = "/nix/store/aaaa-fixture-hooks/bin/fixture-hooks"

type echoArgs struct {
	Message string `json:"message"`
}

type echoFacts struct {
	Message string   `json:"message"`
	Self    string   `json:"self"`
	Peers   []string `json:"peers"`
}

// builtins are the test plugin's built-in hooks.
func builtins() []hook.Handler {
	return []hook.Handler{
		hook.Read("builtin-echo", func(_ context.Context, c hook.Call, a echoArgs) hook.Result[echoFacts] {
			c.Log.Info("echoing", "message", a.Message)
			return hook.OK(echoFacts{Message: a.Message, Self: c.Self}, "echoed %q", a.Message)
		}),
		hook.Read("builtin-refuse", func(_ context.Context, c hook.Call, _ hook.None) hook.Result[hook.None] {
			c.Log.Warn("looked at the calendar")
			return hook.Denied[hook.None]("NOT_TODAY", "the built-in refuses")
		}, hook.Reasons("NOT_TODAY")),
		hook.Read("builtin-admin", func(context.Context, hook.Call, hook.None) hook.Result[hook.None] {
			return hook.OK(hook.None{}, "done")
		}),
		// builtin-node names the caller it was handed.
		hook.Read("builtin-node", func(_ context.Context, c hook.Call, _ hook.None) hook.Result[echoFacts] {
			if c.Peer == nil {
				return hook.OK(echoFacts{}, "no peer")
			}
			who := c.Peer.GetCommonName() + "@" + c.Peer.GetCluster()
			return hook.OK(echoFacts{Message: who}, "called by %s", who)
		}),
		// builtin-late answers once its deadline passed.
		hook.Read("builtin-late", func(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[hook.None] {
			<-ctx.Done()
			return hook.OK(hook.None{}, "done, late")
		}, hook.Timeout(time.Second)),
	}
}

// hookTable is the table of an image with the fixture program's hooks and the built-in hooks, of
// the operator role but builtin-admin and builtin-node; edit changes the schemas first.
func hookTable(t *testing.T, edit func(schemas map[string]*hookv1.HookSchema)) *hook.Table {
	t.Helper()
	schemas := map[string]*hookv1.HookSchema{}
	for _, s := range hook.Describe(fixture.Handlers()...).Hooks {
		schemas[s.Name] = s
	}
	builtin := map[string]bool{}
	for _, h := range builtins() {
		schemas[h.Name()] = h.Schema()
		builtin[h.Name()] = true
	}
	if edit != nil {
		edit(schemas)
	}
	var entries []string
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		schema, err := protojson.Marshal(schemas[name])
		if err != nil {
			t.Fatal(err)
		}
		role := map[string]string{"builtin-admin": hook.RoleAdmin, "builtin-node": hook.RoleNode}[name]
		if role == "" {
			role = hook.RoleOperator
		}
		how := fmt.Sprintf(`"program": [%q]`, fixtureProgram)
		if builtin[name] {
			how = `"builtin": true`
		}
		entries = append(entries, fmt.Sprintf(`%q: {%s, "role": %q, "schema": %s}`, name, how, role, schema))
	}
	table, err := hook.ParseTable([]byte(fmt.Sprintf(`{"apiVersion": %q, "flavor": %q, "hooks": {%s}}`,
		hook.TableAPIVersion, hookFlavor, strings.Join(entries, ","))))
	if err != nil {
		t.Fatal(err)
	}
	return table
}

// fixtureRunner runs hook programs in the test's process: the fixture's hooks, or script.
type fixtureRunner struct {
	mu    sync.Mutex
	calls []runner.Program
	// script, when set, stands for the program.
	script func(ctx context.Context, p runner.Program, stderr io.Writer) ([]byte, error)
}

func (f *fixtureRunner) Run(ctx context.Context, p runner.Program, stderr io.Writer) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, p)
	script := f.script
	f.mu.Unlock()
	if script != nil {
		return script(ctx, p, stderr)
	}
	// ServeIO sets the process's loggers, which the test's are again afterwards.
	logger, out, flags := slog.Default(), log.Writer(), log.Flags()
	defer func() {
		slog.SetDefault(logger)
		log.SetOutput(out)
		log.SetFlags(flags)
	}()
	var stdout bytes.Buffer
	if status := hook.ServeIO(ctx, bytes.NewReader(p.Stdin), &stdout, stderr, fixture.Handlers()...); status != 0 {
		return stdout.Bytes(), &command.Error{Status: fmt.Sprintf("exit %d", status)}
	}
	return stdout.Bytes(), nil
}

func (f *fixtureRunner) programs() []runner.Program {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// journalLine is a line a hook logged, with its call's fields.
type journalLine struct {
	fields map[string]string
	line   runner.Line
}

type fakeJournal struct {
	mu    sync.Mutex
	lines []journalLine
}

func (j *fakeJournal) open(fields map[string]string) func(runner.Line) {
	return func(l runner.Line) {
		j.mu.Lock()
		defer j.mu.Unlock()
		j.lines = append(j.lines, journalLine{maps.Clone(fields), l})
	}
}

func (j *fakeJournal) all() []journalLine {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.lines)
}

// hookPlugin is a flavor of the hook tests' image with built-in hooks.
type hookPlugin struct{ chalkdtest.Stub }

func (hookPlugin) Hooks() []hook.Handler { return builtins() }

// hookServer is a normal-mode server of an acmedb image with the hook table, the fixture's runner
// and a journal the test reads.
func hookServer(t *testing.T) (*Server, *fixtureRunner, *fakeJournal) {
	t.Helper()
	s, _ := newTestServer(t, normal, vda)
	s.Plugins = chalkdtest.Plugins(t, hookFlavor, hookPlugin{chalkdtest.Stub{Name: hookFlavor}})
	s.HookTable = hookTable(t, nil)
	r, j := &fixtureRunner{}, &fakeJournal{}
	s.HookRunner = r
	s.HookJournal = j.open
	return s, r, j
}

// asRole is a context of a call by a client of the role.
func asRole(role pki.Role) context.Context {
	return context.WithValue(context.Background(), roleKey{}, role)
}

func args(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func runHook(s *Server, ctx context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	return hookService{s}.Run(ctx, req)
}

func TestHookRunsAProgram(t *testing.T) {
	s, r, j := hookServer(t)
	req := &hookv1.RunRequest{Hook: "echo", Cluster: "lab", Run: "r1", Step: "upgrade/n1/beforeReboot/echo",
		Attempt: 2, Args: args(t, map[string]any{"message": "hi"}), CallId: "00112233aabbccdd"}
	resp, err := runHook(s, asRole(pki.RoleOperator), req)
	if err != nil {
		t.Fatal(err)
	}
	facts := resp.Facts.AsMap()
	if resp.Result != hookv1.RunResponse_RESULT_OK || facts["message"] != "hi" || facts["self"] != s.NodeName() || resp.CallId != "00112233aabbccdd" {
		t.Errorf("response %v", resp)
	}
	calls := r.programs()
	if len(calls) != 1 {
		t.Fatalf("%d calls", len(calls))
	}
	p := calls[0]
	want := map[string]string{"CHALKOS_CALL_ID": "00112233aabbccdd", "CHALKOS_FLAVOR": hookFlavor, "CHALKOS_HOOK": "echo",
		"CHALKOS_RUN": "r1", "CHALKOS_STEP": "upgrade/n1/beforeReboot/echo", "CHALKOS_ATTEMPT": "2"}
	if !maps.Equal(p.Env, want) || p.Name != "echo" || p.CallID != "00112233aabbccdd" || !slices.Equal(p.Argv, []string{fixtureProgram}) || p.Timeout != hook.DefaultTimeout || p.Store != "" {
		t.Errorf("program %+v", p)
	}
	lines := j.all()
	i := slices.IndexFunc(lines, func(l journalLine) bool { return l.line.Fields["X_MESSAGE"] == "hi" })
	if i < 0 {
		t.Fatalf("the journal lacks the hook's line: %+v", lines)
	}
	if l := lines[i]; l.fields["CHALKOS_CALL_ID"] != "00112233aabbccdd" || l.fields["CHALKOS_METHOD"] != "METHOD_RUN" ||
		l.fields["CHALKOS_HOOK"] != "echo" || l.fields["CHALKOS_FLAVOR"] != hookFlavor || l.fields["CHALKOS_ATTEMPT"] != "2" ||
		l.line.Message != "echo attempt 2: echo" {
		t.Errorf("the hook's line %+v", l)
	}
	if last := lines[len(lines)-1]; last.line.Message != `echo answered RESULT_OK: echoed "hi"` {
		t.Errorf("the last line %+v", last)
	}
	// Without a call ID chalkd chooses one; one that is no hex is refused.
	req.CallId = ""
	if resp, err = runHook(s, asRole(pki.RoleOperator), req); err != nil || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(resp.CallId) {
		t.Errorf("a call chalkd names: %v, %v", resp, err)
	}
	req.CallId = "NOT-HEX!"
	if _, err := runHook(s, asRole(pki.RoleOperator), req); codeOf(err) != connect.CodeInvalidArgument || reasonOf(err) != reason.HookArgs {
		t.Errorf("a malformed call ID: %v", err)
	}
}

func TestHookRunsABuiltin(t *testing.T) {
	s, r, j := hookServer(t)
	resp, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "builtin-echo", Args: args(t, map[string]any{"message": "hi"})})
	if err != nil {
		t.Fatal(err)
	}
	if facts := resp.Facts.AsMap(); resp.Result != hookv1.RunResponse_RESULT_OK || facts["message"] != "hi" || facts["self"] != s.NodeName() {
		t.Errorf("response %v", resp)
	}
	if len(r.programs()) != 0 {
		t.Error("a built-in hook ran as a program")
	}
	// What a built-in hook logs through its call's logger is the call's log.
	i := slices.IndexFunc(j.all(), func(l journalLine) bool { return l.line.Message == "builtin-echo attempt 0: echoing" })
	if i < 0 || j.all()[i].fields["CHALKOS_CALL_ID"] != resp.CallId || j.all()[i].line.Fields["X_MESSAGE"] != "hi" {
		t.Errorf("the built-in's log line: %+v", j.all())
	}
	denied, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "builtin-refuse"})
	if err != nil || denied.Result != hookv1.RunResponse_RESULT_DENIED || !slices.Equal(denied.LogTail, []string{"looked at the calendar"}) {
		t.Errorf("a built-in's denial: %v, %v", denied, err)
	}
	// An image whose plugin lacks the hook fails it.
	s.Plugins = chalkdtest.Plugins(t, hookFlavor, chalkdtest.Stub{Name: hookFlavor})
	_, err = runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "builtin-echo", Args: args(t, map[string]any{"message": "hi"})})
	if reasonOf(err) != reason.HookFailed || !strings.Contains(err.Error(), "chalkd has no built-in hook builtin-echo for the acmedb flavor") {
		t.Errorf("a missing built-in: %v", err)
	}
}

func TestHookRoles(t *testing.T) {
	s, _, _ := hookServer(t)
	echo := &hookv1.RunRequest{Hook: "echo", Args: args(t, map[string]any{"message": "hi"})}
	_, err := runHook(s, asRole(pki.RoleReader), echo)
	if codeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), "hook echo needs the operator role") {
		t.Errorf("a reader's call: %v", err)
	}
	if _, err := runHook(s, asRole(pki.RoleOperator), echo); err != nil {
		t.Errorf("an operator's call: %v", err)
	}
	admin := &hookv1.RunRequest{Hook: "builtin-admin"}
	if _, err := runHook(s, asRole(pki.RoleOperator), admin); codeOf(err) != connect.CodePermissionDenied {
		t.Errorf("an operator's call of an admin hook: %v", err)
	}
	if _, err := runHook(s, context.WithValue(context.Background(), consoleKey{}, true), admin); err != nil {
		t.Errorf("the console's call of an admin hook: %v", err)
	}
}

// TestHookNodeRole checks that a node peer reaches hooks of the node role alone, and only it
// does, and that a built-in hook is handed the caller's certificate.
func TestHookNodeRole(t *testing.T) {
	s, _, _ := hookServer(t)
	c := newCreds(t)
	s.Certificate = loadedCertificate(t, c, c.node)
	ck, err := pki.IssueNode(c.nodeCA, pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w1, _ := pki.ParseCertificate([]byte(ck.Certificate))
	node := rpc.WithPeer(asRole(pki.RoleNode), w1)
	resp, err := runHook(s, node, &hookv1.RunRequest{Hook: "builtin-node"})
	if want := "w1@lab"; err != nil || resp.Facts.Fields["message"].GetStringValue() != want {
		t.Errorf("a node's call of a node hook: %v %v, want it called by %s", resp, err, want)
	}
	for _, name := range []string{"echo", "builtin-echo", "builtin-admin"} {
		_, err := runHook(s, node, &hookv1.RunRequest{Hook: name, Args: args(t, map[string]any{"message": "hi"})})
		if codeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), "needs the") {
			t.Errorf("a node's call of %s: %v", name, err)
		}
	}
	_, err = runHook(s, asRole(pki.RoleAdmin), &hookv1.RunRequest{Hook: "builtin-node"})
	if codeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), "hook builtin-node needs the node role") {
		t.Errorf("an admin's call of a node hook: %v", err)
	}
}

// TestHookPeer checks that a hook program is told the caller chalkd verified, and of none for a
// call on the console.
func TestHookPeer(t *testing.T) {
	s, r, _ := hookServer(t)
	c := newCreds(t)
	ck, err := pki.IssueClient(c.ca, "alice", pki.RoleOperator, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	alice, _ := pki.ParseCertificate([]byte(ck.Certificate))
	echo := &hookv1.RunRequest{Hook: "echo", Args: args(t, map[string]any{"message": "hi"})}
	if _, err := runHook(s, rpc.WithPeer(asRole(pki.RoleOperator), alice), echo); err != nil {
		t.Fatal(err)
	}
	if _, err := runHook(s, context.WithValue(context.Background(), consoleKey{}, true), echo); err != nil {
		t.Fatal(err)
	}
	calls := r.programs()
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	var peers []*hookv1.Peer
	for _, p := range calls {
		var req hookv1.ProgramRequest
		if err := protojson.Unmarshal(p.Stdin, &req); err != nil {
			t.Fatal(err)
		}
		peers = append(peers, req.Peer)
	}
	want := &hookv1.Peer{Role: "operator", CommonName: "alice", Fingerprint: pki.Fingerprint(alice.Raw)}
	if !proto.Equal(peers[0], want) || peers[1] != nil {
		t.Errorf("the programs were told of the callers %v and %v, want %v and none", peers[0], peers[1], want)
	}
}

func TestHookArgs(t *testing.T) {
	s, r, _ := hookServer(t)
	for name, req := range map[string]*hookv1.RunRequest{
		"an unknown hook": {Hook: "nope"},
		"a wrong type":    {Hook: "echo", Args: args(t, map[string]any{"message": 3})},
		"no arguments":    {Hook: "echo"},
	} {
		_, err := runHook(s, asRole(pki.RoleAdmin), req)
		r, md := client.ReasonOf(err)
		if codeOf(err) != connect.CodeInvalidArgument || r != reason.HookArgs || md["hook"] != req.Hook {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(r.programs()) != 0 {
		t.Error("a hook ran with arguments against its schema")
	}
}

func TestHookFailed(t *testing.T) {
	ok := func(facts string) string {
		return `{"run": {"result": "RESULT_OK", "message": "m", "facts": ` + facts + `}}`
	}
	for name, tc := range map[string]struct {
		script func(ctx context.Context, p runner.Program, stderr io.Writer) ([]byte, error)
		want   string
	}{
		"an exit": {func(_ context.Context, _ runner.Program, stderr io.Writer) ([]byte, error) {
			fmt.Fprintln(stderr, "it went wrong")
			return nil, &command.Error{Status: "exit 1"}
		}, "exit 1"},
		"two documents": {func(context.Context, runner.Program, io.Writer) ([]byte, error) {
			return []byte(ok(`{"message":"a","self":"b","peers":null}`) + ok(`{"message":"a","self":"b","peers":null}`)), nil
		}, "more than one JSON document"},
		"no document": {func(context.Context, runner.Program, io.Writer) ([]byte, error) {
			return nil, nil
		}, "no response"},
		"facts against the schema": {func(context.Context, runner.Program, io.Writer) ([]byte, error) {
			return []byte(ok(`{"message": 3}`)), nil
		}, "its facts"},
		"no result": {func(context.Context, runner.Program, io.Writer) ([]byte, error) {
			return []byte(`{"run": {"message": "m"}}`), nil
		}, "no result"},
		"an unknown result": {func(context.Context, runner.Program, io.Writer) ([]byte, error) {
			return []byte(`{"run": {"result": 99, "message": "m", "facts": {"message": "a", "self": "b", "peers": null}}}`), nil
		}, "the unknown result 99"},
		"a retry without delay": {func(context.Context, runner.Program, io.Writer) ([]byte, error) {
			return []byte(`{"run": {"result": "RESULT_RETRY"}}`), nil
		}, "without a delay"},
		"a denial without a reason": {func(context.Context, runner.Program, io.Writer) ([]byte, error) {
			return []byte(`{"run": {"result": "RESULT_DENIED"}}`), nil
		}, "RESULT_DENIED without a reason"},
		"an undeclared reason": {func(context.Context, runner.Program, io.Writer) ([]byte, error) {
			return []byte(`{"run": {"result": "RESULT_DENIED", "reason": {"reason": "OTHER"}}}`), nil
		}, "OTHER, which it does not declare"},
		"a timeout": {func(ctx context.Context, _ runner.Program, _ io.Writer) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}, "ran longer than its timeout 30s"},
	} {
		t.Run(name, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				s, r, j := hookServer(t)
				r.script = tc.script
				_, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "echo", Args: args(t, map[string]any{"message": "hi"}), CallId: "abcdef0123"})
				rs, md := client.ReasonOf(err)
				if codeOf(err) != connect.CodeInternal || rs != reason.HookFailed || md["hook"] != "echo" || md["callId"] != "abcdef0123" || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("err = %v (%v %v), want %q", err, rs, md, tc.want)
				}
				lines := j.all()
				if len(lines) == 0 || !strings.HasPrefix(lines[len(lines)-1].line.Message, "echo failed: ") {
					t.Errorf("the journal's last line: %+v", lines)
				}
			})
		})
	}
}

func TestHookDenied(t *testing.T) {
	s, r, _ := hookServer(t)
	r.script = func(ctx context.Context, p runner.Program, stderr io.Writer) ([]byte, error) {
		fmt.Fprintln(stderr, "looked at the calendar")
		return (&fixtureRunner{}).Run(ctx, p, stderr)
	}
	resp, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "refuse"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Result != hookv1.RunResponse_RESULT_DENIED || resp.Reason.GetDomain() != hookFlavor || resp.Reason.GetReason() != "NOT_TODAY" {
		t.Errorf("response %v", resp)
	}
	if !slices.Contains(resp.LogTail, "looked at the calendar") {
		t.Errorf("log tail %q", resp.LogTail)
	}
}

// chalkd writes each line a hook logs to the journal as it comes, before the hook answers.
func TestHookStreamsItsLog(t *testing.T) {
	s, r, j := hookServer(t)
	var before []journalLine
	r.script = func(ctx context.Context, p runner.Program, stderr io.Writer) ([]byte, error) {
		fmt.Fprintln(stderr, "working")
		before = j.all()
		return (&fixtureRunner{}).Run(ctx, p, stderr)
	}
	if _, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "echo", Args: args(t, map[string]any{"message": "hi"}), CallId: "00112233aabbccdd"}); err != nil {
		t.Fatal(err)
	}
	if len(before) != 1 || before[0].line.Message != "echo attempt 0: working" || before[0].fields["CHALKOS_CALL_ID"] != "00112233aabbccdd" {
		t.Errorf("the journal before the answer: %+v", before)
	}
}

// chalkd passes on what a hook logs and answers as it is: a hook keeps its secrets out of both.
func TestHookLogsAsIs(t *testing.T) {
	s, r, j := hookServer(t)
	s.HookTable = hookTable(t, func(schemas map[string]*hookv1.HookSchema) {
		schemas["token"].Reasons = []string{"NOPE"}
	})
	r.script = func(_ context.Context, p runner.Program, stderr io.Writer) ([]byte, error) {
		fmt.Fprintln(stderr, `{"level":"INFO","msg":"logging in","token":"s3cret"}`)
		for i := range runner.TailLines {
			fmt.Fprintf(stderr, "line %d s3cret\n", i)
		}
		return []byte(`{"run": {"result": "RESULT_DENIED", "message": "logged in with s3cret", "reason": {"reason": "NOPE", "metadata": {"user": "s3cret"}}}}`), nil
	}
	resp, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "token", Args: args(t, map[string]any{"token": "s3cret"})})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message != "logged in with s3cret" || resp.Reason.Metadata["user"] != "s3cret" {
		t.Errorf("message %q, reason %v", resp.Message, resp.Reason)
	}
	// The tail holds the last lines; the first, of the JSON line, is gone.
	if len(resp.LogTail) != runner.TailLines || resp.LogTail[0] != "line 0 s3cret" || resp.LogTail[runner.TailLines-1] != fmt.Sprintf("line %d s3cret", runner.TailLines-1) {
		t.Errorf("log tail %q", resp.LogTail)
	}
	if lines := j.all(); len(lines) == 0 || lines[0].line.Message != "token attempt 0: logging in" || lines[0].line.Fields["TOKEN"] != "s3cret" {
		t.Errorf("the journal: %+v", lines)
	}
}

// A call writes at most maxCallLines lines to the journal, and says it dropped the rest.
func TestHookLinesBounded(t *testing.T) {
	s, r, j := hookServer(t)
	r.script = func(_ context.Context, _ runner.Program, stderr io.Writer) ([]byte, error) {
		for i := range maxCallLines + 10 {
			fmt.Fprintf(stderr, "line %d\n", i)
		}
		return []byte(`{"run": {"result": "RESULT_OK", "message": "m", "facts": {"message": "a", "self": "b", "peers": null}}}`), nil
	}
	if _, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "echo", Args: args(t, map[string]any{"message": "hi"})}); err != nil {
		t.Fatal(err)
	}
	lines := j.all()
	if len(lines) != maxCallLines+2 || !strings.Contains(lines[maxCallLines].line.Message, "logged more than 2000 lines") {
		t.Errorf("%d lines; line %d: %+v", len(lines), maxCallLines, lines[min(maxCallLines, len(lines)-1)])
	}
}

// A write hook's denial keeps a log tail of valid UTF-8, which chalkd records, when a line is cut
// next to a character of two bytes.
func TestHookDenialTailUTF8(t *testing.T) {
	s, r, _ := hookServer(t)
	s.HookTable = hookTable(t, func(schemas map[string]*hookv1.HookSchema) {
		schemas["refuse"].Effect = hookv1.HookSchema_EFFECT_WRITE
	})
	r.script = func(_ context.Context, _ runner.Program, stderr io.Writer) ([]byte, error) {
		fmt.Fprintln(stderr, strings.Repeat("a", runner.MaxLine-1)+"é and \xff")
		return []byte(`{"run": {"result": "RESULT_DENIED", "reason": {"reason": "NOT_TODAY"}}}`), nil
	}
	resp, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "refuse", Run: "r", Step: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.LogTail[0]; got != strings.Repeat("a", runner.MaxLine-1)+" [cut]" {
		t.Errorf("the tail's line ends %q", got[len(got)-20:])
	}
	if recorded, _, err := s.hookResult("r", "s"); err != nil || recorded == nil {
		t.Errorf("the recorded denial: %v, %v", recorded, err)
	}
}

// A built-in hook that answers after its deadline failed: its late answer is no result.
func TestHookLateAnswerFails(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, _, _ := hookServer(t)
		_, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "builtin-late"})
		if reasonOf(err) != reason.HookFailed || !strings.Contains(err.Error(), "ran longer than its timeout 1s") {
			t.Errorf("a late answer: %v", err)
		}
	})
}

// A write hook needs the node's fence, a read hook none, and the console passes unfenced.
func TestWriteHookFenced(t *testing.T) {
	s, _, _ := hookServer(t)
	c := newCreds(t)
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleOperator])
	hooks := hookv1connect.NewHookServiceClient(conn.RPC())
	if err := fence(fencedCtx("lab/5"), conn); err != nil {
		t.Fatal(err)
	}
	settle := &hookv1.RunRequest{Hook: "settle", Run: "r1", Step: "s1", Attempt: 2}
	if _, err := hooks.Run(context.Background(), settle); reasonOf(err) != reason.FenceRequired {
		t.Errorf("without a token: %v", err)
	}
	if _, err := hooks.Run(fencedCtx("lab/4"), settle); reasonOf(err) != reason.StaleFence {
		t.Errorf("an older token: %v", err)
	}
	if resp, err := hooks.Run(fencedCtx("lab/5"), settle); err != nil || resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("the node's token: %v, %v", resp, err)
	}
	if _, err := hooks.Run(context.Background(), &hookv1.RunRequest{Hook: "echo", Args: args(t, map[string]any{"message": "hi"})}); err != nil {
		t.Errorf("a read hook without a token: %v", err)
	}
	console := hookv1connect.NewHookServiceClient(serveConsole(t, s).RPC())
	settle.Step = "s2"
	if _, err := console.Run(context.Background(), settle); err != nil {
		t.Errorf("the console's call without a token: %v", err)
	}
}

func TestWriteHookReplays(t *testing.T) {
	s, r, _ := hookServer(t)
	call := func(step string, attempt uint32) *hookv1.RunResponse {
		t.Helper()
		resp, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "settle", Run: "lab/upgrade-7", Step: step, Attempt: attempt})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	step := "upgrade/n1/beforeReboot/settle"
	if resp := call(step, 1); resp.Result != hookv1.RunResponse_RESULT_RETRY || resp.Replayed {
		t.Errorf("attempt 1: %v", resp)
	}
	if resp := call(step, 2); resp.Result != hookv1.RunResponse_RESULT_OK || resp.Replayed {
		t.Errorf("attempt 2: %v", resp)
	}
	first := call(step, 3)
	if first.Result != hookv1.RunResponse_RESULT_OK || !first.Replayed || first.Facts.AsMap()["attempt"] != 2.0 {
		t.Errorf("attempt 3: %v", first)
	}
	if n := len(r.programs()); n != 2 {
		t.Errorf("the runner ran %d times, want 2", n)
	}
	if resp := call("upgrade/n2/beforeReboot/settle", 3); resp.Replayed || resp.Facts.AsMap()["attempt"] != 3.0 {
		t.Errorf("another step: %v", resp)
	}
	// A write hook's call names its run and step, and a run names no directory of its own.
	// A step recorded for one hook is no other hook's.
	s.HookTable = hookTable(t, func(schemas map[string]*hookv1.HookSchema) {
		other := proto.CloneOf(schemas["settle"])
		other.Name = "settle-too"
		schemas["settle-too"] = other
	})
	if _, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "settle-too", Run: "lab/upgrade-7", Step: step, Attempt: 3}); reasonOf(err) != reason.HookArgs || !strings.Contains(err.Error(), "holds the result of hook settle, not of settle-too") {
		t.Errorf("another hook's step: %v", err)
	}
	long := strings.Repeat("a/", 100)
	for _, req := range []*hookv1.RunRequest{{Hook: "settle"}, {Hook: "settle", Run: "..", Step: "s"},
		{Hook: "settle", Run: long, Step: "s"}, {Hook: "settle", Run: "r", Step: long}} {
		if _, err := runHook(s, asRole(pki.RoleOperator), req); reasonOf(err) != reason.HookArgs {
			t.Errorf("run %.20q step %.20q: %v", req.Run, req.Step, err)
		}
	}
}

// A result file that does not read fails the call: the step may have run, so its hook does not
// run again.
func TestHookResultUnreadable(t *testing.T) {
	s, r, _ := hookServer(t)
	for _, data := range []string{`{"hook": "settle", "response": {"result": "NOPE"}}`, `{"hook": "settle"`, `{"hook": "settle", "response": {}, "x": 1}`} {
		write(t, s.hookResultFile("r", "s"), data)
		_, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "settle", Run: "r", Step: "s", Attempt: 2})
		if codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "read the recorded result") {
			t.Errorf("%s: %v", data, err)
		}
	}
	// A file that cannot be read for another reason than its absence fails the call too.
	path := s.hookResultFile("r", "s")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "settle", Run: "r", Step: "s", Attempt: 2}); codeOf(err) != connect.CodeInternal {
		t.Errorf("a result that is a directory: %v", err)
	}
	if n := len(r.programs()); n != 0 {
		t.Errorf("the hook ran %d times", n)
	}
}

// A run and step whose result's temporary file would not fit a file name are refused before the
// hook runs.
func TestHookResultKeyFitsTheTemporaryFile(t *testing.T) {
	s, r, _ := hookServer(t)
	if _, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "settle", Run: "r", Step: strings.Repeat("a", 245), Attempt: 2}); reasonOf(err) != reason.HookArgs {
		t.Errorf("a step of 245 bytes: %v", err)
	}
	if len(r.programs()) != 0 {
		t.Error("the hook ran")
	}
	longest := strings.Repeat("a", maxResultName)
	if resp, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "settle", Run: longest, Step: longest, Attempt: 2}); err != nil || resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("the longest run and step: %v, %v", resp, err)
	}
	if recorded, _, err := s.hookResult(longest, longest); err != nil || recorded == nil {
		t.Errorf("the longest step's result: %v, %v", recorded, err)
	}
}

// fencedAs is a context of an operator's call admitted with the token by the executor, as the
// authorizer admits it.
func fencedAs(t *testing.T, s *Server, token, executor string) context.Context {
	t.Helper()
	admitted, err := s.admitFence(token, executor)
	if err != nil {
		t.Fatal(err)
	}
	return rpc.WithFenceCheck(asRole(pki.RoleOperator), func() error { return s.fenceStill(admitted) })
}

// Two calls of one run and step run its hook once: the second waits for the first and then finds
// its result.
func TestWriteHookOnceAStep(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, r, _ := hookServer(t)
		release := make(chan struct{})
		r.script = func(ctx context.Context, p runner.Program, stderr io.Writer) ([]byte, error) {
			<-release
			return (&fixtureRunner{}).Run(ctx, p, stderr)
		}
		ctx := fencedAs(t, s, "lab/5", "exec-a")
		req := &hookv1.RunRequest{Hook: "settle", Run: "r", Step: "s", Attempt: 2}
		answers := make(chan *hookv1.RunResponse, 2)
		for range 2 {
			go func() {
				resp, err := runHook(s, ctx, req)
				if err != nil {
					t.Error(err)
				}
				answers <- resp
			}()
		}
		synctest.Wait()
		close(release)
		replayed := 0
		for range 2 {
			if (<-answers).GetReplayed() {
				replayed++
			}
		}
		if n := len(r.programs()); n != 1 || replayed != 1 {
			t.Errorf("the hook ran %d times, %d answers replayed", n, replayed)
		}
	})
}

// A write hook does not start once a newer fence was admitted after its call's, even when that
// happened after the call's first check of its fence.
func TestWriteHookFenceCheckedAtStart(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, r, _ := hookServer(t)
		release := make(chan struct{})
		r.script = func(ctx context.Context, p runner.Program, stderr io.Writer) ([]byte, error) {
			<-release
			return (&fixtureRunner{}).Run(ctx, p, stderr)
		}
		ctx := fencedAs(t, s, "lab/5", "exec-a")
		// The first call's hook retries, which records nothing; the second waits for it.
		req := &hookv1.RunRequest{Hook: "settle", Run: "r", Step: "s", Attempt: 1}
		errs := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := runHook(s, ctx, req)
				errs <- err
			}()
		}
		synctest.Wait()
		fencedAs(t, s, "lab/6", "exec-b")
		close(release)
		var stale int
		for range 2 {
			if err := <-errs; reasonOf(err) == reason.StaleFence {
				stale++
			} else if err != nil {
				t.Error(err)
			}
		}
		if n := len(r.programs()); n != 1 || stale != 1 {
			t.Errorf("the hook ran %d times, %d calls refused as stale", n, stale)
		}
	})
}

// A reader cannot raise the node's fence with a call of a hook it may not run.
func TestHookReaderCannotRaiseTheFence(t *testing.T) {
	s, r, _ := hookServer(t)
	c := newCreds(t)
	addr := serve(t, s, c, c.pool)
	if err := fence(fencedCtx("lab/5"), dial(t, addr, c.clients[pki.RoleOperator])); err != nil {
		t.Fatal(err)
	}
	hooks := hookv1connect.NewHookServiceClient(dial(t, addr, c.clients[pki.RoleReader]).RPC())
	for _, req := range []*hookv1.RunRequest{{Hook: "settle", Run: "r", Step: "s"}, {Hook: "settle", Staged: true, Run: "r", Step: "s"}} {
		if _, err := hooks.Run(fencedCtx("lab/6"), req); codeOf(err) != connect.CodePermissionDenied {
			t.Errorf("staged %v: %v", req.Staged, err)
		}
	}
	if f := readStoredFence(t, s); f.Generation != 5 {
		t.Errorf("the reader raised the fence to %d", f.Generation)
	}
	// A hook the image lacks is refused as such, unfenced.
	if _, err := hooks.Run(fencedCtx("lab/7"), &hookv1.RunRequest{Hook: "nope"}); reasonOf(err) != reason.HookArgs {
		t.Errorf("an unknown hook: %v", err)
	}
	if f := readStoredFence(t, s); f.Generation != 5 || len(r.programs()) != 0 {
		t.Errorf("the fence %d, %d programs", f.Generation, len(r.programs()))
	}
}

func TestHookResultsPruned(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, _, _ := hookServer(t)
		now := time.Now()
		for run, age := range map[string]time.Duration{"old": 8 * 24 * time.Hour, "new": 6*24*time.Hour + time.Hour} {
			if err := s.recordHookResult("settle", run, "s", &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK}); err != nil {
				t.Fatal(err)
			}
			path := s.hookResultFile(run, "s")
			if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			s.PruneHookResults(ctx)
			close(done)
		}()
		synctest.Wait()
		if r, _, _ := s.hookResult("old", "s"); r != nil {
			t.Error("a result 8 days old stayed")
		}
		if _, err := os.Stat(filepath.Dir(s.hookResultFile("old", "s"))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the empty run directory stayed: %v", err)
		}
		if r, _, _ := s.hookResult("new", "s"); r == nil {
			t.Error("a result 6 days old went")
		}
		// A day later the next pruning finds the other one older than 7 days.
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if r, _, _ := s.hookResult("new", "s"); r != nil {
			t.Error("the pruning a day later left a result 7 days old")
		}
		cancel()
		<-done
	})
}

func TestHookMaintenanceRefused(t *testing.T) {
	s, _, _ := hookServer(t)
	s.Mode = maintenance
	c := newCreds(t)
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleAdmin])
	_, err := hookv1connect.NewHookServiceClient(conn.RPC()).Run(context.Background(), &hookv1.RunRequest{Hook: "echo"})
	if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "the node is in maintenance mode; install it first") {
		t.Errorf("in maintenance mode: %v", err)
	}
}

func TestHookWithoutTable(t *testing.T) {
	s, _, _ := hookServer(t)
	s.HookTable = nil
	_, err := runHook(s, asRole(pki.RoleAdmin), &hookv1.RunRequest{Hook: "echo"})
	if reasonOf(err) != reason.HookArgs || !strings.Contains(err.Error(), "the image declares no hooks") {
		t.Errorf("without a table: %v", err)
	}
}

func TestHookStagedProgram(t *testing.T) {
	s, _ := stagedServer(t, nil)
	s.Plugins = chalkdtest.Plugins(t, hookFlavor, hookPlugin{chalkdtest.Stub{Name: hookFlavor}})
	r, j := &fixtureRunner{}, &fakeJournal{}
	s.HookRunner, s.HookJournal = r, j.open
	// The running image declares no hooks; the staged one does.
	root := t.TempDir()
	writeTable(t, hookTable(t, nil), filepath.Join(root, "nix/store/x/etc/chalkos"))
	fakeImageSlots(t, s).read = func(_ context.Context, rootHash []byte, read func(imageStore, string) error) error {
		if !bytes.Equal(rootHash, stagedImage) {
			return errors.New("the inactive slot does not hold the image")
		}
		return read(dirStore(root), "/nix/store/x")
	}
	// The hook runs without the lock of the node's changes, which other calls take meanwhile.
	r.script = func(ctx context.Context, p runner.Program, stderr io.Writer) ([]byte, error) {
		if _, err := s.GetConfig(ctx, &nodev1.GetConfigRequest{}); err != nil {
			t.Errorf("GetConfig while a staged hook runs: %v", err)
		}
		return (&fixtureRunner{}).Run(ctx, p, stderr)
	}
	req := &hookv1.RunRequest{Hook: "echo", Staged: true, Args: args(t, map[string]any{"message": "hi"})}
	resp, err := runHook(s, asRole(pki.RoleOperator), req)
	if err != nil || resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Fatalf("a staged hook: %v, %v", resp, err)
	}
	calls := r.programs()
	if len(calls) != 1 || calls[0].Store != dirStore(root).Dir() {
		t.Errorf("programs %+v", calls)
	}
	r.script = nil
	// A staged built-in runs the staged image's chalkd as a program.
	req.Hook = "builtin-echo"
	if _, err := runHook(s, asRole(pki.RoleOperator), req); err == nil {
		t.Error("the fixture ran as the staged chalkd")
	}
	if calls := r.programs(); len(calls) != 2 || !slices.Equal(calls[1].Argv, []string{"/nix/store/x/sw/bin/chalkd", "hooks", "run", "--flavor", hookFlavor}) || calls[1].Store != dirStore(root).Dir() {
		t.Errorf("the staged built-in: %+v", calls[len(calls)-1])
	}
	// Without a staged image.
	s2, _, _ := hookServer(t)
	if _, err := runHook(s2, asRole(pki.RoleOperator), req); codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "no image is staged") {
		t.Errorf("without a staged image: %v", err)
	}
}

// writeTable writes the table as hooks.json into dir and returns its path.
func writeTable(t *testing.T, table *hook.Table, dir string) string {
	t.Helper()
	data, err := json.Marshal(table)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, hook.TableFile)
	write(t, path, string(data))
	return path
}

// A staged call is fenced whatever the running image's hook of its name does: its hook is the
// staged image's.
func TestStagedHookFenced(t *testing.T) {
	s, _ := stagedServer(t, nil)
	s.Plugins = chalkdtest.Plugins(t, hookFlavor, hookPlugin{chalkdtest.Stub{Name: hookFlavor}})
	s.HookRunner, s.HookJournal = &fixtureRunner{}, (&fakeJournal{}).open
	// echo reads in the running image and writes in the staged one.
	s.HookTable = hookTable(t, nil)
	root := t.TempDir()
	writeTable(t, hookTable(t, func(schemas map[string]*hookv1.HookSchema) {
		schemas["echo"].Effect = hookv1.HookSchema_EFFECT_WRITE
	}), filepath.Join(root, "nix/store/x/etc/chalkos"))
	fakeImageSlots(t, s).read = func(_ context.Context, _ []byte, read func(imageStore, string) error) error {
		return read(dirStore(root), "/nix/store/x")
	}
	c := newCreds(t)
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleOperator])
	if err := fence(fencedCtx("lab/5"), conn); err != nil {
		t.Fatal(err)
	}
	hooks := hookv1connect.NewHookServiceClient(conn.RPC())
	req := &hookv1.RunRequest{Hook: "echo", Staged: true, Run: "r", Step: "s", Args: args(t, map[string]any{"message": "hi"})}
	if _, err := hooks.Run(context.Background(), req); reasonOf(err) != reason.FenceRequired {
		t.Errorf("a staged write hook without a token: %v", err)
	}
	if resp, err := hooks.Run(fencedCtx("lab/5"), req); err != nil || resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("with the node's token: %v, %v", resp, err)
	}
	// The running image's read hook stays unfenced.
	req.Staged = false
	if _, err := hooks.Run(context.Background(), req); err != nil {
		t.Errorf("the running image's read hook without a token: %v", err)
	}
}

// TestWriteHookWaitsForADelivery: a write hook runs under the node's change lock. While a delivery
// holds it, the call answers RETRY without running the hook or recording a result; a read hook
// runs all the same.
func TestWriteHookWaitsForADelivery(t *testing.T) {
	s, r, _ := hookServer(t)
	s.mu.Lock()
	release := s.muBy.hold("a config delivery")
	settle := &hookv1.RunRequest{Hook: "settle", Run: "r1", Step: "s1", Attempt: 2}
	resp, err := runHook(s, asRole(pki.RoleOperator), settle)
	if err != nil || resp.Result != hookv1.RunResponse_RESULT_RETRY || resp.RetryAfter.AsDuration() <= 0 || !strings.Contains(resp.Message, "a config delivery") {
		t.Errorf("a write hook during a delivery: %v, %v", resp, err)
	}
	if len(r.programs()) != 0 {
		t.Error("the write hook ran during a delivery")
	}
	if recorded, _, err := s.hookResult("r1", "s1"); err != nil || recorded != nil {
		t.Errorf("a result was recorded: %v, %v", recorded, err)
	}
	if _, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "echo", Args: args(t, map[string]any{"message": "hi"})}); err != nil {
		t.Errorf("a read hook during a delivery: %v", err)
	}
	release()
	s.mu.Unlock()
	if resp, err := runHook(s, asRole(pki.RoleOperator), settle); err != nil || resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("the write hook after the delivery: %v, %v", resp, err)
	}
}

// A program hook granted materials gets a directory of their copies, and the node's certificate
// for node, which its unit loads as credentials; a hook granted none gets no directory.
func TestHookMaterials(t *testing.T) {
	s, r, _ := hookServer(t)
	c := newCreds(t)
	s.Loader.NodeCertificate = filepath.Join(nodeCertificateDir(t, c), NodeCertificateFile)
	if err := materials.Write(materialsDir(s.Paths.StateDir), labMaterials(t, false, "n1")); err != nil {
		t.Fatal(err)
	}
	e := s.HookTable.Hooks["echo"]
	e.Materials = []string{"ca", materials.Node}
	s.HookTable.Hooks["echo"] = e
	if _, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "echo", Args: args(t, map[string]any{"message": "hi"})}); err != nil {
		t.Fatal(err)
	}
	if _, err := runHook(s, asRole(pki.RoleOperator), &hookv1.RunRequest{Hook: "refuse"}); err != nil {
		t.Fatal(err)
	}
	calls := r.programs()
	dir := filepath.Join(s.Loader.RunDir, "hooks", "materials", "echo")
	if calls[0].Materials != dir || calls[1].Materials != "" {
		t.Fatalf("materials %q and %q", calls[0].Materials, calls[1].Materials)
	}
	for _, file := range []string{"ca.cert.pem", "node.cert.pem", "node.key.pem"} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}
