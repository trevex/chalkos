package chalkd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/hook/runner"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/reason"
)

// hookService serves HookService on the node.
type hookService struct{ s *Server }

// changeRetry is when a write hook's caller asks again while a change of the node holds its lock.
const changeRetry = 5 * time.Second

// callIDs are the call IDs a caller may choose.
var callIDs = regexp.MustCompile(`^[0-9a-f]{8,32}$`)

// Run runs one hook: it checks the caller's role against the hook's, finds a write hook's
// recorded result, validates the arguments, runs the hook, validates its answer, and
// records a write hook's final result before it answers. A staged call reads the staged image's
// hook table and runs its hook from that image's store.
func (h hookService) Run(ctx context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	s := h.s
	if req.CallId != "" && !callIDs.MatchString(req.CallId) {
		return nil, rpc.ReasonWith(connect.CodeInvalidArgument, reason.HookArgs, map[string]string{"hook": req.Hook}, "the call ID %q is not 8 to 32 lower-case hex digits", req.CallId)
	}
	if !req.Staged {
		return s.runHookOf(ctx, req, s.HookTable, "", "")
	}
	var resp *hookv1.RunResponse
	err := s.withStagedHooks(ctx, func(table *hook.Table, store, system string) error {
		var err error
		resp, err = s.runHookOf(ctx, req, table, store, system)
		return err
	})
	return resp, err
}

// runHookOf runs the hook req names from table. store and system are the staged image's store
// and NixOS system for a staged call, empty otherwise.
func (s *Server) runHookOf(ctx context.Context, req *hookv1.RunRequest, table *hook.Table, store, system string) (*hookv1.RunResponse, error) {
	entry, schema, ok := table.Hook(req.Hook)
	if !ok {
		return nil, rpc.ReasonWith(connect.CodeInvalidArgument, reason.HookArgs, map[string]string{"hook": req.Hook}, "%s", noHook(table, req.Hook))
	}
	if err := hookRole(ctx, req.Hook, pki.Role(entry.Role)); err != nil {
		return nil, err
	}
	write := schema.Effect == hookv1.HookSchema_EFFECT_WRITE
	if write {
		if err := checkResultKey(req.Run, req.Step); err != nil {
			return nil, rpc.ReasonWith(connect.CodeInvalidArgument, reason.HookArgs, map[string]string{"hook": req.Hook}, "write hook %s: %v", req.Hook, err)
		}
		if err := rpc.FenceStill(ctx); err != nil {
			return nil, err
		}
		// The step is the call's from finding its result until the new one is recorded, so two
		// calls of one step do not both run the hook.
		release, err := s.hookSteps.reserve(ctx, req.Run, req.Step)
		if err != nil {
			return nil, err
		}
		defer release()
		recorded, by, err := s.hookResult(req.Run, req.Step)
		if err != nil {
			return nil, rpc.Errorf(connect.CodeInternal, "read the recorded result of step %s of run %s: %v", req.Step, req.Run, err)
		}
		if recorded != nil {
			if by != req.Hook {
				return nil, rpc.ReasonWith(connect.CodeInvalidArgument, reason.HookArgs, map[string]string{"hook": req.Hook}, "step %s of run %s holds the result of hook %s, not of %s", req.Step, req.Run, by, req.Hook)
			}
			recorded.Replayed = true
			return recorded, nil
		}
	}
	if err := s.checkSchema(table, req.Hook, "args", schema.Args, req.Args); err != nil {
		return nil, rpc.ReasonWith(connect.CodeInvalidArgument, reason.HookArgs, map[string]string{"hook": req.Hook}, "hook %s: its arguments: %v", req.Hook, err)
	}
	// A write hook runs under the node's change lock, so no delivery changes the node under it.
	// While one holds the lock, the caller asks again, as for any RETRY; nothing is recorded.
	if write {
		if !s.mu.TryLock() {
			return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_RETRY, RetryAfter: durationpb.New(changeRetry),
				Message: fmt.Sprintf("the node is busy with %s", s.runningChange())}, nil
		}
		defer s.mu.Unlock()
		defer s.muBy.hold("write hook " + req.Hook)()
	}
	callID := cmp.Or(req.CallId, newCallID())
	c := hookCall{s: s, req: req, table: table, entry: entry, schema: schema, store: store, system: system, id: callID, self: s.NodeName(), peer: s.hookPeer(ctx)}
	resp, err := c.run(ctx)
	if notStarted, ok := errors.AsType[*notStartedError](err); ok {
		return nil, notStarted.err
	}
	if err != nil {
		return nil, rpc.ReasonWith(connect.CodeInternal, reason.HookFailed, map[string]string{"hook": req.Hook, "callId": callID}, "hook %s failed: %v", req.Hook, err)
	}
	resp.CallId = callID
	if write && resp.Result != hookv1.RunResponse_RESULT_RETRY {
		if err := s.recordHookResult(req.Hook, req.Run, req.Step, resp); err != nil {
			return nil, rpc.Errorf(connect.CodeInternal, "record the result of hook %s: %v", req.Hook, err)
		}
	}
	return resp, nil
}

// RunNodeHealthHook runs a node health hook of the running image on this node, the node named
// node, as Run runs a read hook but without a caller: the boot's health check calls it before
// fleet tools reach the node. Its run is boot-<boot ID>, its step health/<node>/<hook>. quiet
// leaves an OK answer's line out of the journal, as Status's frequent checks ask.
func (s *Server) RunNodeHealthHook(ctx context.Context, node string, h NodeHook, quiet bool) (*hookv1.RunResponse, error) {
	table := s.HookTable
	entry, schema, ok := table.Hook(h.Name)
	if !ok {
		return nil, errors.New(noHook(table, h.Name))
	}
	if err := s.checkSchema(table, h.Name, "args", schema.Args, h.Args); err != nil {
		return nil, fmt.Errorf("its arguments: %w", err)
	}
	req := &hookv1.RunRequest{Hook: h.Name, Run: "boot-" + s.bootID(), Step: "health/" + node + "/" + h.Name, Target: node, Args: h.Args}
	c := hookCall{s: s, req: req, table: table, entry: entry, schema: schema, id: newCallID(), self: node, quietOK: quiet}
	resp, err := c.run(ctx)
	if err != nil {
		return nil, err
	}
	resp.CallId = c.id
	return resp, nil
}

// stepReservations are the write hooks' runs and steps that calls hold.
type stepReservations struct {
	mu   sync.Mutex
	held map[[2]string]chan struct{}
}

// reserve waits until no other call holds the run's step, or ctx ends, and holds it until release.
func (r *stepReservations) reserve(ctx context.Context, run, step string) (release func(), err error) {
	key := [2]string{run, step}
	for {
		r.mu.Lock()
		held, busy := r.held[key]
		if !busy {
			if r.held == nil {
				r.held = map[[2]string]chan struct{}{}
			}
			done := make(chan struct{})
			r.held[key] = done
			r.mu.Unlock()
			return func() {
				r.mu.Lock()
				delete(r.held, key)
				r.mu.Unlock()
				close(done)
			}, nil
		}
		r.mu.Unlock()
		select {
		case <-held:
		case <-ctx.Done():
			// A call whose deadline ran out says so, as the caller's client reads it as no answer.
			code := connect.CodeCanceled
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				code = connect.CodeDeadlineExceeded
			}
			return nil, rpc.Errorf(code, "wait for another call of step %s of run %s: %w", step, run, ctx.Err())
		}
	}
}

// notStartedError is why a hook did not start: its call's fence no longer holds.
type notStartedError struct{ err error }

func (e *notStartedError) Error() string { return e.err.Error() }

// noHook says why a table has no hook called name.
func noHook(table *hook.Table, name string) string {
	if table == nil || len(table.Hooks) == 0 {
		return "the image declares no hooks"
	}
	return fmt.Sprintf("the image declares no hook %s; it declares %s", name, strings.Join(slices.Sorted(maps.Keys(table.Hooks)), ", "))
}

// hookPeer is the verified client of the call as a hook is told of it; nil without one, as on the
// console. A node peer's cluster is the node's own, which the call's admission checked.
func (s *Server) hookPeer(ctx context.Context) *hookv1.Peer {
	cert := rpc.Peer(ctx)
	if cert == nil {
		return nil
	}
	role, _ := ctx.Value(roleKey{}).(pki.Role)
	p := &hookv1.Peer{Role: string(role), CommonName: cert.Subject.CommonName, DnsNames: cert.DNSNames, Fingerprint: pki.Fingerprint(cert.Raw)}
	for _, ip := range cert.IPAddresses {
		p.IpAddresses = append(p.IpAddresses, ip.String())
	}
	if role == pki.RoleNode && s.Certificate != nil {
		p.Cluster = s.Certificate.Cluster()
	}
	return p
}

// hookRole refuses a caller without the role the hook needs: a node peer reaches only hooks of
// the node role, and only it does. The console, which runs as root, passes.
func hookRole(ctx context.Context, name string, need pki.Role) error {
	if onConsole(ctx) {
		return nil
	}
	if role, _ := ctx.Value(roleKey{}).(pki.Role); !role.Allows(need) {
		return rpc.Errorf(connect.CodePermissionDenied, "hook %s needs the %s role", name, need)
	}
	return nil
}

// readHook reports whether req calls a hook of the running image's table that reads alone, or a
// hook the table lacks, which Run refuses: the authorizer admits both unfenced. A staged call is
// always fenced: its hook is the staged image's, whose effect the authorizer does not read.
func (s *Server) readHook(req any) bool {
	r, ok := req.(*hookv1.RunRequest)
	if !ok || r.Staged {
		return false
	}
	_, schema, ok := s.HookTable.Hook(r.Hook)
	return !ok || schema.Effect == hookv1.HookSchema_EFFECT_READ
}

// hookFenceRole refuses a fenced call whose caller lacks the hook's role before the authorizer
// admits its token, so a caller that may not run the hook cannot raise the node's fence with it.
// A staged call needs the operator role, as the authorizer does not read the staged image's table;
// Run checks the staged hook's own role as well.
func (s *Server) hookFenceRole(ctx context.Context, req any) error {
	r, ok := req.(*hookv1.RunRequest)
	if !ok {
		return nil
	}
	need := pki.RoleOperator
	if entry, _, ok := s.HookTable.Hook(r.Hook); ok && !r.Staged {
		need = pki.Role(entry.Role)
	}
	return hookRole(ctx, r.Hook, need)
}

// withStagedHooks calls f with the hook table, store and NixOS system of the image staged in the
// inactive slot. It holds the lock of upgrades for the call, so the inactive slot stays as it is,
// and the lock of the node's changes only while it finds the image and mounts its store: the hook
// runs while other calls change the node.
func (s *Server) withStagedHooks(ctx context.Context, f func(table *hook.Table, store, system string) error) error {
	if !s.upgrading.TryLock() {
		return rpc.Errorf(connect.CodeAborted, "an upgrade, an image rollback or the rollback at a trial's deadline is running; run the staged hook once it ended")
	}
	defer s.upgrading.Unlock()
	defer s.upgradingBy.hold("a staged hook")()
	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	staged, err := s.stagedImage()
	if err != nil {
		return fmt.Errorf("find the staged image: %w", err)
	}
	if staged == nil {
		return rpc.Errorf(connect.CodeFailedPrecondition, "no image is staged in the inactive slot")
	}
	return s.imageSlots().Read(ctx, staged, func(st imageStore, system string) error {
		data, err := st.ReadFile(filepath.Join(system, contract.DefaultDir, hook.TableFile))
		var table *hook.Table
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fmt.Errorf("read the staged image's hooks: %w", err)
		default:
			if table, err = hook.ParseTable(data); err != nil {
				return rpc.Errorf(connect.CodeFailedPrecondition, "the staged image's %w", err)
			}
		}
		// The store stays mounted while s.upgrading is held, which every reader of the inactive
		// slot takes; Read unmounts it under s.mu again.
		s.mu.Unlock()
		locked = false
		defer func() {
			s.mu.Lock()
			locked = true
		}()
		return f(table, st.Dir(), system)
	})
}

// newCallID is a call ID of 16 hex digits.
func newCallID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// hookCall is one call of a hook.
type hookCall struct {
	s      *Server
	req    *hookv1.RunRequest
	table  *hook.Table
	entry  hook.Entry
	schema *hookv1.HookSchema
	// store and system are the staged image's, for a staged call.
	store, system string
	id            string
	// self is the name of the node the hook runs on.
	self string
	// peer is the client whose call runs the hook; nil on the console and for chalkd's own calls.
	peer *hookv1.Peer
	// quietOK leaves an OK answer's line out of the journal.
	quietOK bool
}

// maxCallLines bounds the log lines chalkd writes to the journal of one call.
const maxCallLines = 2000

// run runs the hook and checks its answer. Each line the hook logs goes to the journal as it
// comes, as the hook wrote it, and the answer follows in a line of its own.
func (c hookCall) run(ctx context.Context) (*hookv1.RunResponse, error) {
	emit := c.s.hookJournal(map[string]string{
		"CHALKOS_CALL_ID": c.id,
		"CHALKOS_FLAVOR":  c.table.Flavor,
		"CHALKOS_HOOK":    c.req.Hook,
		"CHALKOS_METHOD":  hookv1.ProgramRequest_METHOD_RUN.String(),
		"CHALKOS_ATTEMPT": strconv.FormatUint(uint64(c.req.Attempt), 10),
	})
	log := callLog{emit: emit, prefix: fmt.Sprintf("%s attempt %d: ", c.req.Hook, c.req.Attempt)}
	lines := &runner.Lines{Emit: log.add}
	resp, err := c.answer(ctx, lines)
	lines.Close()
	if _, ok := errors.AsType[*notStartedError](err); ok {
		return nil, err
	}
	if err != nil {
		msg := err.Error()
		emit(runner.Line{Priority: 3, Message: c.req.Hook + " failed: " + msg})
		if len(log.tail) > 0 {
			msg += "; its last log lines:\n  " + strings.Join(log.tail, "\n  ")
		}
		return nil, errors.New(msg)
	}
	if resp.Result == hookv1.RunResponse_RESULT_DENIED {
		resp.LogTail = log.tail
	}
	if !c.quietOK || resp.Result != hookv1.RunResponse_RESULT_OK {
		emit(runner.Line{Priority: 6, Message: fmt.Sprintf("%s answered %s: %s", c.req.Hook, resp.Result, resp.Message)})
	}
	return resp, nil
}

// callLog passes a call's log lines to the journal with the call's prefix, at most maxCallLines of
// them, and keeps the last runner.TailLines for the answer.
type callLog struct {
	emit   func(runner.Line)
	prefix string
	n      int
	tail   []string
}

func (l *callLog) add(line runner.Line) {
	if len(l.tail) == runner.TailLines {
		l.tail = slices.Delete(l.tail, 0, 1)
	}
	l.tail = append(l.tail, line.Message)
	l.n++
	switch {
	case l.n <= maxCallLines:
		line.Message = l.prefix + line.Message
		l.emit(line)
	case l.n == maxCallLines+1:
		l.emit(runner.Line{Priority: 4, Message: fmt.Sprintf("chalkos: the hook logged more than %d lines; the rest are dropped", maxCallLines)})
	}
}

// answer runs the hook within its timeout and checks its answer against its schema. It checks the
// call's fence once more just before the hook starts, as fence admission orders it: a newer token
// admitted until then keeps the hook from starting, with a *notStartedError.
func (c hookCall) answer(ctx context.Context, lines io.Writer) (*hookv1.RunResponse, error) {
	timeout := c.schema.Timeout.AsDuration()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	preq := &hookv1.ProgramRequest{
		ApiVersion: hook.APIVersion,
		Method:     hookv1.ProgramRequest_METHOD_RUN,
		CallId:     c.id,
		Deadline:   timestamppb.New(deadline),
		Run:        c.req,
		Self:       c.self,
		Peer:       c.peer,
	}
	if err := rpc.FenceStill(ctx); err != nil {
		return nil, &notStartedError{err}
	}
	var resp *hookv1.RunResponse
	var err error
	if c.entry.Builtin && c.store == "" {
		resp, err = c.builtin(ctx, preq, lines)
	} else {
		resp, err = c.program(ctx, preq, timeout, lines)
	}
	// An answer after the deadline is no answer, even one of success.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("it ran longer than its timeout %s", timeout)
	}
	if err != nil {
		return nil, err
	}
	return resp, c.check(resp)
}

// builtin runs a built-in hook of the active plugin in chalkd's process; it logs to lines as a
// program logs to its standard error.
func (c hookCall) builtin(ctx context.Context, preq *hookv1.ProgramRequest, lines io.Writer) (*hookv1.RunResponse, error) {
	var handler *hook.Handler
	if p, ok := flavor.Active[flavor.Hooks](c.s.Plugins); ok {
		hooks := p.Hooks()
		if i := slices.IndexFunc(hooks, func(h hook.Handler) bool { return h.Name() == c.req.Hook }); i >= 0 {
			handler = &hooks[i]
		}
	}
	if handler == nil {
		return nil, fmt.Errorf("chalkd has no built-in hook %s for the %s flavor", c.req.Hook, c.table.Flavor)
	}
	r := c.req
	deadline := preq.Deadline.AsTime()
	return handler.Run(ctx, hook.Call{ID: c.id, Hook: r.Hook, Cluster: r.Cluster, Run: r.Run, Step: r.Step,
		Target: r.Target, Self: preq.Self, Attempt: r.Attempt, Staged: r.Staged, Deadline: deadline,
		Peer: preq.Peer, Log: slog.New(slog.NewJSONHandler(lines, nil))}, r.Args)
}

// program runs a hook program, or a staged image's built-in hook through that image's chalkd, as
// a transient unit.
func (c hookCall) program(ctx context.Context, preq *hookv1.ProgramRequest, timeout time.Duration, stderr io.Writer) (*hookv1.RunResponse, error) {
	argv := c.entry.Program
	if c.entry.Builtin {
		// A staged image's built-in hooks are its own chalkd's.
		argv = []string{filepath.Join(c.system, "sw/bin/chalkd"), "hooks", "run", "--flavor", c.table.Flavor}
	}
	stdin, err := protojson.Marshal(preq)
	if err != nil {
		return nil, err
	}
	r := c.req
	materials, err := c.s.grantHookMaterials(c.table, r.Hook)
	if err != nil {
		return nil, fmt.Errorf("grant the hook its materials: %w", err)
	}
	out, err := c.s.hookRunner().Run(ctx, runner.Program{
		Name: r.Hook, CallID: c.id, Argv: argv, Sandbox: c.entry.Sandbox, Store: c.store, Timeout: timeout, Stdin: stdin, Materials: materials,
		Env: map[string]string{
			"CHALKOS_CALL_ID": c.id,
			"CHALKOS_FLAVOR":  c.table.Flavor,
			"CHALKOS_HOOK":    r.Hook,
			"CHALKOS_RUN":     r.Run,
			"CHALKOS_STEP":    r.Step,
			"CHALKOS_ATTEMPT": strconv.FormatUint(uint64(r.Attempt), 10),
		},
	}, stderr)
	if err != nil {
		return nil, err
	}
	return decodeProgramResponse(out)
}

// decodeProgramResponse reads the one ProgramResponse a program printed, with a RunResponse.
func decodeProgramResponse(out []byte) (*hookv1.RunResponse, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	var doc json.RawMessage
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("it printed no response")
		}
		return nil, fmt.Errorf("its response: %w", err)
	}
	if len(bytes.TrimSpace(out[dec.InputOffset():])) > 0 {
		return nil, errors.New("it printed more than one JSON document")
	}
	var resp hookv1.ProgramResponse
	if err := protojson.Unmarshal(doc, &resp); err != nil {
		return nil, fmt.Errorf("its response: %w", err)
	}
	if resp.GetRun() == nil {
		return nil, errors.New("its response holds no run")
	}
	return resp.GetRun(), nil
}

// check refuses an answer its schema does not allow, and gives a reason without a domain the
// flavor's.
func (c hookCall) check(resp *hookv1.RunResponse) error {
	switch resp.Result {
	case hookv1.RunResponse_RESULT_UNSPECIFIED:
		return errors.New("it gave no result")
	case hookv1.RunResponse_RESULT_OK:
	case hookv1.RunResponse_RESULT_RETRY:
		if resp.RetryAfter.AsDuration() <= 0 {
			return errors.New("it answered RESULT_RETRY without a delay")
		}
	case hookv1.RunResponse_RESULT_DENIED:
		if resp.Reason == nil {
			return errors.New("it answered RESULT_DENIED without a reason")
		}
		name := resp.Reason.GetReason()
		if d := resp.Reason.GetDomain(); d != "" {
			name = d + "/" + name
		}
		if !slices.Contains(c.schema.Reasons, name) {
			return fmt.Errorf("it denied with %s, which it does not declare (it declares: %s)", name, strings.Join(c.schema.Reasons, ", "))
		}
		if resp.Reason.Domain == "" {
			resp.Reason.Domain = c.table.Flavor
		}
	default:
		return fmt.Errorf("it gave the unknown result %d", resp.Result)
	}
	resp.Replayed, resp.LogTail = false, nil
	if resp.Result == hookv1.RunResponse_RESULT_OK || resp.Facts != nil {
		if err := c.s.checkSchema(c.table, c.req.Hook, "facts", c.schema.Facts, resp.Facts); err != nil {
			return fmt.Errorf("its facts: %w", err)
		}
	}
	return nil
}

// compiledKey names a schema of a hook of the running image's table.
type compiledKey struct{ hook, which string }

// checkSchema validates v, nil standing for an empty object, against the JSON Schema of the hook's
// arguments or facts (which). The running image's schemas are compiled once.
func (s *Server) checkSchema(table *hook.Table, name, which string, schema, v *structpb.Struct) error {
	var compiled *jsonschema.Schema
	key := compiledKey{name, which}
	if cached, ok := s.hookSchemas.Load(key); ok && table == s.HookTable {
		compiled = cached.(*jsonschema.Schema)
	} else {
		var err error
		if compiled, err = compileSchema(schema); err != nil {
			return fmt.Errorf("its schema: %w", err)
		}
		if table == s.HookTable {
			s.hookSchemas.Store(key, compiled)
		}
	}
	value, err := schemaValue(v)
	if err != nil {
		return err
	}
	return compiled.Validate(value)
}

// compileSchema compiles a JSON Schema; no schema is the empty one, which allows anything.
func compileSchema(schema *structpb.Struct) (*jsonschema.Schema, error) {
	doc, err := schemaValue(schema)
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("schema.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("schema.json")
}

// schemaValue is s as jsonschema decodes JSON, with exact numbers; an empty object for nil.
func schemaValue(s *structpb.Struct) (any, error) {
	if s == nil {
		s = &structpb.Struct{}
	}
	data, err := s.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(data))
}

// hookRunner is the runner of hook programs: transient units unless a test replaced it.
func (s *Server) hookRunner() runner.Runner {
	if s.HookRunner != nil {
		return s.HookRunner
	}
	return runner.Systemd{}
}

// hookJournal opens the journal of a call with its fields.
func (s *Server) hookJournal(fields map[string]string) func(runner.Line) {
	if s.HookJournal != nil {
		return s.HookJournal(fields)
	}
	return (&runner.Journal{Identifier: "chalkos-hook", Fields: fields}).Emit
}

// grantHookMaterials copies the materials the hooks of table are granted, from the node's, below
// RunDir/hooks/materials/<hook>, readable by root alone, and returns the directory of the hook
// called name; empty for a hook granted none. Every call grants every hook of the table anew, so
// a hook's copies follow the node's materials and a hook that lost its grant loses its copies.
func (s *Server) grantHookMaterials(table *hook.Table, name string) (string, error) {
	grants := map[string][]string{}
	for hookName, e := range table.Hooks {
		if len(e.Materials) > 0 {
			grants[hookName] = e.Materials
		}
	}
	if len(grants[name]) == 0 {
		return "", nil
	}
	runDir := filepath.Join(s.Loader.RunDir, "hooks")
	s.hookGrants.Lock()
	defer s.hookGrants.Unlock()
	if _, err := materials.Grant(runDir, grants, materialsDir(s.Paths.StateDir), s.Loader.NodeFiles); err != nil {
		return "", err
	}
	return materials.GrantDir(runDir, name), nil
}
