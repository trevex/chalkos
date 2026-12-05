// Package hook writes hooks: the gates, actions, facts, health and plan hooks of a flavor's
// orchestration descriptor. A hook program built with Serve answers chalkd's ProgramRequests; a
// flavor plugin of chalkd returns the same Handlers, which chalkd runs in its own process. The
// arguments and facts of a hook are Go structs, whose JSON Schema Describe derives, so a hook's
// interface is written once. The package imports the generated hook API, protobuf and the
// standard library alone, so chalkd and third-party programs link it.
package hook

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
)

// APIVersion is the protocol's version, which every ProgramRequest names.
const APIVersion = "hook.chalkos.dev/v1"

// DefaultTimeout is how long a call of a hook without Timeout may run.
const DefaultTimeout = 30 * time.Second

// Call is what a hook is told about its call.
type Call struct {
	// ID names the call in the journal.
	ID                       string
	Hook, Cluster, Run, Step string
	// Target is the node the hook is about; empty for a cluster-wide hook. Self is the node it
	// runs on.
	Target, Self string
	Attempt      uint32
	Staged       bool
	// Deadline is when the call's answer is of no more use.
	Deadline time.Time
	// Peer is the caller's verified certificate, which chalkd hands its built-in hooks; nil for a
	// program, on the console, and for a built-in hook of a staged image.
	Peer *x509.Certificate
	// Log writes the hook's log lines to the call's log, which chalkd puts in the journal with the
	// call's ID; slog's default logger when nil. A built-in hook logs through it: chalkd's own
	// default logger is not the call's.
	Log *slog.Logger
}

// Result is a hook's answer with facts of type F.
type Result[F any] struct {
	result     hookv1.RunResponse_Result
	retryAfter time.Duration
	message    string
	reason     string
	facts      *F
}

// OK answers that the hook is done, with facts a later step reads.
func OK[F any](facts F, format string, args ...any) Result[F] {
	return Result[F]{result: hookv1.RunResponse_RESULT_OK, message: fmt.Sprintf(format, args...), facts: &facts}
}

// Retry answers that the hook is not done yet: the caller asks again after after, which must be
// positive; a Retry without a delay is the hook's failure.
func Retry[F any](after time.Duration, format string, args ...any) Result[F] {
	return Result[F]{result: hookv1.RunResponse_RESULT_RETRY, retryAfter: after, message: fmt.Sprintf(format, args...)}
}

// Denied answers that the run must not proceed, for reason, one the hook declares with Reasons:
// "NAME", in the flavor's domain, or "domain/NAME".
func Denied[F any](reason, format string, args ...any) Result[F] {
	return Result[F]{result: hookv1.RunResponse_RESULT_DENIED, reason: reason, message: fmt.Sprintf(format, args...)}
}

// Option sets a part of a hook's schema.
type Option func(*hookv1.HookSchema)

// Timeout bounds one call of the hook; DefaultTimeout without.
func Timeout(d time.Duration) Option {
	return func(s *hookv1.HookSchema) { s.Timeout = durationpb.New(d) }
}

// Reasons are the reasons the hook may deny with, as "NAME" or "domain/NAME".
func Reasons(reasons ...string) Option {
	return func(s *hookv1.HookSchema) { s.Reasons = append(s.Reasons, reasons...) }
}

// Handler is a hook: its schema and how it runs.
type Handler struct {
	schema *hookv1.HookSchema
	run    func(ctx context.Context, c Call, args *structpb.Struct) (*hookv1.RunResponse, error)
}

// Name is the hook's name.
func (h Handler) Name() string { return h.schema.GetName() }

// Schema is a copy of the hook's interface, as Describe lists it.
func (h Handler) Schema() *hookv1.HookSchema { return proto.CloneOf(h.schema) }

// Run runs the hook for the call with args, which it decodes into its arguments' type, refusing
// unknown or mistyped fields and nulls the type does not allow. The error is the hook's failure, never a denial: a program exits
// non-zero for it, and chalkd answers HOOK_FAILED.
func (h Handler) Run(ctx context.Context, c Call, args *structpb.Struct) (*hookv1.RunResponse, error) {
	return h.run(ctx, c, args)
}

// Read is a hook that reads alone: a gate, facts, health or plan hook. It is never fenced and its
// results are never cached.
func Read[A, F any](name string, fn func(ctx context.Context, c Call, a A) Result[F], opts ...Option) Handler {
	return handler(name, hookv1.HookSchema_EFFECT_READ, fn, opts)
}

// Write is a hook that may change something: an action. Calls carry a fence, and chalkd keeps its
// final result per run and step, so a repeated call gets it without running the hook again. A
// write hook looks before it acts: chalkd may run it again after a lost answer.
func Write[A, F any](name string, fn func(ctx context.Context, c Call, a A) Result[F], opts ...Option) Handler {
	return handler(name, hookv1.HookSchema_EFFECT_WRITE, fn, opts)
}

func handler[A, F any](name string, effect hookv1.HookSchema_Effect, fn func(context.Context, Call, A) Result[F], opts []Option) Handler {
	argsSchema, argCreds, err := schemaOf(reflect.TypeFor[A](), "/args")
	if err != nil {
		panic(fmt.Sprintf("hook %s: its arguments: %v", name, err))
	}
	factsSchema, factCreds, err := schemaOf(reflect.TypeFor[F](), "/facts")
	if err == nil && len(factCreds) > 0 {
		err = fmt.Errorf("%s is tagged credential, which only arguments may be", factCreds[0])
	}
	if err != nil {
		panic(fmt.Sprintf("hook %s: its facts: %v", name, err))
	}
	s := &hookv1.HookSchema{Name: name, Effect: effect, Args: mustStruct(argsSchema), Facts: mustStruct(factsSchema),
		Timeout: durationpb.New(DefaultTimeout), Credentials: argCreds}
	for _, o := range opts {
		o(s)
	}
	if err := checkSchema(s); err != nil {
		panic(fmt.Sprintf("hook %s: %v", name, err))
	}
	return Handler{schema: s, run: func(ctx context.Context, c Call, args *structpb.Struct) (*hookv1.RunResponse, error) {
		var a A
		// encoding/json decodes a null to the zero value, which the hook cannot tell from a value.
		if err := checkNulls(argsSchema, args.AsMap(), "/args"); err != nil {
			return nil, fmt.Errorf("hook %s: its arguments: %w", name, err)
		}
		if err := decode(args, &a); err != nil {
			return nil, fmt.Errorf("hook %s: its arguments: %w", name, err)
		}
		if c.Log == nil {
			c.Log = slog.Default()
		}
		r := fn(ctx, c, a)
		return r.response(s)
	}}
}

var (
	validName   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	validReason = regexp.MustCompile(`^([a-z0-9]([a-z0-9.-]*[a-z0-9])?/)?[A-Z][A-Z0-9_]*$`)
)

// checkSchema checks what a hook's options set: its name, reasons and timeout.
func checkSchema(s *hookv1.HookSchema) error {
	if !validName.MatchString(s.Name) {
		return fmt.Errorf("the name does not match %s", validName)
	}
	for _, r := range s.Reasons {
		if !validReason.MatchString(r) {
			return fmt.Errorf("the reason %q is neither NAME nor domain/NAME", r)
		}
	}
	if s.Timeout.AsDuration() <= 0 {
		return fmt.Errorf("the timeout %s is not positive", s.Timeout.AsDuration())
	}
	return nil
}

// response is the RunResponse of r, a result of the hook of schema s.
func (r Result[F]) response(s *hookv1.HookSchema) (*hookv1.RunResponse, error) {
	resp := &hookv1.RunResponse{Result: r.result, Message: r.message}
	switch r.result {
	case hookv1.RunResponse_RESULT_RETRY:
		if r.retryAfter <= 0 {
			return nil, fmt.Errorf("hook %s answered RETRY after %s; the delay must be positive", s.Name, r.retryAfter)
		}
		resp.RetryAfter = durationpb.New(r.retryAfter)
	case hookv1.RunResponse_RESULT_DENIED:
		if !slices.Contains(s.Reasons, r.reason) {
			return nil, fmt.Errorf("hook %s denied with %q, which it does not declare (it declares: %s)", s.Name, r.reason, strings.Join(s.Reasons, ", "))
		}
		domain, name, ok := strings.Cut(r.reason, "/")
		if !ok {
			domain, name = "", r.reason
		}
		resp.Reason = &nodev1.ReasonDetail{Domain: domain, Reason: name}
	case hookv1.RunResponse_RESULT_UNSPECIFIED:
		return nil, fmt.Errorf("hook %s gave no result; answer with hook.OK, hook.Retry or hook.Denied", s.Name)
	}
	if r.facts != nil {
		facts, err := toStruct(*r.facts, "/facts")
		if err != nil {
			return nil, fmt.Errorf("hook %s: its facts: %w", s.Name, err)
		}
		resp.Facts = facts
	}
	return resp, nil
}

// Describe is the Description of the hooks, sorted by name, with copies of their schemas. Two
// hooks of one name are a program's bug: it panics.
func Describe(handlers ...Handler) *hookv1.Description {
	d := &hookv1.Description{ApiVersions: []string{APIVersion}}
	seen := map[string]bool{}
	for _, h := range handlers {
		if seen[h.Name()] {
			panic("two hooks are called " + h.Name())
		}
		seen[h.Name()] = true
		d.Hooks = append(d.Hooks, h.Schema())
	}
	slices.SortFunc(d.Hooks, func(a, b *hookv1.HookSchema) int { return strings.Compare(a.Name, b.Name) })
	return d
}

// decode decodes a Struct into v through JSON, refusing fields v lacks.
func decode(s *structpb.Struct, v any) error {
	data, err := s.MarshalJSON()
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// checkNulls refuses a null in v, a JSON value at the pointer at, where its schema s allows none.
// Fields s lacks are left to the decoder, which refuses them.
func checkNulls(s map[string]any, v any, at string) error {
	switch v := v.(type) {
	case nil:
		if t, ok := s["type"].([]string); ok && slices.Contains(t, "null") {
			return nil
		}
		return fmt.Errorf("%s is null, which its type does not allow", at)
	case map[string]any:
		props, _ := s["properties"].(map[string]any)
		for _, k := range slices.Sorted(maps.Keys(v)) {
			e, ok := props[k].(map[string]any)
			if !ok {
				e, ok = s["additionalProperties"].(map[string]any)
			}
			if !ok {
				continue
			}
			if err := checkNulls(e, v[k], at+"/"+pointerEscaper.Replace(k)); err != nil {
				return err
			}
		}
	case []any:
		items, _ := s["items"].(map[string]any)
		for i, e := range v {
			if err := checkNulls(items, e, at+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// toStruct is v, which encoding/json encodes as an object, as a Struct, at the JSON pointer at.
// A Struct holds numbers as float64: an integer it cannot hold exactly is an error, not a
// silently different value.
func toStruct(v any, at string) (*structpb.Struct, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if err := checkIntegers(doc, at); err != nil {
		return nil, err
	}
	s := &structpb.Struct{}
	return s, s.UnmarshalJSON(data)
}

// checkIntegers refuses an integer in v, JSON decoded with UseNumber at the pointer at, that
// float64 does not hold exactly, as some beyond ±2^53.
func checkIntegers(v any, at string) error {
	switch v := v.(type) {
	case json.Number:
		i, ok := new(big.Int).SetString(string(v), 10)
		if !ok {
			return nil
		}
		if _, acc := new(big.Float).SetInt(i).Float64(); acc != big.Exact {
			return fmt.Errorf("%s: %s is an integer the protocol's JSON numbers do not hold exactly; keep it within ±2^53 or give it as a string", at, v)
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if err := checkIntegers(v[k], at+"/"+pointerEscaper.Replace(k)); err != nil {
				return err
			}
		}
	case []any:
		for i, e := range v {
			if err := checkIntegers(e, at+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// mustStruct is a schema as a Struct, through JSON, as structpb.NewStruct takes no []string.
func mustStruct(m map[string]any) *structpb.Struct {
	s, err := toStruct(m, "")
	if err != nil {
		panic(err)
	}
	return s
}
