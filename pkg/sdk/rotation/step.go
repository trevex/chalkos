package rotation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// DefaultTimeout bounds each call of a Step to a node when Driver.Timeout is zero.
const DefaultTimeout = 10 * time.Minute

// NodeRequeue is the RequeueAfter of a Step that waits for nodes.
const NodeRequeue = 5 * time.Second

// GuardRequeue is the RequeueAfter of a Step at a guard without Until or RETRY delay, which only a
// change in the cluster passes.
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
}

// Request is what a Step is to do.
type Request struct {
	// Target is what rotates: the cluster CA, the node issuer, or a material or group, of the
	// cluster the nodes passed are of. A Step refuses with *clustersecrets.ErrRotationRuns while the
	// secrets record a rotation of another target in that cluster.
	Target clustersecrets.Target
	// Declarations are what the images of the target's cluster declare, which a begin generates
	// the new values from; nil for the cluster CA and the node issuer.
	Declarations *materials.Declarations
	// Bundle is the orchestration descriptor and hook table of the images of the target's
	// cluster: a rotation its descriptor declares of the target runs as declared, and the target
	// rotates generically without one. Nil for an image without a descriptor.
	Bundle *orchestration.Bundle
	// Begin starts a rotation of Target when the secrets record none; without it such a Step
	// fails with ErrNoRotation.
	Begin bool
	// FinishNow finishes without waiting for an overridable guard, as the cluster CA's old client
	// certificates or the service-account key's token lifetime after a leak of the key. A guard
	// that protects data, as an encryption key's that etcd still holds objects under, is not
	// overridable and still holds. It may be set on any Step, also the one that begins.
	FinishNow bool
	// Outputs, when set, has the finish wait while an output derived from the rotation's
	// materials is stale, as a kubeconfig issued by the old CA. Nil tracks none.
	Outputs Outputs
	// IgnoreRevoked has every node passed take part, the revoked and retired ones too.
	IgnoreRevoked bool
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
	// for; at the guards, the earliest Until of a Time guard, the earliest After of a RETRY, and
	// GuardRequeue for any other guard, as an Outputs guard. Zero with WaitingFor zero and Finished nil: step again now.
	RequeueAfter time.Duration
	// Passed are the guards Request.FinishNow passed, on the Step that saved the finish.
	Passed []Guard
	// Finished is set by the Step that ended the rotation.
	Finished *Finished
	// Warnings are what the Step warns of without failing, such as a node's warnings of a
	// delivery, as "<node>: <warning>".
	Warnings []string
}

// WaitingFor is what keeps the rotation from moving on: nodes that have not confirmed the phase,
// or the guards of its finish.
type WaitingFor struct {
	// Guards are the guards of the finish that hold, in the order their rotation gives them.
	Guards []Guard
	// Nodes are the nodes that have not confirmed the phase yet, in the order passed.
	Nodes []NodeWait
}

// GuardKind is what a guard waits for.
type GuardKind string

const (
	// GuardTime passes by itself at Until.
	GuardTime GuardKind = "Time"
	// GuardHook passes once a read hook of the flavor answers OK.
	GuardHook GuardKind = "Hook"
	// GuardOutputs passes once no tracked output derived from the rotation's materials is stale.
	GuardOutputs GuardKind = "Outputs"
)

// Guard is a wait a rotation's finish asks for: the time in which the old cluster CA's client
// certificates expire, a flavor's hook that says whether its cluster stopped using the old
// value, or the tracked outputs the old value issued.
type Guard struct {
	Target clustersecrets.Target
	Kind   GuardKind
	// Name tells the guards of one rotation apart: clientCertificates, finishAfter, outputs, or
	// the key of the descriptor's finishGuards, such as tokensCurrent.
	Name string
	// Reason says what is waited for, as one line; "not asked" for a hook guard finishNow passed
	// without asking it.
	Reason string
	// Until is when a Time guard passes by itself.
	Until time.Time
	// Overridable is set when Request.FinishNow goes past it.
	Overridable bool
	// Hook is a Hook guard's last answer; nil when it was not asked.
	Hook *HookAnswer
	// Outputs are an Outputs guard's stale outputs.
	Outputs []StaleOutput
	// Overdue is set once a guard with expectWithin has held longer than that since the refresh
	// was applied.
	Overdue bool
}

// HookAnswer is what a guard's hook answered, and where.
type HookAnswer struct {
	Hook, Node string
	// Answer is RETRY, DENIED <reason>, the reason without its domain, or UNANSWERED, for a hook
	// that failed, ran out of time or did not reach a node.
	Answer  string
	Message string
	// After is a RETRY's delay.
	After time.Duration
}

// NodeWait is a node that has not confirmed the phase.
type NodeWait struct {
	// Node is the node's name.
	Node string
	// What is what is waited for, as it follows "waiting for ", such as "w1 to trust the cluster
	// CAs" or "etcd's members to be healthy".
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
}

// PhaseError is a Step's failure within the phase the rotation is in. A later Step continues
// the phase: what the failed Step delivered stays delivered.
type PhaseError struct {
	Target   clustersecrets.Target
	Rotation clustersecrets.Rotation
	// Started is false when the phase stopped before the Step sent any node anything.
	Started bool
	Err     error
}

func (e *PhaseError) Error() string { return e.Err.Error() }
func (e *PhaseError) Unwrap() error { return e.Err }

// ErrNoRotation is the error of a Step without Request.Begin while the secrets record no rotation.
var ErrNoRotation = errors.New("the secrets record no rotation")

// Driver runs the Steps of rotations. Between calls it remembers, for the phase the rotation is
// in, which nodes it delivered to and what it said, so a Step neither sends a node a delivery it
// is still applying nor repeats a line, and which nodes it skips as revoked. A caller that loses
// its Driver, as a controller that restarts, loses no progress: the next Step finds the phase on
// the nodes and in the Store. Calls on one Driver run one at a time.
//
// A Driver serves one cluster, the one of its target: keep one Driver per cluster and never share
// it between clusters. It forgets what
// it remembers once the Store records another rotation than the one it remembers, told apart by
// the Rotation's Target and Begun, as when a rotation ended and another began without the Driver.
//
// One Driver at a time may step a cluster's rotation, as chalkctl holds the cluster's run lock and
// a provider steps only while it holds its leader election: two writers that step one rotation at
// once are not supported, since a Step delivers what it issued from its Load before its Save finds the
// conflict. As a defence, a Step loads the Store again before each batch of deliveries, and once
// the version moved on since its Load it delivers nothing more and fails with ErrConflict.
type Driver struct {
	// Flavors are the flavors the caller knows: they give the nodes' roles their materials are
	// cut for and say which nodes hold the node issuer.
	Flavors flavor.Set
	// Client names the caller in the admin certificates the driver issues from the secrets, as
	// chalkd's logs carry it, such as a provider's name. Call replaces the dialling that needs it.
	Client string
	// Timeout bounds each call to a node and each step a control plane runs for a rotation, such
	// as the rewrite of the encrypted objects; zero is DefaultTimeout. A delivery a node has not
	// confirmed within it is sent again.
	Timeout time.Duration
	// Say, when set, receives each line of the rotation's progress.
	Say func(format string, args ...any)
	// Call, when set, runs fn on a connection to the installed node n, verified by the cluster CAs
	// s trusts and with an admin certificate of s, and closes it; its error names the node, as
	// flavor.Named does. It runs fn without calling the node first, so that fn reads the
	// certificate of a node that refuses the admin certificate. Nil dials n.Address with sdk.Dial,
	// verified for n.Name by sdk.TrustOf(s). Run.Converge calls it for up to eight nodes at once,
	// so it must be safe for concurrent use.
	Call func(ctx context.Context, s clustersecrets.Secrets, n Node, fn func(conn *client.Conn) error) error

	mu sync.Mutex
	m  memo
	// fake, when set, runs every target in place of its rotation, as the tests' fakes of the
	// rotation machinery set it.
	fake rotations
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
	// late is set once the Driver sent a node something of the phase after it was applied, as
	// one added since: the Step at which every node confirms it records it applied again.
	late bool
	// lateSent are the deliveries, by deliveryKey, the Driver sent after the phase was applied.
	lateSent map[string]bool
	// revoked are the nodes skipped as revoked or retired in the rotation, by why, as a node a
	// Step skipped stays skipped: it missed the earlier phases. named are those of them said to
	// be skipped.
	revoked map[string]string
	named   map[string]bool
	// checked are the nodes with a cutoff whose node certificate was read and found issued after
	// it, in the rotation.
	checked map[string]bool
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

func (d *Driver) say(format string, args ...any) {
	if d.Say != nil {
		d.Say(format, args...)
	}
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
// and one that does not answer keeps the phase from being applied. It never polls: Progress says
// what it waits for and when to step again.
//
// Pass nodes in the same order on every Step, as chalkctl passes the cluster files' and a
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
	if err := s.CheckCluster(cluster); err != nil {
		return Progress{}, err
	}
	// rot is the rotation as loaded, which the Step's changes to s leave as it is.
	rot := progressOf(s).Rotation
	switch {
	case rot == nil && !req.Begin:
		return Progress{}, ErrNoRotation
	case rot != nil && rot.Target != t.Name:
		return progressOf(s), &clustersecrets.ErrRotationRuns{Target: clustersecrets.Target{Cluster: cluster, Name: rot.Target}, Phase: rot.Phase}
	}
	rotator, err := rotatorOf(req.Bundle, t, req.Declarations, rot)
	if d.fake != nil {
		rotator, err = d.fake, nil
	}
	if err != nil {
		return progressOf(s), err
	}
	if rk := rotationKeyOf(rot); rk != d.m.rotation {
		d.m = memo{rotation: rk}
	}
	key := keyOf(rot)
	if key != d.m.phase || d.m.delivered == nil {
		d.m.phase, d.m.delivered, d.m.once, d.m.lateSent = key, map[string]time.Time{}, map[string]bool{}, map[string]bool{}
		d.m.late = false
	}
	// A node whose name is retired, or whose node certificate was issued before its name's
	// cutoff, takes no part; one whose certificate can't be read while its name has a cutoff
	// waits until it can.
	var held []NodeWait
	if !req.IgnoreRevoked {
		held = d.skipRevoked(ctx, s, cluster, nodes)
	} else {
		// Every node passed takes part, also those an earlier Step skipped; a later Step that
		// does not ignore the revocations checks them again.
		d.m.revoked, d.m.named, d.m.checked = nil, nil, nil
	}
	d.nameSkipped(nodes)
	r := d.newRun(s, cluster, nodes)
	r.store, r.version = store, version
	if req.Bundle != nil && req.Bundle.Descriptor != nil {
		if r.descriptor, err = orchestration.Compile(req.Bundle); err != nil {
			return progressOf(s), err
		}
	}
	r.hold(held)
	// A node issuer holder whose image cannot be delivered the node issuer is refused at every
	// Step, also one that joined the rotation's nodes since its begin.
	if rot == nil {
		names, _ := t.Materials(req.Declarations)
		r.rot = clustersecrets.Rotation{Target: t.Name, Materials: names, Phase: clustersecrets.PhaseAccept}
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
		// The memo, as the revoked nodes checked before the begin, is of the rotation begun.
		d.m.rotation = rotationKeyOf(s.Rotation)
		p := r.progress(s, TransitionBegin)
		for _, name := range s.Rotation.Materials {
			if req.Declarations.Materials[name].CrossSign && s.CrossSignedOf(name) == "" {
				p.Warnings = append(p.Warnings, fmt.Sprintf("materials.%s asks to be cross-signed, and its current CA cannot sign one (made before crossSign was set): clients that trust it alone lose servers of the new CA from the switch until they are refreshed; the next rotation cross-signs", name))
			}
		}
		return p, nil
	}
	if !rot.Applied {
		if d.m.said != key {
			d.m.said = key
			d.say("%s: the %s phase", t, rot.Phase)
		}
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
		if err := s.MarkLateSwitch(); err != nil {
			return p, err
		}
		if err := store.Save(ctx, s, version, TransitionNone); err != nil {
			return p, err
		}
		return progressOf(s), nil
	}
	// A node whose certificate was not checked against its cutoff yet keeps the phase from being
	// applied.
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
		if err := s.RecordApplied(time.Now()); err != nil {
			return p, err
		}
		if err := store.Save(ctx, s, version, TransitionApplied); err != nil {
			return p, err
		}
		d.m.late = false
		d.say("%s: every node applied the %s phase", t, rot.Phase)
		return r.progress(s, TransitionApplied), nil
	}
	p := r.progress(s, TransitionNone)
	var passed []Guard
	var tr Transition
	switch rot.Phase {
	case clustersecrets.PhaseAccept:
		tr, err = TransitionSwitch, s.SwitchRotation()
	case clustersecrets.PhaseSwitch:
		tr, err = TransitionRefresh, s.RefreshRotation()
	case clustersecrets.PhaseRefresh:
		guards, gerr := rotator.FinishGuards(ctx, r, req.FinishNow)
		if gerr != nil {
			return p, gerr
		}
		og, oerr := outputsGuard(ctx, r, req.Outputs)
		if oerr != nil {
			return p, oerr
		}
		if og != nil {
			guards = append(guards, *og)
		}
		var holding []Guard
		for _, g := range guards {
			g.Target = t
			if req.FinishNow && g.Overridable {
				passed = append(passed, g)
			} else {
				holding = append(holding, g)
			}
		}
		if len(holding) > 0 {
			p.WaitingFor.Guards, p.RequeueAfter = holding, requeueOf(holding)
			return p, nil
		}
		tr, err = TransitionFinish, s.FinishRotation()
	case clustersecrets.PhaseFinish:
		tr, err = TransitionEnd, s.EndRotation()
	}
	if err != nil {
		return p, err
	}
	if err := store.Save(ctx, s, version, tr); err != nil {
		return p, err
	}
	p = r.progress(s, tr)
	p.Passed = passed
	if tr == TransitionEnd {
		state, advice := rotator.Finished(t)
		p.Finished = &Finished{Target: t, State: state, Advice: advice}
	}
	return p, nil
}

// requeueOf is how long to wait before asking the guards again: until the earliest Until of a
// Time guard, the earliest After of a RETRY, at least a second, and GuardRequeue for any other
// guard, which only a change in the cluster passes.
func requeueOf(guards []Guard) time.Duration {
	var wait time.Duration
	for _, g := range guards {
		d := GuardRequeue
		switch {
		case !g.Until.IsZero():
			d = max(time.Until(g.Until), time.Second)
		case g.Hook != nil && g.Hook.Answer == "RETRY" && g.Hook.After > 0:
			d = max(g.Hook.After, time.Second)
		}
		if wait == 0 || d < wait {
			wait = d
		}
	}
	return wait
}

// skipRevoked leaves out of the rotation the nodes passed whose names are retired, and those
// whose node certificate, as they present it, was issued before their name's cutoff, also when
// they refuse the run's admin certificate; it remembers each with why. A node whose name has a
// cutoff and whose certificate can't be read, or that refuses the run with a certificate issued
// after its cutoff, is returned to wait, as no phase may hand a revoked node a certificate. nameSkipped names those
// skipped.
func (d *Driver) skipRevoked(ctx context.Context, s clustersecrets.Secrets, cluster string, nodes []Node) []NodeWait {
	if d.m.revoked == nil {
		d.m.revoked, d.m.checked = map[string]string{}, map[string]bool{}
	}
	r := d.newRun(s, cluster, nodes)
	var held []NodeWait
	for _, n := range nodes {
		if _, ok := d.m.revoked[n.Name]; ok || d.m.checked[n.Name] {
			continue
		}
		if s.IsRetired(n.Name) {
			d.m.revoked[n.Name] = "retired"
			continue
		}
		cutoff, ok := s.CutoffOf(n.Name)
		if !ok {
			continue
		}
		issued, err := d.issuedAt(ctx, r, n.Name)
		if err != nil && (issued.IsZero() || !issued.Before(cutoff)) {
			held = append(held, NodeWait{Node: n.Name, What: n.Name + "'s certificate to be read, to check it against its cutoff", Err: err})
			continue
		}
		if issued.Before(cutoff) {
			d.m.revoked[n.Name] = fmt.Sprintf("revoked: its certificate was issued %s, before the cutoff %s", issued.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339))
			continue
		}
		d.m.checked[n.Name] = true
	}
	return held
}

// issuedAt is when the node certificate the node presents was issued. A node presents its
// certificate before it checks the client's, so a node that refuses the run's admin certificate,
// as a revoked node that trusts only the cluster CA before a rotation's switch does, still tells
// it: issuedAt then returns it with the call's error. Only a certificate that passed the run's
// verification of the node counts; one that failed it, as anyone at the node's address may
// present, leaves issuedAt zero.
func (d *Driver) issuedAt(ctx context.Context, r *Run, name string) (time.Time, error) {
	var issued time.Time
	ctx, cancel := context.WithTimeout(ctx, r.LookTimeout())
	defer cancel()
	err := r.Call(ctx, name, func(conn *client.Conn) error {
		_, err := conn.Info(ctx, &nodev1.InfoRequest{})
		if peer := conn.PeerCertificates(); len(peer) > 0 {
			issued = pki.IssuedAt(peer[0])
		}
		return err
	})
	return issued, err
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

// progressOf is the progress of a Step that changed nothing in the rotation of the cluster.
func progressOf(s clustersecrets.Secrets) Progress {
	p := Progress{}
	if r := s.Rotation; r != nil {
		rot := *r
		rot.Materials = slices.Clone(r.Materials)
		p.Rotation = &rot
	}
	return p
}
