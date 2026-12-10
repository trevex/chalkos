package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// TakeRequest says how a command takes its token.
type TakeRequest struct {
	// Cluster names the token's cluster: the cluster files' cluster. A node whose fence another
	// cluster took fails Take with an *OtherClusterError. Empty, as without cluster files, takes
	// the name of the newest fence the nodes hold, else the record's, else "default".
	Cluster string
	// Executor names who takes it, as "chalkctl/alice@x1#3f9a": a node admits the same generation
	// only from the executor that sent it first, so each command names itself apart.
	Executor string
	// Read are the nodes whose fences the token must exceed: every node of the cluster for a run,
	// those a one-off changes otherwise. Raise are the nodes Take raises to the token with
	// NodeService.Fence, so their older executors stop: a run's, none for a one-off, whose own
	// calls raise the nodes they change.
	Read, Raise []string
	// Lease, when set, is the executor's lease, which Take checks before it raises the nodes.
	Lease Lease
	// TrustGeneration is the trust generation of the secrets file the command delivers from, and
	// Secrets the file's name: Take refuses with a *StaleStoreError while a node of Read holds a
	// newer one, as another copy of the file went on with a rotation or revocation. Zero, as with
	// a client file, which has no store, checks nothing.
	TrustGeneration uint64
	Secrets         string
	// Trust, when set, is the secrets file's trust bundle, of generation TrustGeneration: once
	// Take holds the token it gives the bundle to each node of Read that reported an older
	// generation, as a node that missed a revocation's push, so the command's first calls bring
	// its lists up to date. A node that refuses it fails Take.
	Trust *nodev1.TrustBundle
}

// Observed is a node's fence as Take read it.
type Observed struct {
	Node  string
	Fence *nodev1.Fence
}

// Taken is the token a command took.
type Taken struct {
	Fence client.Fence
	// Read are the fences Take read, and Newer those newer than the record's, which another
	// executor raised, in name order.
	Read, Newer []Observed
	// Unread are the nodes of TakeRequest.Read whose fence Take could not read although they
	// answered, as when the credentials may not read it, with why. Take leaves them out as it does
	// nodes that do not answer.
	Unread map[string]error
	// Record is the record as saved with the token, and Version its version.
	Record  *Record
	Version string
	// TrustUpdated are the nodes Take gave TakeRequest.Trust, in name order.
	TrustUpdated []string
}

// Take takes the next fencing token of a cluster's command: one above the record's fence and every
// fence the nodes of req.Read hold. It saves it as the record's fence, raises the nodes of
// req.Raise to it, and returns ctx carrying it, so every call the command makes sends it. Nodes
// that do not answer are left out, and those of req.Read that did not answer are not raised: their
// first call raises or refuses the token. A node that holds a newer fence by the time Take raises
// it, or the same generation from another executor, fails Take with its STALE_FENCE refusal: of
// two executors that read the same fences, the first to raise a node proceeds. A node that answers
// but cannot take the token fails Take with its error.
func Take(ctx context.Context, store Store, nodes flavor.Nodes, req TakeRequest) (context.Context, Taken, error) {
	rec, version, err := store.Load(ctx)
	if err != nil {
		return ctx, Taken{}, err
	}
	if rec == nil {
		rec = &Record{APIVersion: APIVersion}
	}
	var t Taken
	generation, cluster, holder := rec.Fence.Generation, "", "the run record"
	var (
		down  map[string]bool
		trust map[string]uint64
	)
	t.Read, down, t.Unread, trust = readFences(ctx, nodes, req.Read)
	if err := CheckTrust(req.TrustGeneration, req.Secrets, trust); err != nil {
		return ctx, Taken{}, err
	}
	if req.Cluster != "" {
		var other []Observed
		for _, o := range t.Read {
			if c := o.Fence.GetCluster(); c != "" && c != req.Cluster {
				other = append(other, o)
			}
		}
		if len(other) > 0 {
			return ctx, Taken{}, &OtherClusterError{Cluster: req.Cluster, Held: other}
		}
	}
	for _, o := range t.Read {
		g := o.Fence.GetGeneration()
		if g > rec.Fence.Generation {
			t.Newer = append(t.Newer, o)
		}
		if g > generation {
			generation, cluster, holder = g, o.Fence.GetCluster(), o.Node
		}
	}
	if generation == math.MaxUint64 {
		return ctx, Taken{}, fmt.Errorf("%s holds fence %s, the last generation, so no newer token is left to take; clear the fence with the console's \"Clear the fence\" action on every node that holds it",
			holder, client.Fence{Cluster: cmp.Or(cluster, rec.Fence.Cluster), Generation: generation})
	}
	cluster = cmp.Or(req.Cluster, cluster, rec.Fence.Cluster, "default")
	t.Fence = client.Fence{Cluster: cluster, Generation: generation + 1, Executor: req.Executor}
	rec.Cluster = cmp.Or(rec.Cluster, cluster)
	rec.Fence = RecordFence{Cluster: cluster, Generation: t.Fence.Generation, Executor: req.Executor}
	if t.Version, err = store.Save(ctx, rec, version); err != nil {
		return ctx, Taken{}, err
	}
	t.Record = rec
	ctx = client.WithFence(ctx, t.Fence)
	if req.Lease != nil {
		if err := checkLease(req.Lease); err != nil {
			return ctx, Taken{}, err
		}
	}
	raise := slices.DeleteFunc(slices.Clone(req.Raise), func(name string) bool { return down[name] })
	if err := raiseFences(ctx, nodes, raise); err != nil {
		return ctx, Taken{}, err
	}
	if err := confirmFences(ctx, nodes, raise, t.Fence, req); err != nil {
		return ctx, Taken{}, err
	}
	if req.Trust != nil {
		if t.TrustUpdated, err = updateTrust(ctx, nodes, trust, req.Trust); err != nil {
			return ctx, Taken{}, err
		}
	}
	return ctx, t, nil
}

// CheckTrust refuses with a *StaleStoreError a store of the trust generation store, the secrets
// file named file, that is older than a generation the nodes hold, by node. A store of generation
// zero, as a client file has none, passes.
func CheckTrust(store uint64, file string, held map[string]uint64) error {
	if store == 0 {
		return nil
	}
	e := &StaleStoreError{Store: store, File: file}
	for _, name := range slices.Sorted(maps.Keys(held)) {
		switch g := held[name]; {
		case g > e.Highest:
			e.Highest, e.Holders = g, []string{name}
		case g == e.Highest:
			e.Holders = append(e.Holders, name)
		}
	}
	if e.Highest <= e.Store {
		return nil
	}
	return e
}

// StaleStoreError is a command refused because nodes hold a newer trust generation than the
// secrets file: another copy of the file went on with a rotation or revocation.
type StaleStoreError struct {
	Store, Highest uint64
	// Holders are the nodes that hold Highest, in name order.
	Holders []string
	File    string
}

func (e *StaleStoreError) Error() string {
	hold := "hold"
	if len(e.Holders) == 1 {
		hold = "holds"
	}
	return fmt.Sprintf("the secrets file is stale: trust generation %d is older than %d, which %s %s. A rotation or revocation finished with a newer copy of %s; use that copy. Nothing was delivered",
		e.Store, e.Highest, strs.And(e.Holders), hold, cmp.Or(e.File, "the secrets file"))
}

// OtherClusterError is Take's refusal of nodes whose fence another cluster took: their addresses
// may reach another cluster's nodes, or the nodes moved between clusters without a reinstall.
type OtherClusterError struct {
	Cluster string
	// Held are the nodes and the fences they hold, in name order.
	Held []Observed
}

func (e *OtherClusterError) Error() string {
	var held []string
	for _, o := range e.Held {
		held = append(held, fmt.Sprintf("%s holds fence %s", o.Node, RecordFence{Cluster: o.Fence.GetCluster(), Generation: o.Fence.GetGeneration()}))
	}
	return fmt.Sprintf("%s of another cluster than %s; a node that moves to another cluster is reinstalled first, or its fence is cleared with the console's \"Clear the fence\" action",
		strings.Join(held, ", "), e.Cluster)
}

// TakenOverError is a node that holds a newer fence than the token Take raised it to, read back
// after raising it: another executor took over meanwhile.
type TakenOverError struct {
	Node     string
	Accepted RecordFence
}

func (e *TakenOverError) Error() string {
	return fmt.Sprintf("%s accepted fence %s after this run raised it", e.Node, e.Accepted)
}

// Is makes a takeover ErrFenced.
func (e *TakenOverError) Is(target error) bool { return target == ErrFenced }

// confirmFences reads the fence of each node of names back after Take raised it, so a Fence call
// that timed out is never taken as raised: such a call may or may not have reached the node. A
// node that still holds an older fence, or none, is raised once more and read again; one that
// holds a newer fence ends Take with a TakenOverError. Nodes that do not answer are left out, as
// readFences leaves them out: their first call raises or refuses the token. The trust generations
// read back are checked against req's store as Take's first read is: a trust update may have
// landed between that read and the raise.
func confirmFences(ctx context.Context, nodes flavor.Nodes, names []string, token client.Fence, req TakeRequest) error {
	behind, err := checkFences(ctx, nodes, names, token, req)
	if err != nil || len(behind) == 0 {
		return err
	}
	if err := raiseFences(ctx, nodes, nodesOf(behind)); err != nil {
		return err
	}
	behind, err = checkFences(ctx, nodes, nodesOf(behind), token, req)
	if err != nil {
		return err
	}
	var errs []error
	for _, o := range behind {
		raised := RecordFence{Cluster: token.Cluster, Generation: token.Generation}
		if o.Fence == nil {
			errs = append(errs, fmt.Errorf("%s holds no fence after this run raised it to %s", o.Node, raised))
			continue
		}
		errs = append(errs, fmt.Errorf("%s holds fence %s from %s after this run raised it to %s", o.Node,
			RecordFence{Cluster: o.Fence.GetCluster(), Generation: o.Fence.GetGeneration()},
			cmp.Or(o.Fence.GetExecutor(), "an unnamed executor"), raised))
	}
	return errors.Join(errs...)
}

// checkFences reads the fences of list and returns those older than token, or the first
// takeover: a newer fence, or the token's generation from another executor, or a trust generation
// newer than req's store. A node that answers without a fence is behind too, with a nil Fence:
// chalkd always holds the fence it accepted. A node that does not answer is left out.
func checkFences(ctx context.Context, nodes flavor.Nodes, list []string, token client.Fence, req TakeRequest) ([]Observed, error) {
	read, down, unread, trust := readFences(ctx, nodes, list)
	if err := CheckTrust(req.TrustGeneration, req.Secrets, trust); err != nil {
		return nil, err
	}
	var behind []Observed
	for _, name := range list {
		if !down[name] && !slices.ContainsFunc(read, func(o Observed) bool { return o.Node == name }) {
			behind = append(behind, Observed{Node: name})
		}
	}
	for _, o := range read {
		g, ex := o.Fence.GetGeneration(), o.Fence.GetExecutor()
		switch {
		case g > token.Generation || g == token.Generation && ex != token.Executor:
			return nil, &TakenOverError{Node: o.Node, Accepted: RecordFence{Cluster: o.Fence.GetCluster(), Generation: g}}
		case g < token.Generation:
			behind = append(behind, o)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(unread)) {
		return nil, fmt.Errorf("%s: reading the fence back: %w", name, unread[name])
	}
	slices.SortFunc(behind, func(a, b Observed) int { return cmp.Compare(a.Node, b.Node) })
	return behind, nil
}

// nodesOf are the nodes of os.
func nodesOf(os []Observed) []string {
	var names []string
	for _, o := range os {
		names = append(names, o.Node)
	}
	return names
}

// Seed is ctx carrying the fence of rec without a new generation, for an install, which seeds the
// new node with the cluster's current token and the executor that took it, executor when the
// record names none; ctx as it is without a record or its fence. It takes no run lock, so installs
// of a cluster's nodes run side by side.
func Seed(ctx context.Context, rec *Record, executor string) context.Context {
	if rec == nil || rec.Fence.Generation == 0 {
		return ctx
	}
	return client.WithFence(ctx, client.Fence{Cluster: rec.Fence.Cluster, Generation: rec.Fence.Generation, Executor: cmp.Or(rec.Fence.Executor, executor)})
}

// NewestFence is the newest fence of cluster that the nodes of names hold, read as Take reads
// them, and the node that holds it; ok is false when no node that answered holds one of cluster.
// Nodes that do not answer are left out.
func NewestFence(ctx context.Context, nodes flavor.Nodes, names []string, cluster string) (newest Observed, ok bool) {
	all, _, _, _ := readFences(ctx, nodes, names)
	for _, o := range all {
		if o.Fence.GetCluster() == cluster && o.Fence.GetGeneration() > newest.Fence.GetGeneration() {
			newest, ok = o, true
		}
	}
	return newest, ok
}

// fenceCallTimeout bounds each call that reads or raises a node's fence, so a node that accepts
// connections but does not answer holds a command up briefly, not for client.CallTimeout.
const fenceCallTimeout = 10 * time.Second

// readFences reads the fence of each node of names, side by side, in name order; nodes that do
// not answer, or hold none, are left out. down are the nodes that did not answer or whose read
// failed, and unread those of them that failed for another reason than not answering, with it,
// such as a node whose Status names its fence section unreadable. trust are the trust generations
// the nodes that answered report, from the same Status, by node; nodes that report none are left
// out.
func readFences(ctx context.Context, nodes flavor.Nodes, names []string) (all []Observed, down map[string]bool, unread map[string]error, trust map[string]uint64) {
	found := make([]*nodev1.Fence, len(names))
	generations := make([]uint64, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, fenceCallTimeout)
			defer cancel()
			errs[i] = nodes.Call(ctx, name, func(conn *client.Conn) error {
				st, err := conn.Status(ctx, &nodev1.StatusRequest{})
				if err != nil {
					return err
				}
				// The trust generation is reported apart from the fence, so a node whose fence
				// can't be read still refuses a stale store.
				generations[i] = st.GetTrustState().GetGeneration()
				for _, e := range st.GetErrors() {
					if e.GetSection() == "fence" {
						return fmt.Errorf("reading the fence: %s", e.GetMessage())
					}
				}
				found[i] = st.GetFence()
				return nil
			})
		})
	}
	wg.Wait()
	down, trust = map[string]bool{}, map[string]uint64{}
	for i, name := range names {
		if generations[i] != 0 {
			trust[name] = generations[i]
		}
		if errs[i] != nil {
			down[name] = true
			if answered(errs[i]) {
				if unread == nil {
					unread = map[string]error{}
				}
				unread[name] = errs[i]
			}
		}
		if found[i] != nil {
			all = append(all, Observed{Node: name, Fence: found[i]})
		}
	}
	slices.SortFunc(all, func(a, b Observed) int { return cmp.Compare(a.Node, b.Node) })
	return all, down, unread, trust
}

// updateTrust gives bundle to each node whose trust generation, as held reports it, is older than
// the bundle's, side by side, and returns those that took it in name order. Nodes that do not
// answer are left out; a node that refuses the bundle fails it.
func updateTrust(ctx context.Context, nodes flavor.Nodes, held map[string]uint64, bundle *nodev1.TrustBundle) ([]string, error) {
	var behind []string
	for _, name := range slices.Sorted(maps.Keys(held)) {
		if held[name] < bundle.GetGeneration() {
			behind = append(behind, name)
		}
	}
	errs := make([]error, len(behind))
	took := make([]bool, len(behind))
	var wg sync.WaitGroup
	for i, name := range behind {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, fenceCallTimeout)
			defer cancel()
			err := nodes.Call(ctx, name, func(conn *client.Conn) error {
				_, err := conn.UpdateTrust(ctx, &nodev1.UpdateTrustRequest{Trust: bundle})
				return err
			})
			switch {
			case err == nil:
				took[i] = true
			case answered(err):
				errs[i] = fmt.Errorf("%s holds trust generation %d and refused the secrets file's %d: %w", name, held[name], bundle.GetGeneration(), err)
			}
		})
	}
	wg.Wait()
	var updated []string
	for i, name := range behind {
		if took[i] {
			updated = append(updated, name)
		}
	}
	return updated, errors.Join(errs...)
}

// answered reports whether err is not a node that could not be reached or did not answer in
// time: a refusal, as of the credentials, or a node chalkctl could not address.
func answered(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeCanceled:
		return false
	}
	return true
}

// raiseFences raises each node of names to ctx's fence with NodeService.Fence, side by side. A
// node that holds a newer fence, or the same one from another executor, fails it with its
// STALE_FENCE refusal, which it returns first; a node that answers but fails otherwise fails it
// too, as it would keep admitting the previous executor. Nodes that do not answer are left out.
func raiseFences(ctx context.Context, nodes flavor.Nodes, names []string) error {
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, fenceCallTimeout)
			defer cancel()
			err := nodes.Call(ctx, name, func(conn *client.Conn) error {
				_, err := conn.Fence(ctx, &nodev1.FenceRequest{})
				return err
			})
			if err != nil && answered(err) {
				errs[i] = err
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if client.IsReason(err, reason.StaleFence) {
			return err
		}
	}
	return errors.Join(errs...)
}

// ErrFenced is the error of a run a newer executor's fence stopped; the error that carries it
// wraps the node's STALE_FENCE refusal too.
var ErrFenced = errors.New("another run took over the cluster")

// Fenced reports whether err is, or wraps, a node's STALE_FENCE refusal, and the token the node
// accepted, as "lab/44": also one joined after another node's error that names another reason.
func Fenced(err error) (accepted string, ok bool) {
	if err == nil {
		return "", false
	}
	if t, ok := errors.AsType[*TakenOverError](err); ok {
		return t.Accepted.String(), true
	}
	if r, md := client.ReasonOf(err); r == reason.StaleFence {
		return md["accepted"], true
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return Fenced(u.Unwrap())
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if accepted, ok := Fenced(e); ok {
				return accepted, true
			}
		}
	}
	return "", false
}
