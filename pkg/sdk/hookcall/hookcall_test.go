package hookcall

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// node answers HookService.Run with answer, keeping the request.
type node struct {
	hookv1connect.UnimplementedHookServiceHandler
	answer func(*hookv1.RunRequest) (*hookv1.RunResponse, error)
	got    *hookv1.RunRequest
}

func (n *node) Run(_ context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	n.got = req
	return n.answer(req)
}

func connTo(t *testing.T, n *node) *client.Conn {
	t.Helper()
	server := connect.NewServer()
	hookv1connect.RegisterHookServiceHandler(server, n)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	return client.InProcess(mux)
}

func TestCallOK(t *testing.T) {
	facts, _ := structpb.NewStruct(map[string]any{"leader": "cp1"})
	n := &node{answer: func(req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Message: "fine", Facts: facts, CallId: "0011223344556677"}, nil
	}}
	a, err := Call(context.Background(), connTo(t, n), Request{Hook: "members", Cluster: "lab", Run: "op-1", Step: "members/members", Target: "cp1"})
	if err != nil || a.Message != "fine" || a.Facts["leader"] != "cp1" || a.CallID != "0011223344556677" {
		t.Fatalf("Call = %+v, %v", a, err)
	}
	if g := n.got; g.Hook != "members" || g.Cluster != "lab" || g.Run != "op-1" || g.Step != "members/members" || g.Target != "cp1" || g.Attempt != 1 {
		t.Errorf("request %v", g)
	}
}

func TestCallDeniedIsAnError(t *testing.T) {
	n := &node{answer: func(*hookv1.RunRequest) (*hookv1.RunResponse, error) {
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_DENIED, Message: "behind by 3", Reason: &nodev1.ReasonDetail{Domain: "acmedb", Reason: "LAGGING"}}, nil
	}}
	_, err := Call(context.Background(), connTo(t, n), Request{Hook: "lag"})
	d, ok := errors.AsType[*Denied](err)
	if !ok || d.Reason != "acmedb/LAGGING" || d.Message != "behind by 3" {
		t.Fatalf("Call = %v", err)
	}
	if !d.Done([]string{"LAGGING"}) || !d.Done([]string{"acmedb/LAGGING"}) || d.Done([]string{"OTHER"}) {
		t.Error("Done does not match the reason by name and by full reason")
	}
	if got, want := err.Error(), "lag denied it: acmedb/LAGGING: behind by 3"; got != want {
		t.Errorf("error %q, want %q", got, want)
	}
}

func TestCallRetry(t *testing.T) {
	n := &node{answer: func(*hookv1.RunRequest) (*hookv1.RunResponse, error) {
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_RETRY, Message: "settling", RetryAfter: durationpb.New(7 * time.Second)}, nil
	}}
	_, err := Call(context.Background(), connTo(t, n), Request{Hook: "settle", Attempt: 3})
	r, ok := errors.AsType[*Retry](err)
	if !ok || r.After != 7*time.Second || r.Message != "settling" {
		t.Fatalf("Call = %v", err)
	}
	if n.got.Attempt != 3 {
		t.Errorf("attempt %d, want 3", n.got.Attempt)
	}
}

func TestCallHookFailed(t *testing.T) {
	n := &node{answer: func(*hookv1.RunRequest) (*hookv1.RunResponse, error) {
		detail, err := client.NewReasonDetail(reason.HookFailed, nil)
		if err != nil {
			return nil, err
		}
		return nil, connect.NewError(connect.CodeInternal, "hook members failed: exit status 2: no etcd here").WithDetail(detail)
	}}
	_, err := Call(context.Background(), connTo(t, n), Request{Hook: "members"})
	f, ok := errors.AsType[*Failed](err)
	if !ok || !client.IsReason(err, reason.HookFailed) || f.Hook != "members" {
		t.Fatalf("Call = %v", err)
	}
}

func TestCredentialArgsHidden(t *testing.T) {
	schema := &hookv1.HookSchema{Credentials: []string{"/args/password", "/args/users/*/token"}}
	args := map[string]any{"user": "alice", "password": "s3cret", "users": []any{map[string]any{"name": "a", "token": "t1"}}}
	got := Describe(args, schema)
	want := `password: (credential), user: "alice", users: [{"name":"a","token":"(credential)"}]`
	if got != want {
		t.Errorf("Describe = %s\nwant %s", got, want)
	}
	if args["password"] != "s3cret" {
		t.Error("Describe changed the arguments")
	}
}
