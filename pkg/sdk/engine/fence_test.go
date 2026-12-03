package engine

import (
	"context"
	"maps"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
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
// one, or an equal one of another executor, with STALE_FENCE; Status reports it, or fails with
// statusErr, and names a section it could not read in sectionErrs. Fence fails with fenceErr when
// set.
type fenceNode struct {
	nodev1connect.UnimplementedNodeServiceHandler
	mu          sync.Mutex
	fence       *nodev1.Fence
	statusErr   error
	sectionErrs []*nodev1.SectionError
	fenceErr    error
}

func (n *fenceNode) Status(context.Context, *nodev1.StatusRequest) (*nodev1.StatusResponse, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.statusErr != nil {
		return nil, n.statusErr
	}
	return &nodev1.StatusResponse{Fence: n.fence, Errors: n.sectionErrs}, nil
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
	if n.fenceErr != nil {
		return nil, n.fenceErr
	}
	if n.fence != nil && (f.Generation < n.fence.Generation || f.Generation == n.fence.Generation && f.Executor != n.fence.Executor) {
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

// testCluster is a cluster of the names, without documents; partial when it lacks an inventory.
type testCluster struct {
	names   []string
	partial bool
}

func (c testCluster) Name() string                                { return "lab" }
func (c testCluster) Partial() bool                               { return c.partial }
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
	store.Save(ctx, &Record{APIVersion: APIVersion, Cluster: "lab", Fence: RecordFence{Cluster: "lab", Generation: 3}}, "")
	all := []string{"cp1", "w1", "w2"}
	counted := &countingNodes{fenceNodes: n, calls: map[string]int{}}
	fctx, taken, err := Take(ctx, store, counted, TakeRequest{Cluster: "lab", Executor: "chalkctl/bob@y2", Read: all, Raise: all})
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
	if len(taken.Read) != 1 || taken.Read[0].Node != "w1" {
		t.Errorf("read %+v", taken.Read)
	}
	for _, name := range []string{"cp1", "w1"} {
		if f := n.nodes[name].fence; f.GetGeneration() != 6 {
			t.Errorf("%s holds %v", name, f)
		}
	}
	if rec, _, _ := store.Load(ctx); rec.Fence != (RecordFence{Cluster: "lab", Generation: 6, Executor: "chalkctl/bob@y2"}) {
		t.Errorf("the record's fence %+v", rec.Fence)
	}
	// A node that did not answer the read is not dialled again to raise it.
	if counted.calls["w2"] != 1 || counted.calls["w1"] != 2 {
		t.Errorf("calls %v", counted.calls)
	}
}

// countingNodes counts the calls of each node.
type countingNodes struct {
	*fenceNodes
	mu    sync.Mutex
	calls map[string]int
}

func (c *countingNodes) Call(ctx context.Context, name string, fn func(conn *client.Conn) error) error {
	c.mu.Lock()
	c.calls[name]++
	c.mu.Unlock()
	return c.fenceNodes.Call(ctx, name, fn)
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

// Seed carries the record's fence as it is, with the executor that took it, else the one given;
// nothing without a record.
func TestSeed(t *testing.T) {
	ctx := context.Background()
	if Seed(ctx, nil, "x") != ctx {
		t.Error("seeded without a record")
	}
	got := Seed(ctx, &Record{APIVersion: APIVersion, Fence: RecordFence{Cluster: "lab", Generation: 7}}, "x")
	if f, ok := client.FenceOf(got); !ok || f.String() != "lab/7" || f.Executor != "x" {
		t.Errorf("seeded %v", f)
	}
	got = Seed(ctx, &Record{APIVersion: APIVersion, Fence: RecordFence{Cluster: "lab", Generation: 7, Executor: "chalkctl/alice@x1#3f9a"}}, "x")
	if f, _ := client.FenceOf(got); f.Executor != "chalkctl/alice@x1#3f9a" {
		t.Errorf("seeded %v", f)
	}
}

// Two executors that read the same fences take the same generation: the first to raise the nodes
// proceeds, and the other stops with STALE_FENCE, as a takeover. The same executor raising its
// own generation again proceeds.
func TestTakeRacingExecutors(t *testing.T) {
	ctx := context.Background()
	n := serveFenceNodes(t, []string{"n1", "n2"})
	all := []string{"n1", "n2"}
	// Neither reads the nodes, so both take lab/1 as if they read them at once.
	take := func(executor string) error {
		_, _, err := Take(ctx, &MemoryStore{}, n, TakeRequest{Cluster: "lab", Executor: executor, Raise: all})
		return err
	}
	if err := take("chalkctl/alice@x1#3f9a"); err != nil {
		t.Fatal(err)
	}
	err := take("chalkctl/bob@y2#77c1")
	if accepted, ok := Fenced(err); !ok || accepted != "lab/1" {
		t.Errorf("the second executor: %v, want it fenced by lab/1", err)
	}
	if err := take("chalkctl/alice@x1#3f9a"); err != nil {
		t.Errorf("the first executor again: %v", err)
	}
	for _, name := range all {
		if f := n.nodes[name].fence; f.GetExecutor() != "chalkctl/alice@x1#3f9a" {
			t.Errorf("%s holds %v", name, f)
		}
	}
}

// A node at the last generation leaves no token to take, and Take says so before it saves one.
func TestTakeRefusesTheLastGeneration(t *testing.T) {
	ctx := context.Background()
	n := serveFenceNodes(t, []string{"n1"})
	n.raise(t, "n1", "lab", math.MaxUint64)
	store := &MemoryStore{}
	_, _, err := Take(ctx, store, n, TakeRequest{Cluster: "lab", Read: []string{"n1"}})
	if err == nil || !strings.Contains(err.Error(), "n1 holds fence lab/18446744073709551615, the last generation") {
		t.Errorf("err = %v", err)
	}
	if rec, _, _ := store.Load(ctx); rec != nil {
		t.Errorf("saved %+v", rec)
	}
}

// A node whose fence cannot be read for another reason than not answering is named in
// Taken.Unread, and is not raised, as one that does not answer.
func TestTakeNamesNodesItCouldNotRead(t *testing.T) {
	ctx := context.Background()
	n := serveFenceNodes(t, []string{"n1", "n2", "n3"}, "n3")
	n.nodes["n2"].statusErr = connect.NewError(connect.CodePermissionDenied, "Status needs the reader role")
	all := []string{"n1", "n2", "n3"}
	_, taken, err := Take(ctx, &MemoryStore{}, n, TakeRequest{Cluster: "lab", Read: all, Raise: all})
	if err != nil {
		t.Fatal(err)
	}
	if len(taken.Unread) != 1 || taken.Unread["n2"] == nil || !strings.Contains(taken.Unread["n2"].Error(), "reader role") {
		t.Errorf("unread %v", taken.Unread)
	}
	if f := n.nodes["n2"].fence; f != nil {
		t.Errorf("raised n2 to %v", f)
	}
}

// A node that reports its fence section unreadable is named in Taken.Unread with why, and is not
// raised.
func TestTakeNamesNodesWhoseFenceSectionFailed(t *testing.T) {
	ctx := context.Background()
	n := serveFenceNodes(t, []string{"n1", "n2"})
	n.nodes["n2"].sectionErrs = []*nodev1.SectionError{{Section: "fence", Message: "reading /var/lib/chalkos/fence: permission denied"}}
	all := []string{"n1", "n2"}
	_, taken, err := Take(ctx, &MemoryStore{}, n, TakeRequest{Cluster: "lab", Read: all, Raise: all})
	if err != nil {
		t.Fatal(err)
	}
	if len(taken.Unread) != 1 || taken.Unread["n2"] == nil || !strings.Contains(taken.Unread["n2"].Error(), "permission denied") {
		t.Errorf("unread %v", taken.Unread)
	}
	if f := n.nodes["n2"].fence; f != nil {
		t.Errorf("raised n2 to %v", f)
	}
	if f := n.nodes["n1"].fence; f.GetGeneration() != 1 {
		t.Errorf("n1 holds %v", f)
	}
}

// A node that answers but fails to take the fence fails Take, as it would keep admitting the
// previous executor; a node that does not answer is still left out.
func TestTakeFailsWhenANodeCannotTakeTheFence(t *testing.T) {
	ctx := context.Background()
	n := serveFenceNodes(t, []string{"n1", "n2", "n3"}, "n3")
	n.nodes["n2"].fenceErr = connect.NewError(connect.CodeInternal, "writing the fence: no space left on device")
	all := []string{"n1", "n2", "n3"}
	_, _, err := Take(ctx, &MemoryStore{}, n, TakeRequest{Cluster: "lab", Raise: all})
	if err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Fatalf("err = %v, want n2's failure", err)
	}
	if _, ok := Fenced(err); ok {
		t.Errorf("%v reads as STALE_FENCE", err)
	}
}
