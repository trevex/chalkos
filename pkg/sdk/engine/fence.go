package engine

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// TakeRequest says how a command takes its token.
type TakeRequest struct {
	// Cluster names the token's cluster, the inventory's name; empty takes the name of the newest
	// fence the nodes hold, else the record's, else "default".
	Cluster string
	// Executor names who takes it, as "chalkctl/alice@x1".
	Executor string
	// Read are the nodes whose fences the token must exceed: every node of the cluster for a run,
	// those a one-off changes otherwise. Raise are the nodes Take raises to the token with
	// NodeService.Fence, so their older executors stop: a run's, none for a one-off, whose own
	// calls raise the nodes they change.
	Read, Raise []string
}

// Observed is a node's fence as Take read it.
type Observed struct {
	Node  string
	Fence *nodev1.Fence
}

// Taken is the token a command took.
type Taken struct {
	Fence client.Fence
	// Newer are the nodes whose fence was newer than the record's, which another executor
	// raised, in name order.
	Newer []Observed
	// Record is the record as saved with the token, and Version its version.
	Record  *Record
	Version string
}

// Take takes the next fencing token of a cluster's command: one above the record's fence and every
// fence the nodes of req.Read hold. It saves it as the record's fence, raises the nodes of
// req.Raise to it, and returns ctx carrying it, so every call the command makes sends it. Nodes
// that do not answer are left out: their first call raises or refuses the token. A node that
// holds a newer fence by the time Take raises it fails Take with its STALE_FENCE refusal.
func Take(ctx context.Context, store Store, nodes flavor.Nodes, req TakeRequest) (context.Context, Taken, error) {
	rec, version, err := store.Load(ctx)
	if err != nil {
		return ctx, Taken{}, err
	}
	if rec == nil {
		rec = &Record{APIVersion: APIVersion}
	}
	var t Taken
	generation, cluster := rec.Fence.Generation, ""
	for _, o := range readFences(ctx, nodes, req.Read) {
		g := o.Fence.GetGeneration()
		if g > rec.Fence.Generation {
			t.Newer = append(t.Newer, o)
		}
		if g > generation {
			generation, cluster = g, o.Fence.GetCluster()
		}
	}
	cluster = cmp.Or(req.Cluster, cluster, rec.Fence.Cluster, "default")
	t.Fence = client.Fence{Cluster: cluster, Generation: generation + 1, Executor: req.Executor}
	rec.Cluster = cmp.Or(rec.Cluster, cluster)
	rec.Fence = RecordFence{Cluster: cluster, Generation: t.Fence.Generation}
	if t.Version, err = store.Save(ctx, rec, version); err != nil {
		return ctx, Taken{}, err
	}
	t.Record = rec
	ctx = client.WithFence(ctx, t.Fence)
	if err := raiseFences(ctx, nodes, req.Raise); err != nil {
		return ctx, Taken{}, err
	}
	return ctx, t, nil
}

// readFences reads the fence of each node of names, side by side, in name order; nodes that do
// not answer, or hold none, are left out.
func readFences(ctx context.Context, nodes flavor.Nodes, names []string) []Observed {
	found := make([]*nodev1.Fence, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			var st *nodev1.StatusResponse
			if nodes.Call(ctx, name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
				return conn.Status(ctx, &nodev1.StatusRequest{})
			})) == nil {
				found[i] = st.GetFence()
			}
		})
	}
	wg.Wait()
	var all []Observed
	for i, name := range names {
		if found[i] != nil {
			all = append(all, Observed{Node: name, Fence: found[i]})
		}
	}
	slices.SortFunc(all, func(a, b Observed) int { return cmp.Compare(a.Node, b.Node) })
	return all
}

// raiseFences raises each node of names to ctx's fence with NodeService.Fence, side by side. A
// node that holds a newer fence fails it with its STALE_FENCE refusal; one that fails otherwise is
// left out, as one that does not answer.
func raiseFences(ctx context.Context, nodes flavor.Nodes, names []string) error {
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			err := nodes.Call(ctx, name, func(conn *client.Conn) error {
				_, err := conn.Fence(ctx, &nodev1.FenceRequest{})
				return err
			})
			if client.IsReason(err, reason.StaleFence) {
				errs[i] = err
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// ErrFenced is the error of a run a newer executor's fence stopped; the error that carries it
// wraps the node's STALE_FENCE refusal too.
var ErrFenced = errors.New("another run took over the cluster")

// Fenced reports whether err is, or wraps, a node's STALE_FENCE refusal, and the token the node
// accepted, as "lab/44".
func Fenced(err error) (accepted string, ok bool) {
	r, md := client.ReasonOf(err)
	if r != reason.StaleFence {
		return "", false
	}
	return md["accepted"], true
}
