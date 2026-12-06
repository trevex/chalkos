// Package hookcall calls one hook of a node's HookService and turns its answer into a result and
// errors a caller can act on: chalkctl's node hook and a flavor's operations share it.
package hookcall

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// Request is a call: the RunRequest's fields a caller sets.
type Request struct {
	Hook, Cluster, Run, Step, Target, CallID string
	Args                                     *structpb.Struct
	// Attempt counts the caller's asks of the step from 1; 0 sends 1.
	Attempt uint32
	Staged  bool
}

// Answer is an OK answer.
type Answer struct {
	Facts    map[string]any
	Message  string
	Replayed bool
	CallID   string
}

// Denied is a DENIED answer: the hook's reason, as "domain/NAME", and its message.
type Denied struct {
	Hook, Reason, Message string
}

func (d *Denied) Error() string {
	return fmt.Sprintf("%s denied it: %s: %s", d.Hook, d.Reason, d.Message)
}

// Done reports whether the denial's reason is one of done, by full reason or by name alone.
func (d *Denied) Done(done []string) bool {
	_, name, _ := strings.Cut(d.Reason, "/")
	return slices.Contains(done, d.Reason) || slices.Contains(done, name)
}

// Retry is a RETRY answer: the delay the hook asked for, and its message.
type Retry struct {
	Hook    string
	After   time.Duration
	Message string
}

func (r *Retry) Error() string {
	return fmt.Sprintf("%s answered RETRY in %s: %s", r.Hook, r.After, r.Message)
}

// Failed is a hook that failed rather than answered, or was called wrong: chalkd's HOOK_FAILED
// or HOOK_ARGS error, whose message carries the hook's last log lines. Calling it again fails
// the same way.
type Failed struct {
	Hook string
	Err  error
}

func (f *Failed) Error() string { return f.Err.Error() }
func (f *Failed) Unwrap() error { return f.Err }

// Call runs the hook on conn. An OK answer is the Answer; DENIED, RETRY and a failed hook are a
// *Denied, *Retry or *Failed error; any other error is the call's, which may not have reached the
// node.
func Call(ctx context.Context, conn *client.Conn, r Request) (*Answer, error) {
	resp, err := hookv1connect.NewHookServiceClient(conn.RPC()).Run(client.Unbounded(ctx), &hookv1.RunRequest{
		Hook: r.Hook, Cluster: r.Cluster, Run: r.Run, Step: r.Step, Target: r.Target, Args: r.Args,
		Attempt: max(r.Attempt, 1), Staged: r.Staged, CallId: r.CallID,
	})
	if err != nil {
		if client.IsReason(err, reason.HookFailed) || client.IsReason(err, reason.HookArgs) {
			return nil, &Failed{Hook: r.Hook, Err: err}
		}
		return nil, err
	}
	switch resp.Result {
	case hookv1.RunResponse_RESULT_OK:
		facts := resp.Facts.AsMap()
		return &Answer{Facts: facts, Message: resp.Message, Replayed: resp.Replayed, CallID: resp.CallId}, nil
	case hookv1.RunResponse_RESULT_RETRY:
		return nil, &Retry{Hook: r.Hook, After: resp.RetryAfter.AsDuration(), Message: resp.Message}
	case hookv1.RunResponse_RESULT_DENIED:
		return nil, &Denied{Hook: r.Hook, Reason: resp.Reason.GetDomain() + "/" + resp.Reason.GetReason(), Message: resp.Message}
	}
	return nil, fmt.Errorf("%s answered %s", r.Hook, resp.Result)
}

// Describe writes the arguments as "name: value" pairs in name order, each value as JSON, and
// "(credential)" for one the hook's schema marks as a credential, at any depth its JSON pointers
// name, with * for every element or key.
func Describe(args map[string]any, schema *hookv1.HookSchema) string {
	hidden := Redact(args, schema)
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(hidden)) {
		parts = append(parts, name+": "+jsonText(hidden[name]))
	}
	return strings.Join(parts, ", ")
}

// credentialText stands for a credential's value.
const credentialText = "(credential)"

// Redact is a copy of args with every value the schema marks as a credential replaced.
func Redact(args map[string]any, schema *hookv1.HookSchema) map[string]any {
	out, _ := redact(map[string]any{"args": args}, schema.GetCredentials()).(map[string]any)
	hidden, _ := out["args"].(map[string]any)
	return hidden
}

// redact copies v with the values at each pointer replaced.
func redact(v any, pointers []string) any {
	v = schema.DeepCopy(v)
	for _, p := range pointers {
		parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
		v = hide(v, parts)
	}
	return v
}

func hide(v any, path []string) any {
	if len(path) == 0 {
		if v == nil {
			return nil
		}
		return credentialText
	}
	key := strings.ReplaceAll(strings.ReplaceAll(path[0], "~1", "/"), "~0", "~")
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if key == "*" || k == key {
				v[k] = hide(e, path[1:])
			}
		}
	case []any:
		for i, e := range v {
			if key == "*" || fmt.Sprint(i) == key {
				v[i] = hide(e, path[1:])
			}
		}
	}
	return v
}

func jsonText(v any) string {
	if s, ok := v.(string); ok && s == credentialText {
		return s
	}
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(data)
}
