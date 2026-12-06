package simnode

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// Table is the hooks.json of a flavor's hooks, as an image's hook program describes them, for New,
// a Node's own Hooks or an Image. Each hook runs with the reader role; its schema is the handler's.
func Table(t testing.TB, flavor string, hooks ...hook.Handler) []byte {
	t.Helper()
	entries := map[string]any{}
	for _, h := range hooks {
		s, err := protojson.Marshal(h.Schema())
		if err != nil {
			t.Fatal(err)
		}
		entries[h.Name()] = map[string]any{"program": []string{"/nix/store/aaaa-" + flavor + "-hooks/bin/hooks"}, "role": hook.RoleReader, "schema": json.RawMessage(s)}
	}
	data, err := json.Marshal(map[string]any{"apiVersion": hook.TableAPIVersion, "flavor": flavor, "hooks": entries})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// hookService is a node's HookService: each hook answers from the node's script, a hook that
// gives facts with the node's HookFacts of it, else its Facts. As chalkd, a write hook's final
// result is kept by run and step and answered again, replayed, to a call of the same step, which
// does not run the hook.
type hookService struct{ n *Node }

func (s hookService) Run(ctx context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	n, unlock := s.n, s.n.c.Lock()
	defer func() { unlock() }()
	c := n.c
	// The node runs the hooks of the image it runs, or with staged of the one it keeps staged; an
	// image of another flavor than the cluster's has none.
	_, hooks := n.running()
	if req.Staged {
		// A staged call is fenced, whatever its hook does, as chalkd fences it: it holds the
		// inactive slot while it runs.
		if err := n.fenced(ctx); err != nil {
			return nil, err
		}
		if n.Staged == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, "no image is staged in the inactive slot")
		}
		hooks = n.StagedHooks
	}
	var table *hook.Table
	if hooks != nil {
		t, err := c.parse(hooks)
		if err != nil {
			return nil, err
		}
		table = t
	}
	if table == nil {
		return nil, reasonError(connect.CodeInvalidArgument, reason.HookArgs, "the image declares no hooks")
	}
	_, schema, ok := table.Hook(req.Hook)
	if !ok {
		return nil, reasonError(connect.CodeInvalidArgument, reason.HookArgs, fmt.Sprintf("no hook %s", req.Hook))
	}
	write := schema.Effect == hookv1.HookSchema_EFFECT_WRITE
	key := [2]string{req.Run, req.Step}
	if write {
		if err := n.fenced(ctx); err != nil {
			return nil, err
		}
		if recorded, ok := n.results[key]; ok {
			c.record(Event{Kind: KindHook, Node: n.Name, Executor: executorOf(ctx), Hook: req.Hook, Replayed: true, Attempt: req.Attempt, Result: strings.TrimPrefix(recorded.Result.String(), "RESULT_")})
			resp := proto.Clone(recorded).(*hookv1.RunResponse)
			resp.Replayed = true
			return resp, nil
		}
	}
	script := n.Script[req.Hook]
	answer := "OK"
	if a, ok := c.answer(Call{Node: n.Name, Hook: req.Hook, Target: req.Target, Executor: executorOf(ctx), Staged: req.Staged, Attempt: req.Attempt, Args: req.Args.AsMap()}); ok {
		answer = a
	} else if len(script) > 0 {
		answer = script[min(n.answered[req.Hook], len(script)-1)]
	}
	n.answered[req.Hook]++
	e := Event{Kind: KindHook, Node: n.Name, Executor: executorOf(ctx), Hook: req.Hook, Staged: req.Staged, Target: req.Target, Attempt: req.Attempt, Result: answer}
	if write && n.fence != nil {
		e.Fence = n.fence.Generation
	}
	if len(req.Args.GetFields()) > 0 {
		data, _ := json.Marshal(req.Args.AsMap())
		e.Args = string(data)
	}
	c.record(e)
	if answer == "HANG" {
		// The node never answers: the call ends with the caller's, with the code connect gives
		// ctx's error, deadline_exceeded once the call's deadline ran out, as chalkd's does.
		unlock()
		<-ctx.Done()
		unlock = c.Lock()
		return nil, ctx.Err()
	}
	resp, err := ParseAnswer(answer, table.Flavor)
	if err != nil {
		return nil, err
	}
	facts := n.Facts
	if f, ok := n.HookFacts[req.Hook]; ok {
		facts = f
	}
	if resp.Result == hookv1.RunResponse_RESULT_OK && facts != nil && hookFacts(schema) {
		if resp.Facts, err = structpb.NewStruct(maps.Clone(facts)); err != nil {
			return nil, err
		}
	}
	if write && req.Run != "" && resp.Result != hookv1.RunResponse_RESULT_RETRY {
		n.results[key] = resp
	}
	if c.OnCall != nil {
		c.OnCall(req.Hook, n.Name)
	}
	return resp, nil
}

// hookFacts reports whether the hook's schema declares facts.
func hookFacts(s *hookv1.HookSchema) bool {
	return len(s.GetFacts().GetFields()["properties"].GetStructValue().GetFields()) > 0
}

// ParseAnswer reads a script's answer: "OK [message]", "RETRY [<delay> [message]]", "DENIED
// <REASON> [message]", a reason without a domain in the flavor's, or "FAILED [message]", which
// is the error chalkd gives a failed hook. rotationtest's nodes answer from scripts with it too.
func ParseAnswer(answer, flavor string) (*hookv1.RunResponse, error) {
	word, rest, _ := strings.Cut(answer, " ")
	switch word {
	case "OK":
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Message: rest}, nil
	case "RETRY":
		if rest == "" {
			return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_RETRY}, nil
		}
		delay, msg, _ := strings.Cut(rest, " ")
		d, err := time.ParseDuration(delay)
		if err != nil {
			return nil, fmt.Errorf("script answer %q: %w", answer, err)
		}
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_RETRY, RetryAfter: durationpb.New(d), Message: msg}, nil
	case "DENIED":
		name, msg, _ := strings.Cut(rest, " ")
		domain := flavor
		if d, r, ok := strings.Cut(name, "/"); ok {
			domain, name = d, r
		}
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_DENIED, Message: msg, Reason: &nodev1.ReasonDetail{Domain: domain, Reason: name}}, nil
	case "FAILED":
		return nil, reasonError(connect.CodeInternal, reason.HookFailed, "hook failed: "+rest)
	}
	return nil, fmt.Errorf("script answer %q is not OK, RETRY, DENIED or FAILED", answer)
}

func reasonError(code connect.Code, r reason.Reason, msg string) error {
	detail, err := client.NewReasonDetail(r, nil)
	if err != nil {
		return connect.NewError(code, msg)
	}
	return connect.NewError(code, msg).WithDetail(detail)
}
