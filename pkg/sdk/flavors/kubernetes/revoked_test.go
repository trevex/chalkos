package kubernetes

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// hookNodes reach, for each node, a server on a socket whose HookService records each call and
// answers with the node's answer; a node without a server does not answer.
type hookNodes struct {
	cluster sdkflavor.Cluster
	sockets map[string]string
	mu      sync.Mutex
	calls   []*hookv1.RunRequest
}

// hookNode is a node's HookService.
type hookNode struct {
	hookv1connect.UnimplementedHookServiceHandler
	nodes  *hookNodes
	answer *hookv1.RunResponse
}

func (h hookNode) Run(_ context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	h.nodes.mu.Lock()
	defer h.nodes.mu.Unlock()
	h.nodes.calls = append(h.nodes.calls, req)
	return h.answer, nil
}

func newHookNodes(t *testing.T, c sdkflavor.Cluster, answers map[string]*hookv1.RunResponse) *hookNodes {
	t.Helper()
	// A socket's path is at most 107 bytes, which t.TempDir's names of long tests pass.
	dir, err := os.MkdirTemp("", "hooks")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	nodes := &hookNodes{cluster: c, sockets: map[string]string{}}
	for name, answer := range answers {
		server := connect.NewServer()
		hookv1connect.RegisterHookServiceHandler(server, hookNode{nodes: nodes, answer: answer})
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		path := filepath.Join(dir, name)
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: mux}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
		nodes.sockets[name] = path
	}
	return nodes
}

func (n *hookNodes) Cluster() sdkflavor.Cluster { return n.cluster }

func (n *hookNodes) Call(_ context.Context, node string, fn func(conn *client.Conn) error) error {
	path, ok := n.sockets[node]
	if !ok {
		return connect.NewError(connect.CodeUnavailable, node+" does not answer")
	}
	conn := client.DialSocket(path)
	defer conn.Close()
	return fn(conn)
}

func (n *hookNodes) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return sdkflavor.ViaFirst(ctx, n.Call, names, next, fn)
}

// labCluster is a fakeCluster called lab.
type labCluster struct{ fakeCluster }

func (labCluster) Name() string { return "lab" }

// Revoke calls the revoke hook for a retired name on the first control plane that answers, and
// calls nothing for a cutoff.
func TestRevokerRetiresOnlyRetiredNames(t *testing.T) {
	c := labCluster{fakeCluster{types: map[string]string{"cp1": k8s.KindControlPlane, "cp2": k8s.KindControlPlane, "w7": k8s.KindWorker}}}
	ok := &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Message: "w7 added to the admission-policy list"}
	nodes := newHookNodes(t, c, map[string]*hookv1.RunResponse{"cp2": ok, "w7": ok})
	line, err := Flavor{}.Revoke(t.Context(), nodes, sdkflavor.Entry{Name: "w7", Retired: true})
	if err != nil || line != "revoke on cp2: w7 added to the admission-policy list" {
		t.Fatalf("Revoke = %q, %v", line, err)
	}
	if len(nodes.calls) != 1 {
		t.Fatalf("calls %v", nodes.calls)
	}
	req := nodes.calls[0]
	args := req.Args.AsMap()
	if req.Hook != k8s.RevokeHook || req.Cluster != "lab" || args["node"] != "w7" || args["retired"] != true || !strings.HasPrefix(req.Run, "revoke-") || req.Step != "revoke/w7" {
		t.Errorf("call %v", req)
	}
	if line, err := (Flavor{}).Revoke(t.Context(), nodes, sdkflavor.Entry{Name: "cp1"}); err != nil || line != "" || len(nodes.calls) != 1 {
		t.Errorf("a cutoff: %q, %v; calls %v", line, err, nodes.calls)
	}
	// A control plane that is no etcd member leaves the hook to the next one; a refusal is the
	// hook's message with its reason.
	notCP := &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_DENIED, Message: "not a control plane", Reason: &nodev1.ReasonDetail{Domain: k8s.ReasonNotAControlPlane.Domain, Reason: k8s.ReasonNotAControlPlane.Name}}
	nodes = newHookNodes(t, c, map[string]*hookv1.RunResponse{"cp1": notCP, "cp2": ok})
	if line, err := (Flavor{}).Revoke(t.Context(), nodes, sdkflavor.Entry{Name: "w7", Retired: true}); err != nil || line != "revoke on cp2: w7 added to the admission-policy list" {
		t.Errorf("past a node that is no control plane: %q, %v", line, err)
	}
	denied := &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_DENIED, Message: "the list is full", Reason: &nodev1.ReasonDetail{Domain: k8s.ReasonRevokedListFull.Domain, Reason: k8s.ReasonRevokedListFull.Name}}
	nodes = newHookNodes(t, c, map[string]*hookv1.RunResponse{"cp1": denied})
	if _, err := (Flavor{}).Revoke(t.Context(), nodes, sdkflavor.Entry{Name: "w7", Retired: true}); err == nil || err.Error() != "cp1: revoke denied it: kubernetes.chalkos.dev/REVOKED_LIST_FULL: the list is full" {
		t.Errorf("denied: %v", err)
	}
	// A cluster without control planes has no API server to tell.
	c = labCluster{fakeCluster{types: map[string]string{"w1": k8s.KindWorker}}}
	if line, err := (Flavor{}).Revoke(t.Context(), newHookNodes(t, c, nil), sdkflavor.Entry{Name: "w1", Retired: true}); err != nil || line != "" {
		t.Errorf("without control planes: %q, %v", line, err)
	}
}

// OthersFirst moves the node to the end when it is among the names.
func TestOthersFirst(t *testing.T) {
	if got := OthersFirst([]string{"a", "b", "c"}, "a"); !slices.Equal(got, []string{"b", "c", "a"}) {
		t.Errorf("OthersFirst = %v", got)
	}
	if got := OthersFirst([]string{"a", "b"}, "x"); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("OthersFirst without it = %v", got)
	}
}
