package rotation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
)

// parallel is how many nodes Converge brings to a convergence at a time.
const parallel = 8

// Run is a Step as a flavor's rotation sees it: the secrets as the Step loaded them, the nodes that
// take part, and calls to them with the secrets' credentials. Its methods may be called from
// several goroutines, as Converge calls a Convergence's functions.
type Run struct {
	d   *Driver
	s   clustersecrets.Secrets
	rot clustersecrets.Rotation
	// cluster is the name of the cluster the nodes are of, in the secrets file.
	cluster string
	// descriptor is the compiled descriptor of the request's bundle, whose roles cut the nodes'
	// materials when no flavor of the Driver declares roles; nil without one.
	descriptor *orchestration.Compiled
	// all are the nodes passed, nodes those that take part: all but the revoked ones.
	all, nodes []Node
	// store and version are the Step's Store and the version its Load returned, which a batch of
	// deliveries checks the Store still holds.
	store   Store
	version string

	// mu guards warnings, stale, the Driver's memo of deliveries, lines and what was done, and its
	// Say.
	mu       sync.Mutex
	warnings []string
	// stale is why the Run delivers nothing more: the Store moved on from version, or its Load
	// failed.
	stale error
	// lateSwitch is set once a delivery that Switches was held back until the secrets record it.
	lateSwitch bool
}

func (d *Driver) newRun(s clustersecrets.Secrets, cluster string, nodes []Node) *Run {
	r := &Run{d: d, s: s, cluster: cluster, all: nodes}
	if rot := s.RotationOf(cluster); rot != nil {
		r.rot = *rot
	}
	for _, n := range nodes {
		if _, revoked := d.m.revoked[n.Name]; !revoked {
			r.nodes = append(r.nodes, n)
		}
	}
	return r
}

// progress is the Progress of the Step after it saved t.
func (r *Run) progress(s clustersecrets.Secrets, t Transition) Progress {
	p := progressOf(s, r.cluster)
	r.mu.Lock()
	p.Saved, p.Warnings = t, slices.Clone(r.warnings)
	r.mu.Unlock()
	return p
}

// Secrets are the secrets as the Step loaded them.
func (r *Run) Secrets() clustersecrets.Secrets { return r.s }

// Rotation is the rotation the Step runs: the zero Rotation of the target in its accept phase
// before it begins.
func (r *Run) Rotation() clustersecrets.Rotation { return r.rot }

// Target is what the Step rotates.
func (r *Run) Target() clustersecrets.Target {
	return clustersecrets.TargetOf(r.cluster, &r.rot)
}

// clusterOf is the cluster of the node, in the secrets file.
func (r *Run) clusterOf(n Node) string {
	if n.Cluster != "" {
		return n.Cluster
	}
	return r.cluster
}

// clusters are the clusters of the nodes passed, in name order: the target's alone but for the
// OS CA's rotation, which runs on the nodes of every cluster.
func (r *Run) clusters() []string {
	seen := map[string]bool{}
	for _, n := range r.all {
		seen[r.clusterOf(n)] = true
	}
	if len(seen) == 0 {
		return []string{r.cluster}
	}
	return slices.Sorted(maps.Keys(seen))
}

// of is the run as the nodes of the cluster see it, as a flavor of the cluster reads them; the
// run itself for its target's cluster.
func (r *Run) of(cluster string) *Run {
	if cluster == r.cluster {
		return r
	}
	in := func(nodes []Node) []Node {
		var out []Node
		for _, n := range nodes {
			if r.clusterOf(n) == cluster {
				out = append(out, n)
			}
		}
		return out
	}
	return &Run{d: r.d, s: r.s, rot: r.rot, cluster: cluster, descriptor: r.descriptor, all: in(r.all), nodes: in(r.nodes), store: r.store, version: r.version}
}

// Nodes are the nodes that take part, the revoked ones left out, in the order the caller passed.
func (r *Run) Nodes() []Node { return r.nodes }

// names are the names of the nodes that take part.
func (r *Run) names() []string {
	names := make([]string, len(r.nodes))
	for i, n := range r.nodes {
		names[i] = n.Name
	}
	return names
}

// Timeout bounds each call to a node and each step a control plane runs.
func (r *Run) Timeout() time.Duration { return r.d.timeout() }

// LookTimeout bounds a look at a node, as its status, the Info of a dial or what a flavor asks a
// node before it sends it anything: a node that does not answer one within client.CallTimeout is
// not answering, however long Timeout allows a delivery.
func (r *Run) LookTimeout() time.Duration { return min(r.Timeout(), client.CallTimeout) }

// Say says a line of the rotation's progress.
func (r *Run) Say(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.d.say(format, args...)
}

// SayOnce says a line once in a phase not yet applied: not again on later Steps of the Driver,
// nor at all once every node applied the phase.
func (r *Run) SayOnce(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rot.Applied || r.d.m.once[line] {
		return
	}
	r.d.m.once[line] = true
	r.d.say("%s", line)
}

// Done records that what was done now in the rotation, for Last to say on later Steps of the
// Driver.
func (r *Run) Done(what string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.d.m.done == nil {
		r.d.m.done = map[string]time.Time{}
	}
	r.d.m.done[what] = time.Now()
}

// Last is when Done last recorded what in the rotation; zero when it did not on this Driver, as
// after the Driver was replaced. A flavor bounds how often it does something costly with it, as a
// guard that does what it waits for again on every Step.
func (r *Run) Last(what string) time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.d.m.done[what]
}

// node is the node passed of the name.
func (r *Run) node(name string) (Node, error) {
	for _, n := range r.all {
		if n.Name == name {
			return n, nil
		}
	}
	return Node{}, fmt.Errorf("%s is not among the nodes of the rotation", name)
}

// Call runs fn on a connection to the installed node name, as Driver.Call does. Its error names
// the node.
func (r *Run) Call(ctx context.Context, name string, fn func(conn *client.Conn) error) error {
	n, err := r.node(name)
	if err != nil {
		return err
	}
	if r.d.Call != nil {
		return r.d.Call(ctx, r.s, n, fn)
	}
	if r.d.Client == "" {
		return errors.New("the rotation driver names no client to issue its admin certificate to")
	}
	cert, err := sdk.AdminCertificate(r.s, r.d.Client, time.Now())
	if err != nil {
		return err
	}
	dialCtx, cancel := context.WithTimeout(ctx, r.LookTimeout())
	defer cancel()
	conn, _, err := sdk.DialInstalled(dialCtx, n.Address, r.s, r.clusterOf(n), n.Name, cert)
	if err != nil {
		return flavor.Named(n.Name, err)
	}
	defer conn.Close()
	return flavor.Named(n.Name, fn(conn))
}

// Status reads a node's status, waiting for it no longer than LookTimeout.
func (r *Run) Status(ctx context.Context, name string) (*nodev1.StatusResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, r.LookTimeout())
	defer cancel()
	var st *nodev1.StatusResponse
	err := r.Call(ctx, name, func(conn *client.Conn) error {
		var err error
		st, err = conn.Status(ctx, &nodev1.StatusRequest{})
		return err
	})
	return st, err
}

// Deliver sends a node what req carries; the node's warnings go to the Step's.
func (r *Run) Deliver(ctx context.Context, name string, req *nodev1.ApplyConfigRequest) error {
	ctx, cancel := context.WithTimeout(ctx, r.Timeout())
	defer cancel()
	return r.Call(ctx, name, func(conn *client.Conn) error {
		resp, err := conn.ApplyConfig(ctx, req)
		if err != nil {
			return err
		}
		r.mu.Lock()
		for _, w := range resp.GetWarnings() {
			r.warnings = append(r.warnings, name+": "+w)
		}
		r.mu.Unlock()
		return nil
	})
}

// DeliverMaterials sends a node its materials, cut from the secrets as they are now by the
// declarations its Node carries; a node whose image declares none gets nothing.
func (r *Run) DeliverMaterials(ctx context.Context, name string) error {
	n, err := r.node(name)
	if err != nil {
		return err
	}
	ms, err := r.cut(n)
	if err != nil || ms == nil {
		return err
	}
	return r.Deliver(ctx, name, &nodev1.ApplyConfigRequest{Materials: ms})
}

// ViaFirst calls fn on the first of the nodes named that answers: it moves on past those whose
// error next accepts. It returns the node that answered; the error names the node that gave it.
func (r *Run) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return flavor.ViaFirst(ctx, r.Call, names, next, fn)
}

// cut is the node's materials, cut from the secrets as they are now by the declarations its Node
// carries, for the role the flavors of its cluster give it, or else its image's descriptor.
func (r *Run) cut(n Node) (*nodev1.Materials, error) {
	c := r.clusterOf(n)
	return sdkmaterials.For(r.d.Flavors, r.descriptor, r.s, c, n.Declarations, n.Name, n.Documents, time.Now())
}

// NodeCAHolders are the nodes that take part that hold the node CA: those a flavor names as
// holders, cluster by cluster in the flavors' order, then those whose image's declarations give
// them the node CA, as with a flavor out of tree, in the order the caller passed; each once.
func (r *Run) NodeCAHolders() []string {
	var names []string
	for _, c := range r.clusters() {
		cr := r.of(c)
		for _, f := range r.d.Flavors {
			h, ok := f.(flavor.NodeCAHolders)
			if !ok {
				continue
			}
			for _, name := range h.NodeCAHolders(cr.Cluster()) {
				if !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
	}
	for _, n := range r.nodes {
		if !slices.Contains(names, n.Name) && r.declaredHolder(n) {
			names = append(names, n.Name)
		}
	}
	return names
}

// declaredHolder reports whether the node's materials, cut by the declarations its image carries,
// hold the node CA. A node whose cut fails holds none here; its delivery says why.
func (r *Run) declaredHolder(n Node) bool {
	if n.Declarations == nil {
		return false
	}
	ms, err := r.cut(n)
	return err == nil && slices.ContainsFunc(ms.GetMaterials(), func(m *nodev1.Material) bool { return m.GetName() == materials.NodeCA })
}

// checkHolders refuses a node CA holder whose cut holds no node CA: a rotation delivers it the
// node CA with its materials, cut as DeliverMaterials cuts them, so the rotation would wait for it
// in vain.
func (r *Run) checkHolders() error {
	for _, name := range r.NodeCAHolders() {
		n, err := r.node(name)
		if err != nil {
			return err
		}
		if n.Declarations == nil {
			return fmt.Errorf("%s holds the node CA, but its image declares no materials (it has no %s), so no rotation can deliver it the node CA; run an image on %s that declares them first", name, contract.SecretsFile, name)
		}
		ms, err := r.cut(n)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if !slices.ContainsFunc(ms.GetMaterials(), func(m *nodev1.Material) bool { return m.GetName() == materials.NodeCA }) {
			return fmt.Errorf("%s holds the node CA, but the materials its image declares give it no %s, so no rotation can deliver it the node CA; run an image on %s whose %s shares %s with it first", name, materials.NodeCA, name, contract.SecretsFile, materials.NodeCA)
		}
	}
	return nil
}

// Convergence is what Converge brings a node to.
type Convergence struct {
	// What is what a NodeWait waits for after the node's name, such as "to trust the OS CAs".
	What string
	// Done and Already are formats of the node's name said once a node confirms, Already in
	// place of Done for a node that confirmed before the driver sent it anything; empty says
	// nothing.
	Done, Already string
	// Deliver sends the node what it is to confirm. Converge calls Deliver and Check for up to
	// eight nodes at once, so both must be safe for concurrent use.
	Deliver func(ctx context.Context, name string) error
	// Check passes once the node's status confirms it; it may call the node, as for its flavor's
	// state.
	Check func(ctx context.Context, name string, st *nodev1.StatusResponse) error
	// Switches is set when the delivery is the switch, sent to a node that missed it, in the
	// refresh: the Step that would send it first saves the secrets with the late switch marked
	// (clustersecrets.Secrets.MarkLateSwitch) and sends it on the next one, and the refresh
	// recorded applied after it moves the rotation's switch time to then, so it stays when every
	// node last applied the switch.
	Switches bool
}

// Converge brings the nodes named to c side by side, a few at a time: each node that does not
// confirm c is sent its delivery, unless the Driver sent it less than Timeout ago, and is looked
// at once more. Every node is tried, also after a delivery to another failed. It returns the
// nodes that have not confirmed c, in order.
func (r *Run) Converge(ctx context.Context, names []string, c Convergence) []NodeWait {
	results, current := make([]*NodeWait, len(names)), r.fence(ctx)
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallel)
	for i, name := range names {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = r.converge(ctx, name, c, current, nil)
		})
	}
	wg.Wait()
	var waits []NodeWait
	for i, w := range results {
		if w == nil {
			r.confirmed(names[i], c)
			continue
		}
		waits = append(waits, *w)
	}
	return waits
}

// ConvergeInTurn brings the nodes named to c one at a time, as control planes restart one at a
// time so etcd keeps its quorum: it sends at most one node its delivery per Step, the first in
// order that does not confirm c, and only once ready passes for every node before it and for it.
// It relies on names coming in the same order on every Step, as Driver.Step asks of its nodes: a
// node sent c on an earlier Step holds back only the nodes after it. While the phase is not
// applied, ready also passes for each node that confirms c before the next one's turn, and for
// the last one before the phase is; in an applied phase, so it does for a node the Driver sent c
// since, as one added late, before it counts. It stops at the first node that fails either.
func (r *Run) ConvergeInTurn(ctx context.Context, names []string, c Convergence, ready func(ctx context.Context, name string) *NodeWait) []NodeWait {
	// confirmed are the nodes before the one converged, which, in an applied phase, ready is
	// asked about only before a delivery.
	var confirmed []string
	current := r.fence(ctx)
	before := func(ctx context.Context, name string) *NodeWait {
		if r.rot.Applied {
			for _, prev := range confirmed {
				if w := ready(ctx, prev); w != nil {
					return w
				}
			}
		}
		return ready(ctx, name)
	}
	for _, name := range names {
		if w := r.converge(ctx, name, c, current, before); w != nil {
			return []NodeWait{*w}
		}
		// In an applied phase, a node the Driver sent c since counts only once ready passes for it.
		if !r.rot.Applied || r.sentLate(name, c) {
			if w := ready(ctx, name); w != nil {
				return []NodeWait{*w}
			}
		}
		confirmed = append(confirmed, name)
		r.confirmed(name, c)
	}
	return nil
}

// sentLate reports whether the Driver sent the node c after the phase was applied.
func (r *Run) sentLate(name string, c Convergence) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.d.m.lateSent[deliveryKey(name, c)]
}

// deliveryKey is the key of a node's delivery of c in the Driver's memo.
func deliveryKey(name string, c Convergence) string { return c.What + "\x00" + name }

// converge brings one node to c: nil once it confirms c. It sends the delivery only once current
// passes, and with ready only once ready passes too, and then looks at the node again only on a
// later Step, as a node that applies it restarts what the next look needs.
func (r *Run) converge(ctx context.Context, name string, c Convergence, current func() bool, ready func(ctx context.Context, name string) *NodeWait) *NodeWait {
	wait := func(err error) *NodeWait { return &NodeWait{Node: name, What: name + " " + c.What, Err: err} }
	err := r.check(ctx, name, c)
	if err == nil {
		return nil
	}
	r.mu.Lock()
	at, sent := r.d.m.delivered[deliveryKey(name, c)]
	r.mu.Unlock()
	if sent && time.Since(at) < r.Timeout() {
		return wait(err)
	}
	if ready != nil {
		if w := ready(ctx, name); w != nil {
			return w
		}
	}
	if !current() {
		return wait(ErrConflict)
	}
	if c.Switches && !r.rot.LateSwitch {
		r.mu.Lock()
		r.lateSwitch = true
		r.mu.Unlock()
		return wait(errors.New("the secrets record the late switch before it is sent"))
	}
	if r.rot.Applied {
		r.mu.Lock()
		r.d.m.late = true
		r.d.m.lateSent[deliveryKey(name, c)] = true
		r.mu.Unlock()
	}
	if derr := c.Deliver(ctx, name); derr != nil {
		// A delivery that ran out of time may still be applied on the node: it is sent again
		// after Timeout, as one not confirmed.
		if errors.Is(derr, context.DeadlineExceeded) || connect.CodeOf(derr) == connect.CodeDeadlineExceeded {
			r.mu.Lock()
			r.d.m.delivered[deliveryKey(name, c)] = time.Now()
			r.mu.Unlock()
		}
		w := wait(flavor.Named(name, derr))
		w.Failed = true
		return w
	}
	r.mu.Lock()
	r.d.m.delivered[deliveryKey(name, c)] = time.Now()
	r.mu.Unlock()
	if ready != nil {
		return wait(err)
	}
	if err = r.check(ctx, name, c); err != nil {
		return wait(err)
	}
	return nil
}

// fence is the check of a batch of deliveries, a Converge or ConvergeInTurn, that the Store still
// holds the version the Step loaded: it loads the Store before the batch's first delivery, once,
// and passes while the version is the same. Once it fails, the Run delivers nothing more and the
// Step fails with staleErr, so a Step whose secrets another writer superseded never hands a
// node what they issued.
func (r *Run) fence(ctx context.Context) func() bool {
	return sync.OnceValue(func() bool {
		if r.staleErr() != nil {
			return false
		}
		_, version, err := r.store.Load(ctx)
		if err == nil && version != r.version {
			err = fmt.Errorf("delivered nothing more: %w", ErrConflict)
		}
		if err != nil {
			r.mu.Lock()
			r.stale = err
			r.mu.Unlock()
		}
		return err == nil
	})
}

// staleErr is why the Run delivers nothing more: an error that wraps ErrConflict once the Store
// moved on from the version the Step loaded, or the error of the Load that looked; nil while it
// delivers.
func (r *Run) staleErr() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stale
}

// check looks at whether the node confirms c.
func (r *Run) check(ctx context.Context, name string, c Convergence) error {
	st, err := r.Status(ctx, name)
	if err != nil {
		return err
	}
	return c.Check(ctx, name, st)
}

// confirmed says once that the node confirmed c: Already, when set, for a node the Driver sent
// nothing of c in this phase, else Done.
func (r *Run) confirmed(name string, c Convergence) {
	r.mu.Lock()
	_, sent := r.d.m.delivered[deliveryKey(name, c)]
	r.mu.Unlock()
	format := c.Done
	if !sent && c.Already != "" {
		format = c.Already
	}
	if format != "" {
		r.SayOnce("  "+format, name)
	}
}

// wantsLateSwitch reports whether a delivery that Switches was held back until the secrets record
// the late switch.
func (r *Run) wantsLateSwitch() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lateSwitch
}

// hold leaves the nodes the waits name out of the Run's nodes, as those whose certificates were
// not checked against their cutoffs yet.
func (r *Run) hold(waits []NodeWait) {
	r.nodes = slices.DeleteFunc(r.nodes, func(n Node) bool {
		return slices.ContainsFunc(waits, func(w NodeWait) bool { return w.Node == n.Name })
	})
}
