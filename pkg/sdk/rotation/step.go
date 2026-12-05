package rotation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// DefaultTimeout bounds each call of a Step to a node when Driver.Timeout is zero.
const DefaultTimeout = 10 * time.Minute

// NodeRequeue is the RequeueAfter of a Step that waits for nodes.
const NodeRequeue = 5 * time.Second

// GuardRequeue is the RequeueAfter of a Step that waits for a guard without Until, which only a
// change on the nodes passes.
const GuardRequeue = time.Minute

// Node is a node that takes part in a rotation, as the caller knows it.
type Node struct {
	// Name is the node's name, which its certificate carries.
	Name string
	// Address is where its chalkd answers, host:port; a Driver.Call of its own may ignore it.
	Address string
	// Documents are the node's config documents, which the flavors read the node's part from,
	// such as its Kubernetes type, and its materials are cut for.
	Documents []config.Document
	// Declarations are what the node's image declares of its managed materials, which its
	// materials are cut by, as the caller reads them from the image itself, never from the node;
	// nil cuts none.
	Declarations *materials.Declarations
	// Cluster is the cluster the node is of, in the secrets file; empty is the cluster of the
	// Request's target. The OS CA's rotation runs on the nodes of every cluster, each of its own.
	Cluster string
}

// Proceed is how far a rotation may go past the pauses its target asks for.
type Proceed string

const (
	// ProceedAccept stops at the first pause: after the accept phase where the target pauses
	// there, else after the refresh.
	ProceedAccept Proceed = "accept"
	// ProceedSwitch goes past the pause after the accept phase and stops after the refresh.
	ProceedSwitch Proceed = "switch"
	// ProceedFinish goes past every pause, to the end of the finish.
	ProceedFinish Proceed = "finish"
)

// Request is what a Step is to do.
type Request struct {
	// Target is what rotates: the OS CA, or a cluster's node CA, material or group, of the cluster
	// the nodes passed are of. A Step refuses with *clustersecrets.ErrRotationRuns while the
	// secrets record a rotation of another target in that cluster.
	Target clustersecrets.Target
	// Declarations are what the images of the target's cluster declare, which a begin generates
	// the new values from and the driver finds the rotator of the target by; nil for the OS CA
	// and the node CA.
	Declarations *materials.Declarations
	// Begin starts a rotation of Target when the secrets record none; without it such a Step
	// fails with ErrNoRotation.
	Begin bool
	// Proceed is how far the rotation may go; empty is ProceedAccept.
	Proceed Proceed
	// Now, with ProceedFinish, finishes although an overridable guard asks to wait, as the
	// service-account key's does until the cluster's token lifetime has passed since its switch.
	// It never removes an old value data still needs, as an encryption key etcd still holds
	// objects under.
	Now bool
	// IgnoreRevoked has every node passed take part: the flavors are not asked which nodes are
	// revoked. The caller then refreshes the revocations of the revoked nodes it handed
	// something, as Driver.BeforePhase lets it find them, and passes KeepRevoked if that fails.
	IgnoreRevoked bool
	// KeepRevoked has the Step that ends a rotation prune no revoked node, as after the caller
	// failed to refresh the revocations of revoked nodes it handed something.
	KeepRevoked bool
}

// Progress is what a Step did and what the rotation waits for.
type Progress struct {
	// Rotation is the rotation the secrets record of the target's cluster after the Step; nil
	// once it ended.
	Rotation *clustersecrets.Rotation
	// Saved is the transition the Step saved; TransitionNone when it saved nothing. A Step saves
	// at most one.
	Saved Transition
	// WaitingFor is what keeps the rotation from moving on; zero when the next Step moves on.
	WaitingFor WaitingFor
	// RequeueAfter is how long to wait before the next Step: NodeRequeue while nodes are waited
	// for, until a guard with Until passes by itself, GuardRequeue at a guard without one. Zero
	// with WaitingFor zero and Finished nil: step again now. Zero at a gate: nothing to do until
	// the Request changes, as a rotation waiting at a pause moves on only once the Request does.
	RequeueAfter time.Duration
	// Finished is set by the Step that ended the rotation.
	Finished *Finished
	// Warnings are what the Step warns of without failing, such as a node's warnings of a
	// delivery, as "<node>: <warning>", or a prune that was skipped. A prune that failed is in
	// Finished.PruneFailed.
	Warnings []string
}

// WaitingFor is what a rotation waits for; at most one of its fields is set.
type WaitingFor struct {
	// Proceed is the pause the Request's Proceed does not pass.
	Proceed *Gate
	// Guard is a wait the target asks for before its finish.
	Guard *Guard
	// Nodes are the nodes that have not confirmed the phase yet, in the order passed.
	Nodes []NodeWait
}

// Gate is a pause a target asks for once every node applied a phase, for the operator to act
// before the rotation goes on, such as to issue new client files.
type Gate struct {
	Target clustersecrets.Target
	// Phase is the applied phase the pause follows: accept or refresh.
	Phase clustersecrets.Phase
	// Next is the least Proceed that goes past it.
	Next Proceed
	// Notes are what the flavor found on the nodes for the operator to act on, such as the
	// Secrets that hold tokens of the old service-account key; usually none.
	Notes []string
}

// Guard is a wait a target asks for before its finish, such as the token lifetime in which the
// tokens of the old service-account key expire, or objects etcd holds under the old encryption key.
type Guard struct {
	Target clustersecrets.Target
	// Reason says what is waited for, such as "tokens signed with the old service-account key
	// are renewed until <time>".
	Reason string
	// Until is when the guard passes by itself; zero when only a change on the nodes passes it.
	Until time.Time
	// Overridable is set when Request.Now goes past it.
	Overridable bool
}

// NodeWait is a node that has not confirmed the phase.
type NodeWait struct {
	// Node is the node's name.
	Node string
	// What is what is waited for, as it follows "waiting for ", such as "w1 to trust the OS CAs"
	// or "etcd's members to be healthy".
	What string
	// Err is why the last look did not pass, or the failed delivery's error.
	Err error
	// Failed is set when a delivery to the node failed, rather than not being confirmed yet.
	Failed bool
	// Unanswered is set when the node's chalkd did not answer a look the driver needs before
	// it sends the node anything, as a control plane's etcd members before its turn.
	Unanswered bool
}

// Finished is what the end of a rotation leaves.
type Finished struct {
	Target clustersecrets.Target
	// State is the state of the nodes, which follows "rotation <target> is finished: ".
	State string
	// Advice is what the finish cannot reach, such as client files to issue again; empty
	// without any.
	Advice string
	// Pruned are the lines of the flavors' prunes of their revoked nodes, which say what each
	// dropped.
	Pruned []string
	// PruneFailed are the prunes that failed, as "the revoked nodes were not pruned: <error>",
	// for the caller to say how to prune once the error is fixed. The rotation ended all the
	// same.
	PruneFailed []string
}

// PhaseError is a Step's failure within the phase the rotation is in. A later Step continues
// the phase: what the failed Step delivered stays delivered.
type PhaseError struct {
	Target   clustersecrets.Target
	Rotation clustersecrets.Rotation
	// Started is false when the phase stopped before the Step sent any node anything, as when no
	// flavor could say which nodes are revoked.
	Started bool
	Err     error
}

func (e *PhaseError) Error() string { return e.Err.Error() }
func (e *PhaseError) Unwrap() error { return e.Err }

// RevokedError is the error of a Step whose flavor could not say which nodes it lists as revoked:
// no phase runs then, so no revoked node is handed a certificate. Request.IgnoreRevoked runs the
// rotation on every node passed instead. While the secrets record a rotation, the Step's error
// is a PhaseError, not Started, that wraps it; before a rotation begins it is the RevokedError
// itself. Once a read of the Driver passed in the rotation, a read that fails is no error: the
// nodes that read checked go on with its list, and the others wait as NodeWaits until a read
// passes.
type RevokedError struct {
	Flavor string
	Err    error
}

func (e *RevokedError) Error() string {
	return e.Err.Error() + "; the rotation runs only once the " + e.Flavor + " flavor says which nodes are revoked, so it never hands a certificate to a revoked node"
}

func (e *RevokedError) Unwrap() error { return e.Err }

// ErrNoRotation is the error of a Step without Request.Begin while the secrets record no rotation.
var ErrNoRotation = errors.New("the secrets record no rotation")

// Driver runs the Steps of rotations. Between calls it remembers, for the phase the rotation is
// in, which nodes it delivered to and what it said, so a Step neither sends a node a delivery it
// is still applying nor repeats a line, and which nodes it skips as revoked. A caller that loses
// its Driver, as a controller that restarts, loses no progress: the next Step finds the phase on
// the nodes and in the Store. Calls on one Driver run one at a time.
//
// A Driver serves one cluster, the one of its target, or the nodes of every cluster for the OS
// CA's rotation: keep one Driver per cluster and never share it between clusters. It forgets what
// it remembers once the Store records another rotation than the one it remembers, told apart by
// the Rotation's Target and Begun, as when a rotation ended and another began without the Driver.
//
// One Driver at a time may step a cluster's rotation, as chalkctl holds the cluster's run lock and
// a provider steps only while it holds its leader election: two writers that step one rotation at
// once are not supported, since a Step delivers what it issued from its Load before its Save finds the
// conflict. As a defence, a Step loads the Store again before each batch of deliveries, and once
// the version moved on since its Load it delivers nothing more and fails with ErrConflict.
type Driver struct {
	// Flavors are the flavors the caller knows: they run the rotations of the targets they claim,
	// give the nodes' roles their materials are cut for and say which nodes are revoked and hold
	// the node CA.
	Flavors flavor.Set
	// ClusterFlavors, when set, are the flavors of each cluster by name, for the OS CA's rotation
	// over the nodes of several clusters; a cluster it lacks has Flavors.
	ClusterFlavors map[string]flavor.Set
	// Client names the caller in the admin certificates the driver issues from the secrets, as
	// chalkd's logs carry it, such as a provider's name. Call replaces the dialling that needs it.
	Client string
	// Timeout bounds each call to a node and each step a control plane runs for a rotation, such
	// as the rewrite of the encrypted objects; zero is DefaultTimeout. A delivery a node has not
	// confirmed within it is sent again.
	Timeout time.Duration
	// Say, when set, receives each line of the rotation's progress.
	Say func(format string, args ...any)
	// Call, when set, runs fn on a connection to the installed node n, verified by the OS CAs s
	// trusts and with an admin certificate of s, and closes it; its error names the node, as
	// flavor.Named does. Nil dials n.Address with sdk.DialInstalled. Run.Converge calls it for up
	// to eight nodes at once, so it must be safe for concurrent use.
	Call func(ctx context.Context, s clustersecrets.Secrets, n Node, fn func(conn *client.Conn) error) error
	// BeforePhase, when set, runs before a Step first sends anything of a phase, with the names of
	// the nodes that take part that it was not passed yet in the phase, as a caller reads which of
	// them are revoked under Request.IgnoreRevoked: at the first Step of a phase not applied yet,
	// and in an applied phase, which still converges a node that does not confirm it, as one added
	// since, right before the first delivery. The Step at which every node then confirms the
	// applied phase records it applied again, so the caller acts on what it read, as after any
	// phase applied, before the next Step moves on. It runs once per Driver, phase and whether the
	// phase is applied, and again for nodes passed since: with a fresh Driver for every Step, on
	// every Step that reaches it.
	BeforePhase func(ctx context.Context, s clustersecrets.Secrets, nodes []string)

	mu sync.Mutex
	m  memo
}

// memo is what a Driver remembers between Steps, of one rotation. A Driver that lost it sends a
// node that has not confirmed a phase the delivery again, which the node applies as before. What
// it lost of the deliveries to nodes added late, when the Driver was replaced between such a
// delivery and its confirmation, lets the rotation move on from an applied phase without recording
// it applied again, and without asking ConvergeInTurn's ready about the node once more; the switch
// time does not depend on it, since the secrets record a late switch before it is sent.
type memo struct {
	// rotation is the rotation the memo is of; the zero key stands for none.
	rotation rotationKey
	// phase is the phase delivered, once and late belong to, and said the one whose first line
	// was said.
	phase, said phaseKey
	// before is the phase BeforePhase last ran for, and whether it was applied then.
	before appliedKey
	// late is set once the Driver sent a node something of the phase after it was applied, as
	// one added since: the Step at which every node confirms it records it applied again.
	late bool
	// beforeNames are the nodes BeforePhase was passed for before.
	beforeNames map[string]bool
	// lateSent are the deliveries, by deliveryKey, the Driver sent after the phase was applied.
	lateSent map[string]bool
	// revoked are the nodes skipped as revoked in the rotation, by why: every node a read of the
	// revocations listed, also one not passed then or no longer listed since, as a node a Step
	// skipped stays skipped. named are those of them said to be skipped.
	revoked map[string]string
	named   map[string]bool
	// checked are the nodes passed to a read of the revocations that passed, in the rotation;
	// readFailed is set while the reads fail since.
	checked    map[string]bool
	readFailed bool
	// delivered is when the driver last sent a node a convergence's delivery, by what and node.
	delivered map[string]time.Time
	// once are the lines said once in the phase.
	once map[string]bool
	// done is when a flavor last did what, by what, as Run.Done records it.
	done map[string]time.Time
}

// rotationKey tells a rotation from the next: its target and when it began, in Unix nanoseconds.
type rotationKey struct {
	target string
	begun  int64
}

func rotationKeyOf(r *clustersecrets.Rotation) rotationKey {
	if r == nil {
		return rotationKey{}
	}
	return rotationKey{r.Target, r.Begun.UnixNano()}
}

// phaseKey is a rotation's target and phase; the zero key stands for no rotation.
type phaseKey struct {
	target string
	phase  clustersecrets.Phase
}

func keyOf(r *clustersecrets.Rotation) phaseKey {
	if r == nil {
		return phaseKey{}
	}
	return phaseKey{r.Target, r.Phase}
}

// appliedKey is a phaseKey and whether the phase is applied.
type appliedKey struct {
	phaseKey
	applied bool
}

func (d *Driver) say(format string, args ...any) {
	if d.Say != nil {
		d.Say(format, args...)
	}
}

// flavorsOf are the flavors of the cluster.
func (d *Driver) flavorsOf(cluster string) flavor.Set {
	if f, ok := d.ClusterFlavors[cluster]; ok {
		return f
	}
	return d.Flavors
}

func (d *Driver) timeout() time.Duration {
	if d.Timeout > 0 {
		return d.Timeout
	}
	return DefaultTimeout
}

// Step does one bounded unit of the rotation req names on nodes, the nodes that take part in the
// order to take them, coordinators first: it begins the rotation, converges the phase on one
// control plane in turn or on the other nodes side by side, records the phase applied once every
// node confirms it, or moves to the next phase, saving at most one transition through store. It
// checks every node against the secrets as they are now, so a node added mid-phase is converged
// and one that does not answer keeps the phase from being applied. It never waits on a pause and
// never polls: Progress says what it waits for and when to step again.
//
// Pass nodes in the same order on every Step, as chalkctl passes the fleet documents' and a
// provider sorts them by name: control planes take a phase in turn in that order, and a control
// plane still applying what an earlier Step sent it holds back only those after it, so two could
// restart at once if their order changed.
func (d *Driver) Step(ctx context.Context, store Store, nodes []Node, req Request) (Progress, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, version, err := store.Load(ctx)
	if err != nil {
		return Progress{}, err
	}
	t, cluster := req.Target, req.Target.Cluster
	progressOf := func(s clustersecrets.Secrets) Progress { return progressOf(s, cluster) }
	// rot is the rotation as loaded, which the Step's changes to s leave as it is.
	rot := progressOf(s).Rotation
	switch {
	case rot == nil && !req.Begin:
		return Progress{}, ErrNoRotation
	case rot != nil && rot.Target != t.Name:
		return progressOf(s), &clustersecrets.ErrRotationRuns{Target: clustersecrets.TargetOf(cluster, rot), Phase: rot.Phase}
	}
	rotator := rotatorOf(d.Flavors, t, req.Declarations)
	if rotator == nil {
		return progressOf(s), fmt.Errorf("nothing rotates %s: none of the flavors passed claims it, and the images of cluster %s declare no material or group of the name", t, cluster)
	}
	if rk := rotationKeyOf(rot); rk != d.m.rotation {
		d.m = memo{rotation: rk}
	}
	key := keyOf(rot)
	if key != d.m.phase || d.m.delivered == nil {
		d.m.phase, d.m.delivered, d.m.once, d.m.lateSent = key, map[string]time.Time{}, map[string]bool{}, map[string]bool{}
		d.m.late = false
	}
	// Every Step reads the revocations again, so a node revoked while a phase waits is sent
	// nothing more. Once a read passed in the rotation, one that fails, as while the control
	// plane that answers it restarts, keeps the list read before: the nodes checked against a
	// read take part, and a node no read checked yet waits until one passes.
	var held []NodeWait
	if !req.IgnoreRevoked {
		if err := d.skipRevoked(ctx, s, cluster, nodes); err != nil {
			if rot == nil || len(d.m.checked) == 0 {
				// A rotation the secrets record stops in its phase, before the Step sent anything.
				if rot != nil {
					return progressOf(s), &PhaseError{Target: t, Rotation: *rot, Err: err}
				}
				return progressOf(s), err
			}
			if re, ok := errors.AsType[*RevokedError](err); ok {
				err = re.Err
			}
			if !d.m.readFailed {
				d.m.readFailed = true
				d.say("  the revoked nodes cannot be read: %v; the nodes checked before go on with the list read then, others wait for a read", err)
			}
			for _, n := range nodes {
				if _, revoked := d.m.revoked[n.Name]; !revoked && !d.m.checked[n.Name] {
					held = append(held, NodeWait{Node: n.Name, What: "the revoked nodes to be read, to check " + n.Name, Err: err})
				}
			}
		} else {
			d.m.readFailed = false
		}
	} else {
		// Every node passed takes part, also those an earlier Step skipped; a later Step that
		// does not ignore the revocations reads them again.
		d.m.revoked, d.m.named, d.m.checked = nil, nil, nil
	}
	d.nameSkipped(nodes)
	r := d.newRun(s, cluster, nodes)
	r.store, r.version = store, version
	r.hold(held)
	// A node CA holder whose image cannot be delivered the node CA is refused at every Step, also
	// one that joined the rotation's nodes since its begin.
	if rot == nil {
		r.rot = clustersecrets.Rotation{Target: t.Name, Phase: clustersecrets.PhaseAccept}
	}
	if err := r.checkHolders(); err != nil {
		if rot != nil {
			return progressOf(s), &PhaseError{Target: t, Rotation: *rot, Err: err}
		}
		return progressOf(s), err
	}
	if rot == nil {
		if err := rotator.CheckStart(ctx, r); err != nil {
			return progressOf(s), err
		}
		if err := s.BeginRotation(t, req.Declarations, time.Now()); err != nil {
			return progressOf(s), err
		}
		if err := store.Save(ctx, s, version, TransitionBegin); err != nil {
			return Progress{}, err
		}
		// The memo, as the revoked nodes read before the begin, is of the rotation begun.
		d.m.rotation = rotationKeyOf(s.RotationOf(cluster))
		return r.progress(s, TransitionBegin), nil
	}
	if !rot.Applied {
		if d.m.said != key {
			d.m.said = key
			d.say("%s: the %s phase", t, rot.Phase)
		}
		// An applied phase runs BeforePhase only right before it sends a node something.
		r.beforeDelivery(ctx)
	}
	waits, err := rotator.Converge(ctx, r)
	if err := r.staleErr(); err != nil {
		// The Store moved on since the Load, or did not load: the Step delivered nothing more.
		return r.progress(s, TransitionNone), err
	}
	if err != nil {
		return r.progress(s, TransitionNone), &PhaseError{Target: t, Rotation: *rot, Started: true, Err: err}
	}
	if r.wantsLateSwitch() {
		// A node is to be sent the switch in the refresh: the secrets record that first, so the
		// switch time moves once it confirms, whichever Driver sees that.
		p := r.progress(s, TransitionNone)
		if err := s.MarkLateSwitch(cluster); err != nil {
			return p, err
		}
		if err := store.Save(ctx, s, version, TransitionNone); err != nil {
			return p, err
		}
		return progressOf(s), nil
	}
	// A node no read of the revocations checked yet keeps the phase from being applied.
	waits = append(waits, held...)
	if len(waits) > 0 {
		p := r.progress(s, TransitionNone)
		p.WaitingFor.Nodes, p.RequeueAfter = waits, NodeRequeue
		return p, nil
	}
	// An applied phase a node confirmed only since, as one added late, is recorded applied again
	// before the rotation moves on, as is a refresh in which a node was sent the switch: the
	// switch's time is then when every node last applied it.
	if !rot.Applied || d.m.late || rot.LateSwitch {
		p := r.progress(s, TransitionNone)
		if !rot.Applied {
			if err := rotator.Complete(ctx, r); err != nil {
				return p, &PhaseError{Target: t, Rotation: *rot, Started: true, Err: err}
			}
		}
		if err := s.RecordApplied(cluster, time.Now()); err != nil {
			return p, err
		}
		if err := store.Save(ctx, s, version, TransitionApplied); err != nil {
			return p, err
		}
		d.m.late = false
		d.say("%s: every node applied the %s phase", t, rot.Phase)
		r.rot = *s.RotationOf(cluster)
		p = r.progress(s, TransitionApplied)
		p.WaitingFor.Proceed, err = gate(ctx, rotator, r, req.Proceed)
		return p, err
	}
	p := r.progress(s, TransitionNone)
	if p.WaitingFor.Proceed, err = gate(ctx, rotator, r, req.Proceed); err != nil || p.WaitingFor.Proceed != nil {
		return p, err
	}
	var tr Transition
	switch rot.Phase {
	case clustersecrets.PhaseAccept:
		tr, err = TransitionSwitch, s.SwitchRotation(cluster)
	case clustersecrets.PhaseSwitch:
		tr, err = TransitionRefresh, s.RefreshRotation(cluster)
	case clustersecrets.PhaseRefresh:
		g, gerr := rotator.FinishGuard(ctx, r, req.Now && rotator.PausesAfter(t, clustersecrets.PhaseRefresh))
		if gerr != nil {
			return p, gerr
		}
		if g != nil {
			g.Target = t
			p.WaitingFor.Guard, p.RequeueAfter = g, GuardRequeue
			if !g.Until.IsZero() {
				p.RequeueAfter = max(time.Until(g.Until), 0)
			}
			return p, nil
		}
		tr, err = TransitionFinish, s.FinishRotation(cluster)
	case clustersecrets.PhaseFinish:
		tr, err = TransitionEnd, s.EndRotation(cluster)
	}
	if err != nil {
		return p, err
	}
	if err := store.Save(ctx, s, version, tr); err != nil {
		return p, err
	}
	p = r.progress(s, tr)
	if tr == TransitionEnd {
		// The prune follows the end's save: a Step whose end conflicts prunes nothing, and once
		// the end is saved no later Step finds the rotation to end and prune again.
		state, advice := rotator.Finished(t)
		r.s = s
		pruned, failed, warnings := r.prune(ctx, t, req.KeepRevoked)
		p.Finished = &Finished{Target: t, State: state, Advice: advice, Pruned: pruned, PruneFailed: failed}
		p.Warnings = append(p.Warnings, warnings...)
	}
	return p, nil
}

// gate is the pause after r's applied phase that proceed does not pass; nil without one.
func gate(ctx context.Context, rotator Rotations, r *Run, proceed Proceed) (*Gate, error) {
	rot := r.rot
	if !rotator.PausesAfter(r.Target(), rot.Phase) {
		return nil, nil
	}
	next := ProceedSwitch
	if rot.Phase == clustersecrets.PhaseRefresh {
		next = ProceedFinish
	}
	if rank(proceed) >= rank(next) {
		return nil, nil
	}
	notes, err := rotator.Paused(ctx, r)
	if err != nil {
		return nil, err
	}
	return &Gate{Target: r.Target(), Phase: rot.Phase, Next: next, Notes: notes}, nil
}

// rank orders the values of Proceed; empty is ProceedAccept.
func rank(p Proceed) int {
	return max(slices.Index([]Proceed{ProceedAccept, ProceedSwitch, ProceedFinish}, p), 0)
}

// skipRevoked leaves out of the rotation the nodes passed that the flavors list as revoked, and
// the nodes whose revocations by a flavor the secrets record as not refreshed, which the list may
// have dropped while they hold what an earlier phase handed them; it remembers each with why, and
// every node passed as checked. nameSkipped names those passed. Without a flavor's list no phase
// runs, so no revoked node gets a certificate. A skipped node stays skipped: it missed the earlier
// phases.
func (d *Driver) skipRevoked(ctx context.Context, s clustersecrets.Secrets, cluster string, nodes []Node) error {
	r := d.newRun(s, cluster, nodes)
	r.nodes = nodes
	list := map[string]string{}
	// The OS CA's rotation reads each cluster's revoked nodes from the flavors of that cluster.
	for _, c := range r.clusters() {
		cr := r.of(c)
		names := cr.Cluster().NodeNames()
		for _, f := range d.flavorsOf(c) {
			rv, ok := f.(flavor.Revocation)
			if !ok {
				continue
			}
			revoked, err := rv.Revoked(ctx, cr, names, false)
			if err != nil {
				return &RevokedError{Flavor: f.Name(), Err: err}
			}
			for _, x := range revoked {
				if _, ok := list[x.Node]; x.Listed && !ok {
					list[x.Node] = "revoked " + flavor.RevokedSince(x.Since)
				}
			}
		}
		for _, name := range s.UnrefreshedOf(c) {
			if _, ok := list[name]; !ok {
				list[name] = "the secrets record its revocation as not refreshed"
			}
		}
	}
	if d.m.revoked == nil {
		d.m.revoked = map[string]string{}
	}
	for name, why := range list {
		if _, ok := d.m.revoked[name]; !ok {
			d.m.revoked[name] = why
		}
	}
	if d.m.checked == nil {
		d.m.checked = map[string]bool{}
	}
	for _, n := range nodes {
		d.m.checked[n.Name] = true
	}
	return nil
}

// nameSkipped names each node passed that the rotation skips as revoked, the first time it is
// passed.
func (d *Driver) nameSkipped(nodes []Node) {
	var names []string
	for _, n := range nodes {
		if _, ok := d.m.revoked[n.Name]; ok && !d.m.named[n.Name] {
			names = append(names, n.Name)
		}
	}
	if d.m.named == nil {
		d.m.named = map[string]bool{}
	}
	slices.Sort(names)
	for _, name := range names {
		d.m.named[name] = true
		d.say("skipping %s: %s", name, d.m.revoked[name])
	}
}

// progressOf is the progress of a Step that changed nothing in the rotation of the cluster, the
// OS CA's for "".
func progressOf(s clustersecrets.Secrets, cluster string) Progress {
	p := Progress{}
	if r := s.RotationOf(cluster); r != nil {
		rot := *r
		rot.Materials = slices.Clone(r.Materials)
		p.Rotation = &rot
	}
	return p
}
