package chalkd

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// outcome is what a caller of the node API acts on of an answer: the hook's result, its reason,
// whether it was replayed and the delay of a RETRY, or the code and reason of an error.
type outcome struct {
	Result     string
	Reason     string
	Replayed   bool
	RetryAfter string
	Code       string
	ErrReason  string
}

func outcomeOf(resp *hookv1.RunResponse, err error) outcome {
	if err != nil {
		return outcome{Code: connect.CodeOf(err).String(), ErrReason: fmt.Sprint(reasonOf(err))}
	}
	if resp == nil {
		return outcome{}
	}
	o := outcome{Result: resp.Result.String(), Replayed: resp.Replayed}
	if r := resp.Reason; r != nil {
		o.Reason = r.GetDomain() + "/" + r.GetReason()
	}
	if resp.Result == hookv1.RunResponse_RESULT_RETRY {
		o.RetryAfter = resp.RetryAfter.AsDuration().String()
	}
	return o
}

// conformanceCall is a call of the conformance test: the context's fence, "" for none, and the
// request.
type conformanceCall struct {
	name  string
	fence string
	req   *hookv1.RunRequest
}

// conformanceCalls are the calls both nodes answer, in order, after the node took the fence
// lab/6: an unfenced read, a write without a token and with an older one, a write that retries
// and then answers, the same step again, which replays the result, a denial, an unknown hook, and
// a staged call without a token and on a node that stages no image.
var conformanceCalls = []conformanceCall{
	{"read unfenced", "", &hookv1.RunRequest{Hook: "echo", Args: mustStruct(map[string]any{"message": "hi"})}},
	{"write without a token", "", &hookv1.RunRequest{Hook: "settle", Run: "r1", Step: "s1", Attempt: 1}},
	{"write with an older token", "lab/5", &hookv1.RunRequest{Hook: "settle", Run: "r1", Step: "s1", Attempt: 1}},
	{"write that retries", "lab/6", &hookv1.RunRequest{Hook: "settle", Run: "r1", Step: "s1", Attempt: 1}},
	{"write that answers", "lab/6", &hookv1.RunRequest{Hook: "settle", Run: "r1", Step: "s1", Attempt: 2}},
	{"the same step again", "lab/6", &hookv1.RunRequest{Hook: "settle", Run: "r1", Step: "s1", Attempt: 3}},
	{"a denial", "", &hookv1.RunRequest{Hook: "refuse"}},
	{"an unknown hook", "", &hookv1.RunRequest{Hook: "nope"}},
	{"a staged call without a token", "", &hookv1.RunRequest{Hook: "echo", Staged: true, Args: mustStruct(map[string]any{"message": "hi"})}},
	{"a staged call without a staged image", "lab/6", &hookv1.RunRequest{Hook: "echo", Staged: true, Args: mustStruct(map[string]any{"message": "hi"})}},
}

// simScript is what the simulated node answers in place of the fixture's programs: settle retries
// once, as the fixture's does at its first attempt, and refuse denies.
var simScript = map[string][]string{
	"settle": {"RETRY 1s settling, attempt 1", "OK settled at attempt 2"},
	"refuse": {"DENIED NOT_TODAY the fixture refuses"},
}

// TestSimnodeConformance runs the same hook calls against chalkd's handlers, served over TLS with
// the fixture's programs, and against a simulated node of package simnode, and compares what a
// caller acts on of each answer: fences, the replay of a write's result, a retry, a denial and
// the refusals. The simulator's node may not drift from chalkd.
func TestSimnodeConformance(t *testing.T) {
	s, _, _ := hookServer(t)
	c := newCreds(t)
	real := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleOperator])

	table, err := json.Marshal(s.HookTable)
	if err != nil {
		t.Fatal(err)
	}
	sim := simnode.New("lab", nil, table, &simnode.Node{Name: s.NodeName(), Flavor: hookFlavor, Script: simScript})
	simConn, err := sim.Dial(t.Context(), s.NodeName())
	if err != nil {
		t.Fatal(err)
	}

	for name, conn := range map[string]*client.Conn{"chalkd": real, "simnode": simConn} {
		if _, err := conn.Fence(fencedCtx("lab/5"), &nodev1.FenceRequest{}); err != nil {
			t.Fatalf("%s: take the fence: %v", name, err)
		}
	}
	// An older token than the node holds is refused by Fence itself, and a newer one taken.
	for _, token := range []string{"lab/3", "lab/6"} {
		_, wantErr := real.Fence(fencedCtx(token), &nodev1.FenceRequest{})
		_, gotErr := simConn.Fence(fencedCtx(token), &nodev1.FenceRequest{})
		if (token == "lab/3") != (wantErr != nil) {
			t.Fatalf("chalkd's Fence with %s: %v", token, wantErr)
		}
		if want, got := outcomeOf(nil, wantErr), outcomeOf(nil, gotErr); got != want {
			t.Errorf("Fence with %s: simnode answers %+v, chalkd %+v", token, got, want)
		}
	}
	for _, call := range conformanceCalls {
		ctx := context.Background()
		if call.fence != "" {
			ctx = fencedCtx(call.fence)
		}
		want := outcomeOf(hookv1connect.NewHookServiceClient(real.RPC()).Run(ctx, call.req))
		got := outcomeOf(hookv1connect.NewHookServiceClient(simConn.RPC()).Run(ctx, call.req))
		if got != want {
			t.Errorf("%s: simnode answers %+v, chalkd %+v", call.name, got, want)
		}
	}
}

func mustStruct(m map[string]any) *structpb.Struct {
	s, err := structpb.NewStruct(m)
	if err != nil {
		panic(fmt.Sprint(err))
	}
	return s
}
