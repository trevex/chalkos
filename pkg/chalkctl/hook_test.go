package chalkctl

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
	"github.com/chalkos-dev/chalkos/test/fixtures/hooks/fixture"
)

// hookNode answers Logs with a line of the call and the line chalkd ends every call with, and
// HookService.Run as the fixture's echo and settle hooks would, keeping the requests.
type hookNode struct {
	nodev1connect.UnimplementedNodeServiceHandler
	hookv1connect.UnimplementedHookServiceHandler
	mu   sync.Mutex
	logs []*nodev1.LogsRequest
	runs []*hookv1.RunRequest
	// ran is sent to by each Run: as journalctl, Logs has no line, nor sends its headers, until
	// the hook ran.
	ran chan struct{}
}

func (n *hookNode) Logs(ctx context.Context, req *nodev1.LogsRequest, stream nodev1connect.NodeServiceLogsServerStream) error {
	n.mu.Lock()
	n.logs = append(n.logs, req)
	n.mu.Unlock()
	select {
	case <-n.ran:
	case <-ctx.Done():
		return ctx.Err()
	}
	for _, line := range []string{
		"2026-12-04T09:42:01+0000 n1 chalkos-hook[42]: echo attempt 1: echoing hi",
		`2026-12-04T09:42:01+0000 n1 chalkos-hook[42]: echo answered RESULT_OK: echoed "hi"`,
	} {
		if err := stream.Send(&nodev1.LogsResponse{Line: line}); err != nil {
			return err
		}
	}
	return nil
}

func (n *hookNode) Run(_ context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	n.mu.Lock()
	n.runs = append(n.runs, req)
	n.mu.Unlock()
	n.ran <- struct{}{}
	facts, err := structpb.NewStruct(map[string]any{"message": req.Args.AsMap()["message"], "self": "n1"})
	if err != nil {
		return nil, err
	}
	if req.Hook == "settle" {
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Message: "settled", CallId: req.CallId}, nil
	}
	return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Message: `echoed "hi"`, Facts: facts, CallId: req.CallId}, nil
}

// hookTableOf is the hooks.json of the fixture's hooks as an image of the chalktest flavor holds it:
// status-admin of the admin role, the others of the reader role.
func hookTableOf(t *testing.T) string {
	t.Helper()
	entries := map[string]any{}
	for _, s := range hook.Describe(fixture.Handlers()...).Hooks {
		data, err := protojson.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		role := hook.RoleReader
		if s.Name == "status-admin" {
			role = hook.RoleAdmin
		}
		entries[s.Name] = map[string]any{"program": []string{"/nix/store/aaaa-fixture/bin/fixture"}, "role": role, "schema": json.RawMessage(data)}
	}
	data, err := json.Marshal(map[string]any{"apiVersion": hook.TableAPIVersion, "flavor": "chalktest", "hooks": entries})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// node hook prints the call's journal lines and its answer with its facts; a write hook takes a
// fence, a read hook none; an argument that parses as JSON is sent as that value.
func TestNodeHook(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	sdktest.WriteContract(t, s, hook.TableFile, hookTableOf(t))
	addr := ta.startNode(t, s)
	n := &hookNode{ran: make(chan struct{}, 4)}
	server := connect.NewServer()
	nodev1connect.RegisterNodeServiceHandler(server, n)
	hookv1connect.RegisterHookServiceHandler(server, n)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	ta.setWrap(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == nodev1connect.NodeServiceLogsProcedure || r.URL.Path == hookv1connect.HookServiceRunProcedure {
				mux.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	// A command that waits for the call's lines before it calls the hook would wait for ever.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := ta.run(ctx, ta.args([]string{"node", "hook", "n1", "echo", "--arg", "message=hi"}, addr)); err != nil {
		t.Fatalf("node hook echo: %v\n%s", err, ta.stderr)
	}
	want := "  09:42:01 echo attempt 1: echoing hi\n" +
		`n1  echo  OK  "echoed \"hi\""` + "\n" +
		"{\n  \"message\": \"hi\",\n  \"self\": \"n1\"\n}\n"
	if got := ta.stdout.String(); got != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", got, want)
	}
	if len(n.runs) != 1 || len(n.logs) != 1 || n.logs[0].CallId != n.runs[0].CallId || len(n.runs[0].CallId) != 16 || !n.logs[0].Follow {
		t.Errorf("logs %v, runs %v", n.logs, n.runs)
	}
	if r := n.runs[0]; r.Run != "chalkctl-node-hook" || r.Step != "node-hook/n1/echo/"+r.CallId || r.Target != "n1" || r.Attempt != 1 {
		t.Errorf("run %v", r)
	}
	reads := len(ta.remotes("Status"))
	if reads != 0 {
		t.Errorf("a read hook read the fence %d times", reads)
	}

	ta.stdout.Reset()
	if err := ta.run(ctx, ta.args([]string{"node", "hook", "n1", "settle", "--arg", "n=3", "--arg", "s=x y"}, addr)); err != nil {
		t.Fatalf("node hook settle: %v\n%s", err, ta.stderr)
	}
	if got := len(ta.remotes("Status")); got != 1 {
		t.Errorf("a write hook read the fence %d times, want once", got)
	}
	if args := n.runs[1].Args.AsMap(); args["n"] != float64(3) || args["s"] != "x y" {
		t.Errorf("args %v", args)
	}

	err := ta.run(context.Background(), ta.args([]string{"node", "hook", "n1", "nope"}, addr))
	if err == nil || !strings.Contains(err.Error(), "n1 has no hook nope (it has: agent-dial, agent-status, check-delivery, echo, material-digest, peek, refuse, settle, status, status-admin, token)") {
		t.Errorf("an unknown hook: %v", err)
	}
}

// stagedHookNode is hookNode that answers a staged Contract with the running image's, as a node
// whose staged image has the same hooks would.
type stagedHookNode struct {
	*hookNode
	s *chalkd.Server
}

func (n stagedHookNode) Contract(ctx context.Context, req *nodev1.ContractRequest) (*nodev1.ContractResponse, error) {
	return n.s.Contract(ctx, &nodev1.ContractRequest{})
}

// A staged read hook takes a fence, as the node admits every staged call fenced alone: on a node
// that accepted a fence before, a call without a token would be refused.
func TestNodeHookStagedReadTakesAFence(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	sdktest.WriteContract(t, s, hook.TableFile, hookTableOf(t))
	addr := ta.startNode(t, s)
	raiseAs(t, ta, addr, "lab", 40)
	n := stagedHookNode{hookNode: &hookNode{ran: make(chan struct{}, 4)}, s: s}
	server := connect.NewServer()
	nodev1connect.RegisterNodeServiceHandler(server, n)
	hookv1connect.RegisterHookServiceHandler(server, n)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	var fence string
	ta.setWrap(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case hookv1connect.HookServiceRunProcedure:
				fence = r.Header.Get(client.FenceHeader)
				fallthrough
			case nodev1connect.NodeServiceLogsProcedure, nodev1connect.NodeServiceContractProcedure:
				mux.ServeHTTP(w, r)
			default:
				next.ServeHTTP(w, r)
			}
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := ta.run(ctx, ta.args([]string{"node", "hook", "n1", "echo", "--staged", "--arg", "message=hi"}, addr)); err != nil {
		t.Fatalf("node hook echo --staged: %v\n%s", err, ta.stderr)
	}
	if len(n.runs) != 1 || !n.runs[0].Staged {
		t.Errorf("runs %v", n.runs)
	}
	if fence != "lab/41" {
		t.Errorf("the staged read hook sent fence %q, want lab/41", fence)
	}
}
