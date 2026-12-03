package engine

import (
	"context"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// fenceNode keeps a fence as chalkd does: Fence raises it to the call's token and refuses an older
// one with STALE_FENCE; Status reports it.
type fenceNode struct {
	nodev1connect.UnimplementedNodeServiceHandler
	mu    sync.Mutex
	fence *nodev1.Fence
}

func (n *fenceNode) Status(context.Context, *nodev1.StatusRequest) (*nodev1.StatusResponse, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return &nodev1.StatusResponse{Fence: n.fence}, nil
}

func (n *fenceNode) Fence(ctx context.Context, _ *nodev1.FenceRequest) (*nodev1.FenceResponse, error) {
	info, _ := connect.CallInfoForServerContext(ctx)
	f, err := client.ParseFence(info.RequestHeader().Get(client.FenceHeader))
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	f.Executor = info.RequestHeader().Get(client.ExecutorHeader)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fence != nil && f.Generation < n.fence.Generation {
		accepted := client.Fence{Cluster: n.fence.Cluster, Generation: n.fence.Generation}.String()
		detail, _ := client.NewReasonDetail(reason.StaleFence, map[string]string{"fence": f.String(), "accepted": accepted})
		return nil, connect.Errorf(connect.CodeFailedPrecondition, "fence %s is older than %s", f, accepted).WithDetail(detail)
	}
	if n.fence == nil || f.Generation > n.fence.Generation {
		n.fence = &nodev1.Fence{Cluster: f.Cluster, Generation: f.Generation, Executor: f.Executor}
	}
	return &nodev1.FenceResponse{Fence: n.fence}, nil
}

// fenceNodes are fake nodes by name, served on Unix sockets; a name in down has a socket nothing
// serves.
type fenceNodes struct {
	nodes map[string]*fenceNode
	paths map[string]string
}

func serveFenceNodes(t *testing.T, names []string, down ...string) *fenceNodes {
	t.Helper()
	n := &fenceNodes{nodes: map[string]*fenceNode{}, paths: map[string]string{}}
	dir := t.TempDir()
	for _, name := range names {
		path := filepath.Join(dir, name+".sock")
		n.paths[name] = path
		if slices.Contains(down, name) {
			continue
		}
		node := &fenceNode{}
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		server := connect.NewServer()
		nodev1connect.RegisterNodeServiceHandler(server, node)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		srv := &http.Server{Handler: mux}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
		n.nodes[name] = node
	}
	return n
}

func (n *fenceNodes) Cluster() flavor.Cluster {
	return testCluster{names: slices.Sorted(maps.Keys(n.paths))}
}

func (n *fenceNodes) Call(ctx context.Context, name string, fn func(conn *client.Conn) error) error {
	conn := client.DialSocket(n.paths[name])
	defer conn.Close()
	return flavor.Named(name, fn(conn))
}

func (n *fenceNodes) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return flavor.ViaFirst(ctx, n.Call, names, next, fn)
}

// raise raises the node's fence to the token, as another executor would.
func (n *fenceNodes) raise(t *testing.T, name, cluster string, generation uint64) {
	t.Helper()
	ctx := client.WithFence(context.Background(), client.Fence{Cluster: cluster, Generation: generation, Executor: "chalkctl/alice@x1"})
	if err := n.Call(ctx, name, func(conn *client.Conn) error {
		_, err := conn.Fence(ctx, &nodev1.FenceRequest{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// testCluster is a cluster of the names, without documents.
type testCluster struct{ names []string }

func (c testCluster) Name() string                                { return "lab" }
func (c testCluster) Partial() bool                               { return false }
func (c testCluster) NodeNames() []string                         { return c.names }
func (c testCluster) Documents(string) ([]config.Document, error) { return nil, nil }

// Take takes one above the record's and every fence it reads, raises it on the nodes of raise,
// saves it as the record's fence, names the nodes whose fence the record did not know, and leaves
// unreachable nodes out.
func TestTake(t *testing.T) {
	ctx := context.Background()
	n := serveFenceNodes(t, []string{"cp1", "w1", "w2"}, "w2")
	n.raise(t, "w1", "lab", 5)
	store := &MemoryStore{}
	store.Save(ctx, &Record{APIVersion: APIVersion, Cluster: "lab", Fence: RecordFence{"lab", 3}}, "")
	all := []string{"cp1", "w1", "w2"}
	fctx, taken, err := Take(ctx, store, n, TakeRequest{Cluster: "lab", Executor: "chalkctl/bob@y2", Read: all, Raise: all})
	if err != nil {
		t.Fatal(err)
	}
	if taken.Fence != (client.Fence{Cluster: "lab", Generation: 6, Executor: "chalkctl/bob@y2"}) {
		t.Errorf("took %+v, want lab/6", taken.Fence)
	}
	if f, ok := client.FenceOf(fctx); !ok || f.Generation != 6 {
		t.Errorf("the context carries %+v", f)
	}
	if len(taken.Newer) != 1 || taken.Newer[0].Node != "w1" || taken.Newer[0].Fence.GetExecutor() != "chalkctl/alice@x1" {
		t.Errorf("newer %+v", taken.Newer)
	}
	for _, name := range []string{"cp1", "w1"} {
		if f := n.nodes[name].fence; f.GetGeneration() != 6 {
			t.Errorf("%s holds %v", name, f)
		}
	}
	if rec, _, _ := store.Load(ctx); rec.Fence != (RecordFence{"lab", 6}) {
		t.Errorf("the record's fence %+v", rec.Fence)
	}
}

// A one-off raises nothing itself; without a record or a name, the cluster is the one the fences
// carry, else default.
func TestTakeOneOff(t *testing.T) {
	ctx := context.Background()
	n := serveFenceNodes(t, []string{"n1"})
	_, taken, err := Take(ctx, &MemoryStore{}, n, TakeRequest{Read: []string{"n1"}})
	if err != nil || taken.Fence.String() != "default/1" {
		t.Fatalf("took %v, %v", taken.Fence, err)
	}
	if f := n.nodes["n1"].fence; f != nil {
		t.Errorf("a one-off raised %v", f)
	}
	n.raise(t, "n1", "edge", 9)
	if _, taken, err = Take(ctx, &MemoryStore{}, n, TakeRequest{Read: []string{"n1"}}); err != nil || taken.Fence.String() != "edge/10" {
		t.Errorf("took %v, %v", taken.Fence, err)
	}
}

// A node that holds a newer fence by the time Take raises it stops the command.
func TestTakeFindsANewerFence(t *testing.T) {
	ctx := context.Background()
	n := serveFenceNodes(t, []string{"n1"})
	// The read sees no fence; the node takes lab/50 before the raise, as another run would.
	raced := &racingNodes{fenceNodes: n, t: t}
	_, _, err := Take(ctx, &MemoryStore{}, raced, TakeRequest{Cluster: "lab", Read: []string{"n1"}, Raise: []string{"n1"}})
	if !client.IsReason(err, reason.StaleFence) {
		t.Errorf("err = %v, want STALE_FENCE", err)
	}
	if accepted, ok := Fenced(err); !ok || accepted != "lab/50" {
		t.Errorf("Fenced = %q, %v", accepted, ok)
	}
}

// racingNodes raises n1 to lab/50 before the first fenced call it passes on.
type racingNodes struct {
	*fenceNodes
	t     *testing.T
	raced bool
}

func (r *racingNodes) Call(ctx context.Context, name string, fn func(conn *client.Conn) error) error {
	if f, ok := client.FenceOf(ctx); ok && !r.raced && f.Generation < 50 {
		r.raced = true
		r.raise(r.t, name, "lab", 50)
	}
	return r.fenceNodes.Call(ctx, name, fn)
}
