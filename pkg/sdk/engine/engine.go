package engine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// RolloutTrial is how long an ordered delivery keeps a coordinator's config on trial without a
// trial of the run's own: long enough for its components to pull their images and start, which the
// delivered gates wait for.
const RolloutTrial = 10 * time.Minute

// DefaultTimeout is Request.Timeout when it is zero.
const DefaultTimeout = 30 * time.Minute

// ErrNotHandedOver is HandOver's error when it handed the node to nobody.
var ErrNotHandedOver = errors.New("the node was not handed over")

// Request is what a run changes and how.
type Request struct {
	Kind Kind
	// Nodes are the nodes the run changes: for an upgrade those the front end chose, each with its
	// image; for a rollback those named, else every node of All; for a reboot or a disruption one;
	// for a delivery those named, in order.
	Nodes []string
	// Named are the nodes the command named, empty for every node, and Image the image it named,
	// as the record keeps them for a resume.
	Named []string
	Image string
	// All are every node of the cluster: the cluster files', or without one those the front end
	// reaches.
	All []string
	// Observed are what the front end read of nodes already, as Observe reads it; Plan reads the
	// others.
	Observed map[string]Observation
	// Images are the images an upgrade stages, by node.
	Images map[string]Image
	// Until is how far the run takes its nodes; zero is UntilReboot, and a delivery's
	// UntilConfirm.
	Until Until
	// MaxUnavailable is how many nodes that are no coordinators change at once.
	MaxUnavailable int
	// Recover takes the named nodes through their core API alone: no constraints, holds or
	// roles.
	Recover bool
	// RetryFailed installs an image again, once, on nodes that fell back from it.
	RetryFailed bool
	// NoHold reboots without the policies' holds, as node reboot --no-drain.
	NoHold bool
	// HandOver, for a disruption, is called once the node is held: it lets the infrastructure
	// interrupt the node and returns once the interruption is over. It may be called again for
	// the same node after a resume, and must then wait for the same interruption, or return at
	// once when it is over. ErrNotHandedOver says that nothing interrupted the node, as when the
	// request was withdrawn before approval: the node is released at once, without the wait for
	// its boot. This is a disruption's hand-over, not the Record's Handover of a cluster's runs.
	HandOver func(ctx context.Context, node string) error
	// Try is a delivery's trial; 0 delivers for good, unless an ordered coordinator's
	// RolloutTrial.
	Try time.Duration
	// NoConfirm leaves a delivery's trial open.
	NoConfirm bool
	// Timeout bounds each wait for a node and each policy action, such as a drain; 0 is
	// DefaultTimeout.
	Timeout time.Duration
	Options Options
	// Set are the values of flags of flavors' orchestration descriptors, by flavor and then by
	// flag, as --set gives them: {"acmedb": {"maxLag": "5"}}. Plan refuses one its flavor's
	// descriptor does not declare.
	Set Options
	// AllowDisruption lets gates pass that say the cluster loses availability, as
	// --allow-disruption does: their reason goes into the trail.
	AllowDisruption bool
	// AllowDegraded, as --allow-degraded gives it, is the reason the run starts on a cluster whose
	// health is not OK, which its record keeps; empty refuses to start on one.
	AllowDegraded string
	// MaxPause bounds each pause for the cluster's health, after which the run stops Paused; 0 is
	// DefaultMaxPause.
	MaxPause time.Duration
	// Resume is the unfinished run a resume continues, which Engine.Resume starts in place of
	// Start. Plan then reads the version of the config each node of a delivery gets, and leaves
	// alone a trial the run left open, which Resume settles.
	Resume *Record
	// RefuseOrdered, when set, is Plan's error for a delivery that must go in order, as one that
	// carries payloads, which a trial does not take.
	RefuseOrdered error
	// Command is the command line, for the record.
	Command string
	// Flags are the front end's flags the run was given whose values the record does not keep, as
	// "--ignore-unit", for the record: a resume cannot give them again.
	Flags []string
}

// Image is an image an upgrade stages: chalkctl's disk image or a reference the node pulls.
type Image interface {
	// Name is the image's name in messages.
	Name() string
	// Header describes the image to the node, its root hash among it.
	Header() *nodev1.ImageHeader
	// Source is where the node takes the image from; nil when the engine streams it.
	Source() *nodev1.ImageSource
	// Size is the bytes Stream gives.
	Size() uint64
	// Stream opens the image's parts, which done closes; called only for an image without a
	// Source.
	Stream() (r io.Reader, done func(), err error)
	// Facts are the image's flavor-facts.json, which constraints check; nil without.
	Facts() []byte
	// Bundle is the image's orchestration descriptor and hook table; nil without either.
	Bundle() (*orchestration.Bundle, error)
	// Origin is where the front end read the image, for the record: an image directory, a raw
	// image or a registry reference.
	Origin() string
}

// Refresher is a FrontEnd that has a node that runs the config already get a delivery all the
// same, such as one that does not hold the materials the delivery carries.
type Refresher interface {
	// Refresh reports whether node, read on conn, gets a delivery although it runs the config.
	Refresh(ctx context.Context, conn *client.Conn, node string) (bool, error)
}

// FrontEnd is what a run asks its front end in the middle of a node's steps.
type FrontEnd interface {
	// BeforeStage runs on the node's connection before ensure-staged sends the image: chalkctl
	// prints what the config Engine.Delivery gives the node changes, and calls Engine.Withhold for
	// a node that refuses to show its config, which withholds config from it and every later one.
	BeforeStage(ctx context.Context, conn *client.Conn, node string) error
	// Progress receives how much of an image of total bytes was sent to node; nil prints nothing.
	Progress(node string, total uint64) func(sent uint64)
	// Version is the version of the config a delivery gives node, read on conn, which a delivery to
	// several nodes compares with the one the node runs.
	Version(ctx context.Context, conn *client.Conn, node string) (string, error)
	// Delivery builds the request that delivers node its config, on conn; try is the trial the
	// engine sends with it. It prints what the front end prints before a delivery.
	Delivery(ctx context.Context, conn *client.Conn, node string, try time.Duration) (*nodev1.ApplyConfigRequest, DeliveredConfig, error)
	// Applied receives the answer to a delivery that went through, which chalkctl prints.
	Applied(node string, resp *nodev1.ApplyConfigResponse)
	// Finish ends node's delivery with err, nil once it went through, and returns the error it
	// ends with.
	Finish(ctx context.Context, node string, err error) error
}

// DeliveredConfig is what a FrontEnd's Delivery delivers: the config's version and the one the
// node ran.
type DeliveredConfig struct {
	Version, Running string
}

// Observation is what a run reads of a node before it changes it.
type Observation struct {
	Info   *nodev1.InfoResponse
	Status *nodev1.StatusResponse
	// Role is the node's role, as its flavor's flavor.Roles observes it; Roled is set when its
	// flavor has a Policy, which holds it through its phases.
	Role  flavor.Role
	Roled bool
	// Bundle is the running image's orchestration descriptor and hook table, nil without, and
	// Image its flavor facts as JSON, nil without.
	Bundle *orchestration.Bundle
	Image  map[string]any
	// Config is the config the node runs, read with roles for a flavor with a descriptor that
	// reads it, and Facts what its descriptor's facts hook answered, nil without one; inputs is
	// the digest of the bundle whose descriptor they were read for.
	Config *config.Redacted
	Facts  map[string]any
	inputs string
	// contract is set once the running image's contract was read, or kept from a read before.
	contract bool
}

// Engine runs a rollout: Plan, then Start, then Run, once.
type Engine struct {
	// Nodes reaches the cluster's nodes; its Cluster is the cluster the run changes.
	Nodes flavor.Nodes
	// Flavors are the flavors the run knows: those with a Policy hold and order their nodes, and
	// their flavor.Roles read the nodes' roles.
	Flavors flavor.Set
	// Store keeps the run record; nil keeps it in memory.
	Store Store
	// Lease is checked before every side effect; nil is FileLease.
	Lease Lease
	// Executor names the run on the nodes, as "chalkctl/alice@x1".
	Executor string
	// Say prints a line of progress; Warn a warning. The engine serialises them, and calls neither
	// while it holds the record.
	Say, Warn func(format string, args ...any)
	FrontEnd  FrontEnd
	// Dial connects to node anew, as a trial's confirmation needs, and as a delivery uses.
	Dial func(ctx context.Context, node string) (*client.Conn, error)
	// Renewer issues node certificates the run renews before a node's other steps; nil renews
	// none, as for a cluster whose flavor renews them.
	Renewer Renewer
	// TrustGeneration and Secrets are the trust generation and the name of the secrets file the
	// run delivers from, which Start and Resume refuse while a node holds a newer generation, as
	// TakeRequest says; zero, as with a client file, checks nothing.
	TrustGeneration uint64
	Secrets         string
	// Trust is the secrets file's trust bundle that Start and Resume give the nodes reporting an
	// older generation, as TakeRequest says; nil gives none.
	Trust *nodev1.TrustBundle
	// Poll is the time between two looks at a node waited for (3s); Grace how long a settled boot
	// may stay unhealthy before the wait for it stops (1m); GateWait how long gates are retried
	// (1m, at most Request.Timeout); TrialEnd how long a confirmation and the wait for a trial's
	// end may run past its deadline (2m).
	Poll, Grace, GateWait, TrialEnd time.Duration

	req      Request
	policies map[string]Policy
	// flagsOf is the run whose descriptor flags a confirmation without a plan follows, as
	// ConfirmFlags gives them.
	flagsOf string
	nodes   map[string]*node
	// coordinators are the cluster's nodes that act for the others.
	coordinators []string
	// ordered are the flavors whose constraints a delivery changes.
	ordered map[string]bool
	// descriptorWaves are the waves of the run's nodes of flavors with a descriptor.
	descriptorWaves [][]string
	// rollbackTo is the image a rollback boots.
	rollbackTo *nodev1.BootImage
	withheld   atomic.Bool
	// withholdOnce makes the front end's withhold line print once.
	withholdOnce sync.Once
	// cancel ends the run's context once a node refused it for a newer fence.
	cancel context.CancelCauseFunc
	// fenced ends, through fence, once a node refused the run for a newer fence, which ends its
	// completion steps too, also those a stop let run; fenceOnce makes it.
	fenceOnce sync.Once
	fenced    context.Context
	fence     context.CancelCauseFunc

	// seen is what the run read of the cluster's nodes, refreshed before each wave, which
	// descriptors' variables are made of; bundles are the descriptors compiled, by digest. seenMu
	// guards both.
	seenMu  sync.Mutex
	seen    map[string]Observation
	bundles map[string]*orchestration.Compiled

	mu      sync.Mutex
	rec     *Record
	version string
	// at is the index of the stage of the record's plan step runs, wave the index of its next
	// wave, and ran counts the waves the run ran. planners are the descriptor policies whose plan
	// hooks answered the record's stages, by stage; nil for a stage of the run's kind or the rest.
	at, wave, ran int
	planners      []*descriptorPolicy
	// firsts are the run's nodes that go first, as its plan's waves made them, which a stage not
	// of a plan keeps.
	firsts map[string]bool

	// healths are the cluster healths of the run's flavors, which the run watches; degradedStart
	// is the AllowDegraded reason a run started with on a cluster whose health was not OK.
	healths       []*health
	degradedStart string
	// settledOnce is set once the run settled before the first node it changes, and settleErr is
	// how that settle ended; settleMu makes the nodes of a delivery's wave wait for the one that
	// settles.
	settleMu    sync.Mutex
	settledOnce bool
	settleErr   error
	// pauseMu lets one node pause the run at a time; pausedOut is the error of a pause that
	// lasted MaxPause, or that a stop request ended, which stops every node at its next safe
	// point. stopRequested is closed once the Stopper of Run's context asks the run to stop.
	pauseMu       sync.Mutex
	pausedOut     error
	stopRequested <-chan struct{}

	// out serialises Say, Warn and the trail; trailOnce makes a failing trail warn once.
	out       sync.Mutex
	trailOnce sync.Once
}

func (e *Engine) poll() time.Duration     { return cmp.Or(e.Poll, 3*time.Second) }
func (e *Engine) grace() time.Duration    { return cmp.Or(e.Grace, time.Minute) }
func (e *Engine) trialEnd() time.Duration { return cmp.Or(e.TrialEnd, 2*time.Minute) }

// timeout is the request's Timeout, or DefaultTimeout.
func (e *Engine) timeout() time.Duration { return cmp.Or(e.req.Timeout, DefaultTimeout) }

func (e *Engine) gateWait() time.Duration { return min(cmp.Or(e.GateWait, time.Minute), e.timeout()) }

func (e *Engine) store() Store {
	if e.Store == nil {
		e.Store = &MemoryStore{}
	}
	return e.Store
}

func (e *Engine) lease() Lease {
	if e.Lease == nil {
		return FileLease{}
	}
	return e.Lease
}

// trailTimeout bounds each append to the trail, so a store that does not answer holds the run up
// only so long.
const trailTimeout = 10 * time.Second

// say prints a line of progress, from any node's goroutine, and adds it to the trail. A trail
// that cannot be written warns once; the run goes on without it.
func (e *Engine) say(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	e.mu.Lock()
	trail := e.rec != nil
	if trail {
		e.rec.Trail.Last = line
		e.rec.Trail.Entries++
	}
	e.mu.Unlock()
	e.out.Lock()
	defer e.out.Unlock()
	if e.Say != nil {
		e.Say("%s", line)
	}
	if !trail {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), trailTimeout)
	defer cancel()
	if err := e.store().Trail(ctx, TrailEntry{Time: time.Now().UTC(), Line: line}); err != nil && e.Warn != nil {
		e.trailOnce.Do(func() { e.Warn("the run's trail: %v", err) })
	}
}

// warn prints a warning.
func (e *Engine) warn(format string, args ...any) {
	e.out.Lock()
	defer e.out.Unlock()
	if e.Warn != nil {
		e.Warn(format, args...)
	}
}

// node is a node of a run.
type node struct {
	name string
	// flavor is the flavor of the image it runs, and platform the platform, as its Info names them.
	flavor, platform string
	// policy is its flavor's; nil when the flavor has none, so the node has no role.
	policy Policy
	role   flavor.Role
	// image is what an upgrade stages on it; delivery the config it gets with the image, nil when
	// the run withholds config, and secret the fallback secret of the config's new volumes.
	image    Image
	delivery *sdk.Delivery
	secret   string
	// uncounted is set once a rollback staged its image without tries; held once its policy held
	// it before its reboot.
	uncounted, held bool
	// status is the node's status as the plan read it.
	status *nodev1.StatusResponse
	// rebooted is the boot a resume waits for, of a reboot the resumed run sent the node, which
	// the node took or answered; nil otherwise.
	rebooted *bootTarget
	// handedOver is set once a disruption is about to call HandOver for the node: from then on a
	// stop keeps it held.
	handedOver bool
	// version is the config a delivery gives it, and runs the config it runs.
	version, runs string
	// refresh is set for a node that runs the config but gets a delivery all the same, as a
	// Refresher says.
	refresh bool
	// first is set for a node of a flavor with a descriptor that an order entry of maxParallel 1
	// takes: a delivery holds it, puts its config on trial and confirms it before the next.
	first bool
}

// coordinator reports whether the node acts for the others in its flavor's cluster.
func (n *node) coordinator() bool { return n.policy != nil && n.role.Coordinator }

// member reports whether the node serves its flavor's cluster.
func (n *node) member() bool { return n.policy != nil && n.role.Member }

// heldNote says that the node stays held after an error, in the words of the flavor that holds
// it, such as "it stays cordoned", or as held by its flavor when it gives none.
func (n *node) heldNote() string {
	if n.policy == nil || n.role.Held == "" {
		return "it stays held by its flavor"
	}
	return "it stays " + n.role.Held
}

// stillHeld adds to err, when the node's flavor holds it, that it stays held and that the command
// run again waits for it and releases it.
func (n *node) stillHeld(err error) error {
	if n.held && n.member() {
		return fmt.Errorf("%w; %s; run the command again to wait for it and release it", err, n.heldNote())
	}
	return err
}

// orchestrated reports whether the flavor called name has a Policy.
func (e *Engine) orchestrated(name string) bool {
	for _, f := range e.Flavors {
		if f.Name() == name {
			_, ok := f.(Orchestrated)
			return ok
		}
	}
	return false
}

// buildPolicies builds the policies of the run's flavors with its options.
func (e *Engine) buildPolicies() {
	e.policies = map[string]Policy{}
	for _, o := range flavor.Hooks[Orchestrated](e.Flavors) {
		name := o.(flavor.Flavor).Name()
		e.policies[name] = o.Policy(PolicyParams{Options: e.req.Options[name], Timeout: e.timeout(), GateWait: e.gateWait(), AllowDisruption: e.req.AllowDisruption})
	}
}

// Observe reads what a node runs and its status and, with roles, its image's orchestration bundle
// and its role in its flavor's cluster; for a flavor with a descriptor, the one the run follows or
// else the one the node runs, also its config and the answer of that descriptor's facts hook.
// Without roles, as for a recovery, it reads the core API alone.
func (e *Engine) Observe(ctx context.Context, name string, roles bool) (Observation, error) {
	var o Observation
	err := e.Nodes.Call(ctx, name, func(conn *client.Conn) error {
		info, err := conn.Info(ctx, &nodev1.InfoRequest{})
		if err != nil {
			return err
		}
		st, err := conn.Status(ctx, &nodev1.StatusRequest{})
		if err != nil {
			return err
		}
		o.Info, o.Status = info, st
		// A plain image carries no orchestration.
		if info.GetFlavor() == "" || !roles {
			return nil
		}
		// An image's contract is the image's: a node that runs the image it ran at the last read
		// is not asked for it again.
		if prev, ok := e.seenAs(name); ok && sameImage(prev, o) {
			o.Bundle, o.Image = prev.Bundle, prev.Image
		} else if o.Bundle, o.Image, err = e.contractOf(ctx, conn, false); err != nil {
			return err
		}
		o.contract = true
		if b := e.inputsOf(info.GetFlavor(), o.Bundle); b != nil {
			c, err := e.compiled(b)
			if err != nil {
				return err
			}
			// Only the admin role reads a node's config: it is read only for a descriptor that
			// reads its documents, or reads the desired ones of a cluster known without its
			// documents, which are the running ones.
			if c.ReadsConfig || c.ReadsDesiredConfig && e.Nodes.Cluster().Partial() {
				running, err := sdk.SlotConfig(ctx, conn, false)
				if err != nil {
					return err
				}
				o.Config = &running
			}
			if o.Facts, err = e.factsOf(ctx, conn, name, b); err != nil {
				return err
			}
			o.inputs = b.Digest
		}
		o.Role, o.Roled, err = e.readRole(ctx, conn, info.GetFlavor())
		return err
	})
	if err == nil && roles {
		e.see(name, o)
	}
	return o, err
}

// sameImage reports whether o was read of a node that runs the image, of the same flavor, that it
// ran when prev was read, and prev holds that image's contract: an observation given without one
// does not stand for it.
func sameImage(prev, o Observation) bool {
	root := o.Status.GetBoot().GetRunning().GetRootHash()
	return prev.contract && len(root) > 0 && bytes.Equal(root, prev.Status.GetBoot().GetRunning().GetRootHash()) &&
		prev.Info.GetFlavor() == o.Info.GetFlavor()
}

// readRole reads the node's role in the cluster of its flavor, called name, as its flavor.Roles
// observes it: none when the flavor has no Policy, the zero Role when it has no Roles.
func (e *Engine) readRole(ctx context.Context, conn *client.Conn, name string) (flavor.Role, bool, error) {
	if !e.orchestrated(name) {
		return flavor.Role{}, false, nil
	}
	for _, f := range e.Flavors {
		if r, ok := f.(flavor.Roles); ok && f.Name() == name {
			role, err := r.ObservedRole(ctx, conn)
			return role, true, err
		}
	}
	return flavor.Role{}, true, nil
}

// Withhold keeps the run's config and fallback secrets from the nodes from now on and prints the
// line once, as below the admin role, which may not deliver config with an image.
func (e *Engine) Withhold(format string, args ...any) {
	e.withholdOnce.Do(func() {
		e.withheld.Store(true)
		e.say(format, args...)
	})
}

// Withheld reports whether the run withholds config.
func (e *Engine) Withheld() bool { return e.withheld.Load() }

// SetDelivery gives node d, the config it gets with its image, and the fallback secret of its new
// encrypted volumes; an error for a node the run does not change.
func (e *Engine) SetDelivery(node string, d *sdk.Delivery, secret string) error {
	n, ok := e.nodes[node]
	if !ok {
		return fmt.Errorf("the run does not change %s", node)
	}
	n.delivery, n.secret = d, secret
	return nil
}

// Delivery is the config node gets with its image: nil while the run withholds config.
func (e *Engine) Delivery(node string) *sdk.Delivery {
	if n := e.nodes[node]; n != nil && !e.withheld.Load() {
		return n.delivery
	}
	return nil
}

// RollbackTo is the image a rollback boots.
func (e *Engine) RollbackTo() *nodev1.BootImage { return e.rollbackTo }

// Coordinators are the cluster's nodes that act for the others.
func (e *Engine) Coordinators() []string { return slices.Clone(e.coordinators) }

// Ordered reports whether a delivery goes in order: its constraints', or one a descriptor's order
// makes, in which a node goes first.
func (e *Engine) Ordered() bool {
	if len(e.ordered) > 0 {
		return true
	}
	for _, n := range e.nodes {
		if n.first {
			return true
		}
	}
	return false
}

// split sorts the nodes named, by name, into the coordinators and the others.
func (e *Engine) split(names []string) (coordinators, others []string) {
	for _, name := range slices.Sorted(slices.Values(names)) {
		if e.goesFirst(e.nodes[name]) {
			coordinators = append(coordinators, name)
		} else {
			others = append(others, name)
		}
	}
	return coordinators, others
}

// goesFirst reports whether the node goes first, one at a time: a coordinator, and in a delivery
// one of a flavor the delivery orders, or one an order entry of maxParallel 1 takes.
func (e *Engine) goesFirst(n *node) bool {
	if _, ok := n.policy.(*descriptorPolicy); ok && e.req.Kind == KindDeliver {
		return n.first
	}
	if e.req.Kind == KindDeliver {
		return n.coordinator() && e.ordered[n.flavor]
	}
	return n.coordinator()
}

// Order is the order the run takes its nodes in.
func (e *Engine) Order() []string { return slices.Concat(e.waves()...) }

// waves are the run's waves: those of the flavors with a descriptor first, as their order makes
// them; then each other coordinator alone, then the other nodes in batches of MaxUnavailable; a
// delivery's other nodes one at a time, in the order named unless the delivery is ordered.
func (e *Engine) waves() [][]string {
	waves := slices.Clone(e.descriptorWaves)
	var rest []string
	for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
		if _, ok := e.nodes[name].policy.(*descriptorPolicy); !ok {
			rest = append(rest, name)
		}
	}
	if e.req.Kind == KindDeliver {
		order := rest
		if len(e.ordered) == 0 {
			order = slices.DeleteFunc(slices.Clone(e.req.Nodes), func(name string) bool { return !slices.Contains(rest, name) })
		} else {
			coordinators, others := e.split(rest)
			order = append(coordinators, others...)
		}
		for _, name := range order {
			waves = append(waves, []string{name})
		}
		return waves
	}
	coordinators, others := e.split(rest)
	for _, name := range coordinators {
		waves = append(waves, []string{name})
	}
	for batch := range slices.Chunk(others, max(e.req.MaxUnavailable, 1)) {
		waves = append(waves, batch)
	}
	return waves
}

// planWaves orders the run's nodes of each flavor with a descriptor, flavor by flavor, as its
// order says.
func (e *Engine) planWaves() error {
	e.descriptorWaves = nil
	ds := e.descriptors()
	for _, fl := range slices.Sorted(maps.Keys(ds)) {
		// The nodes' variables were made before the plan gave them their images.
		ds[fl].forget()
		var names []string
		for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
			if e.nodes[name].policy == Policy(ds[fl]) {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			continue
		}
		// A delivery of a flavor whose order has no entries goes as one of a flavor without a
		// descriptor: one node at a time, in the order the nodes were named.
		if e.req.Kind == KindDeliver && len(ds[fl].d.Order) == 0 {
			for _, name := range e.req.Nodes {
				if slices.Contains(names, name) {
					e.descriptorWaves = append(e.descriptorWaves, []string{name})
				}
			}
			continue
		}
		waves, first, err := ds[fl].waves(names)
		if err != nil {
			return err
		}
		for name, f := range first {
			e.nodes[name].first = f
		}
		// A delivery until deliver leaves one trial open: its nodes go one at a time.
		if e.req.Kind == KindDeliver && e.req.Until == UntilDeliver {
			var one [][]string
			for _, w := range waves {
				for _, name := range w {
					one = append(one, []string{name})
				}
			}
			waves = one
		}
		e.descriptorWaves = append(e.descriptorWaves, waves...)
	}
	return nil
}

// Start takes the run's fence over every node of the cluster, through Take, names the run and
// saves its record. It returns the context every call of the run carries the token with.
func (e *Engine) Start(ctx context.Context, rec *Record) (context.Context, Taken, error) {
	if err := e.allowed(ctx); err != nil {
		return ctx, Taken{}, err
	}
	ctx, taken, err := Take(ctx, e.store(), e.Nodes, TakeRequest{Cluster: rec.Cluster, Executor: e.Executor, Read: e.req.All, Raise: e.req.All, Lease: e.lease(),
		TrustGeneration: e.TrustGeneration, Secrets: e.Secrets, Trust: e.Trust})
	if err != nil {
		return ctx, taken, err
	}
	now := time.Now().UTC()
	rec.Fence, rec.Cluster, rec.Handover = taken.Record.Fence, taken.Record.Cluster, taken.Record.Handover
	e.decidedInputs(rec)
	rec.ID = fmt.Sprintf("%s-%s-%d", rec.Cluster, now.Format("20060102"), rec.Fence.Generation)
	rec.State, rec.Started, rec.Updated = Running, now, now
	e.mu.Lock()
	e.rec, e.version = rec, taken.Version
	e.mu.Unlock()
	if err := e.save(ctx); err != nil {
		return ctx, taken, err
	}
	if err := e.planStages(ctx, nil); err != nil {
		return ctx, taken, e.fail(ctx, err)
	}
	return ctx, taken, nil
}

// decidedInputs records in rec's inputs what the front end decided after Plan: whether the run
// withholds config, and the version of the config each node gets.
func (e *Engine) decidedInputs(rec *Record) {
	rec.Inputs.ConfigWithheld = e.Withheld()
	for name, n := range e.nodes {
		version := n.version
		if d := e.Delivery(name); d != nil {
			version = d.Version
		}
		if version == "" {
			continue
		}
		if rec.Inputs.Documents == nil {
			rec.Inputs.Documents = map[string]string{}
		}
		rec.Inputs.Documents[name] = version
	}
}

// save saves the record.
func (e *Engine) save(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rec == nil {
		return nil
	}
	e.rec.Updated = time.Now().UTC()
	version, err := e.store().Save(ctx, e.rec, e.version)
	if err != nil {
		return fmt.Errorf("save the run record: %w", err)
	}
	e.version = version
	return nil
}

// nodeRecord is the record of the node in the stage the run is in, else in the stage of the plan
// that took it last; nil before Start.
func (e *Engine) nodeRecord(name string) *NodeRecord {
	if e.rec == nil {
		return nil
	}
	if e.at < len(e.rec.Plan) {
		if nr := e.rec.Plan[e.at].Nodes[name]; nr != nil {
			return nr
		}
	}
	return resumedNode(e.rec, name)
}

// mark records where the node stands, without the error a resumed run left once it is done, and
// saves the record.
func (e *Engine) mark(ctx context.Context, n *node, state NodeState, step string) error {
	e.mu.Lock()
	if r := e.nodeRecord(n.name); r != nil {
		r.State, r.Step, r.Held = state, step, n.held
		if state == Done {
			r.Error = ""
		}
	}
	e.mu.Unlock()
	return e.save(ctx)
}

// saveAfterStop bounds a save that runs also after the run's context ended, so a store that does
// not answer holds the run's end up only so long.
const saveAfterStop = time.Minute

// afterStop is ctx without its end, bounded by saveAfterStop.
func afterStop(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), saveAfterStop)
}

// markFailed records the node's error, and Failed unless it fell back or a stop ended the run,
// which leaves the node where it stands, or its trial was rolled back, which leaves it Pending, as
// before the delivery; and saves the record also after the run's context ended, for
// saveAfterStop at most; a record it cannot save warns.
func (e *Engine) markFailed(ctx context.Context, n *node, err error) {
	stopped := stopping(ctx)
	_, rolledBack := errors.AsType[*TrialRolledBackError](err)
	e.mu.Lock()
	if r := e.nodeRecord(n.name); r != nil {
		switch {
		case rolledBack:
			r.State, r.Step, r.Trial, r.Expect = Pending, "", nil, nil
		case r.State != FellBack && !stopped:
			r.State = NodeFailed
		}
		r.Held, r.Error = n.held, err.Error()
	}
	e.mu.Unlock()
	ctx, cancel := afterStop(ctx)
	defer cancel()
	if err := e.save(ctx); err != nil {
		e.warn("%s: %v", n.name, err)
	}
}

// allowed fails once the run may send nothing more: its context ended, a node refused it for a
// newer fence, or its lease lapsed.
func (e *Engine) allowed(ctx context.Context) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if e.isFenced() {
		return ErrFenced
	}
	return checkLease(e.lease())
}

// checkLease fails once the lease lapsed.
func checkLease(l Lease) error {
	if err := l.Check(time.Now().Round(0)); err != nil {
		return fmt.Errorf("the run's lease: %w", err)
	}
	return nil
}

// fencedSignal is the context that ends once a node refused the run for a newer fence.
func (e *Engine) fencedSignal() context.Context {
	e.fenceOnce.Do(func() { e.fenced, e.fence = context.WithCancelCause(context.Background()) })
	return e.fenced
}

// isFenced reports whether a node refused the run for a newer fence.
func (e *Engine) isFenced() bool { return e.fencedSignal().Err() != nil }

// noteFenced ends the run, and its completion steps, when err is a node's refusal for a newer
// fence, so no other goroutine of the run sends anything.
func (e *Engine) noteFenced(err error) {
	if _, fenced := Fenced(err); !fenced {
		return
	}
	e.fencedSignal()
	e.fence(ErrFenced)
	if e.cancel != nil {
		e.cancel(ErrFenced)
	}
}

// stopping reports whether the run's context ended for a stop, as with Ctrl-C, rather than for a
// newer fence.
func stopping(ctx context.Context) bool {
	return ctx.Err() != nil && !errors.Is(context.Cause(ctx), ErrFenced)
}

// completing is the context of a completion step, such as a node's release, which runs also after
// a stop: ctx without its end, bounded by the run's timeout, which a newer fence still ends, also
// one found after the stop. It fails at once after a newer fence: the newer executor owns the
// nodes.
func (e *Engine) completing(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if cause := context.Cause(ctx); errors.Is(cause, ErrFenced) {
		return nil, nil, cause
	}
	if e.isFenced() {
		return nil, nil, ErrFenced
	}
	c, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	c, cancelTimeout := context.WithTimeout(c, e.timeout())
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(context.Cause(ctx), ErrFenced) {
			cancel(ErrFenced)
		}
	})
	stopFenced := context.AfterFunc(e.fencedSignal(), func() { cancel(ErrFenced) })
	return c, func() {
		stop()
		stopFenced()
		cancelTimeout()
		cancel(nil)
	}, nil
}

// dispatch records the side effect it is about to send the node, with what the node reports
// once it took effect, after the lease and the run's context allow it, and saves the record; the
// lease and the context must allow it still once the record is saved. Nothing is sent after it
// fails.
func (e *Engine) dispatch(ctx context.Context, n *node, state NodeState, step string, expect *Expect) error {
	if err := e.allowed(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	if r := e.nodeRecord(n.name); r != nil {
		r.State, r.Step, r.Held, r.Dispatched, r.Expect = state, step, n.held, time.Now().UTC(), expect
	}
	e.mu.Unlock()
	if err := e.save(ctx); err != nil {
		return err
	}
	return e.allowed(ctx)
}

// runNode is the run's node called name, or one the run did not plan, as a confirmation's
// without a plan.
func (e *Engine) runNode(name string) *node {
	if n := e.nodes[name]; n != nil {
		return n
	}
	return &node{name: name}
}

// Record is a copy of the run's record as it stands; nil before Start or Resume named the run.
func (e *Engine) Record() *Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rec == nil {
		return nil
	}
	rec := *e.rec
	return &rec
}

// started reports whether Start named the run.
func (e *Engine) started() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.rec != nil
}

// progress is what a step did.
type progress struct {
	// Wave are the nodes the step took; Done is set once no wave is left.
	Wave []string
	Done bool
}

// step runs the next wave: a coordinator alone, or a batch of nodes side by side, each as far as
// the run's Until takes it. A batch's errors are joined; each node of a failed batch still reaches
// its next safe point. The first node refused for a newer fence ends the run's context, so no
// other node is sent anything, and records the run Fenced.
func (e *Engine) step(ctx context.Context) (progress, error) {
	var waves [][]string
	for {
		if e.at >= len(e.rec.Plan) {
			return progress{Done: true}, nil
		}
		if e.wave == 0 {
			skipped, err := e.beginStage(ctx)
			if err != nil {
				return progress{}, e.fail(ctx, err)
			}
			if skipped {
				e.at++
				continue
			}
		}
		if waves = e.rec.Plan[e.at].Waves; e.wave < len(waves) {
			break
		}
		if err := e.endStage(ctx); err != nil {
			return progress{}, e.fail(ctx, err)
		}
	}
	wave := waves[e.wave]
	e.wave++
	e.ran++
	// The facts a descriptor reads are read once per wave; the plan read them for the first, and
	// a stage of a plan's start, also the first's, for its own.
	if e.wave > 1 {
		e.refresh(ctx)
	}
	// A stage of a plan gives config alone in an upgrade too, and the config of its own.
	configStage, planned := e.configStage(), e.at < len(e.planners)
	// A delivery changes a node that does not run the config yet, which deliverNode finds out, and
	// settles before the first such node; a reboot or an upgrade settles before its first wave.
	deliveries := e.req.Kind == KindDeliver || planned && configStage
	// A resume first ends the settle the resumed run stopped in.
	if e.ran == 1 {
		if err := e.settleResumed(ctx); err != nil {
			return progress{}, e.halt(ctx, err)
		}
	}
	// A wave the resumed run finished is settled around only once the run changes one of its
	// nodes again, as a delivery's wave is: before that node and after the wave.
	finished := e.finishedBefore(wave)
	if finished {
		e.say("%s: finished before the run was resumed; settled around only if changed again", strs.And(wave))
	}
	settles := !deliveries && !finished
	if settles {
		if err := e.settleFirst(ctx, wave); err != nil {
			return progress{}, e.halt(ctx, err)
		}
	}
	e.mu.Lock()
	e.rec.Current, e.rec.Settling = wave, nil
	if settles {
		e.rec.Settling = wave
	}
	e.mu.Unlock()
	errs := make([]error, len(wave))
	delivered := make([]bool, len(wave))
	var wg sync.WaitGroup
	for i, name := range wave {
		wg.Go(func() {
			n := e.nodes[name]
			var err error
			switch {
			case planned && (configStage || e.req.Kind == KindDeliver):
				if err = e.stageVersion(ctx, n); err == nil {
					delivered[i], err = e.deliverNode(ctx, n)
				}
			case e.req.Kind == KindDeliver:
				delivered[i], err = e.deliverNode(ctx, n)
			case e.req.Kind == KindDisrupt:
				err = e.disruptNode(ctx, n)
			case e.req.Kind == KindReboot:
				err = e.rebootNode(ctx, n)
			default:
				err = e.upgradeNode(ctx, n)
			}
			// The certificate follows the node's steps, so a node that gets its first config gets it
			// before chalkd takes a certificate alone.
			if err == nil {
				err = e.renewAfter(ctx, n)
			}
			// A node a pause stopped at its safe point stays where it stands.
			if haltedAt(err) {
				errs[i] = err
				return
			}
			if err == nil {
				// A trial the delivery leaves open keeps the node on trial.
				state, step := Done, ""
				e.mu.Lock()
				if r := e.nodeRecord(name); r != nil && r.State == Trial {
					state, step = Trial, r.Step
				}
				e.mu.Unlock()
				err = e.mark(ctx, n, state, step)
			} else {
				e.markFailed(ctx, n, err)
			}
			errs[i] = err
		})
	}
	wg.Wait()
	e.mu.Lock()
	e.rec.Current = nil
	settling := len(e.rec.Settling) > 0
	e.mu.Unlock()
	if err := errors.Join(errs...); err != nil {
		return progress{Wave: wave}, e.halt(ctx, err)
	}
	// A run that stops at its first delivery leaves that trial open, which it neither settles
	// after nor pauses with.
	if slices.Contains(delivered, true) && e.req.Until == UntilDeliver {
		return progress{Wave: wave, Done: true}, e.end(ctx, Stopped, "until")
	}
	// The degradation the wave's nodes expect lasts until the cluster settled after them. A wave
	// that changed no node, as deliveries to nodes that run the config already, has nothing to
	// settle.
	if settling {
		if err := e.settle(ctx, "after "+strs.And(wave)); err != nil {
			return progress{Wave: wave}, e.halt(ctx, err)
		}
		e.mu.Lock()
		e.rec.Settling = nil
		e.mu.Unlock()
	}
	for _, h := range e.healths {
		h.close(wave)
	}
	return progress{Wave: wave, Done: e.at == len(e.rec.Plan)-1 && e.wave >= len(waves)}, nil
}

// finishedBefore reports whether the resumed run finished every node of wave, in the stage the
// run is at.
func (e *Engine) finishedBefore(wave []string) bool {
	old := e.req.Resume
	if old == nil || e.at >= len(old.Plan) || old.Plan[e.at].Stage != e.rec.Plan[e.at].Stage {
		return false
	}
	nodes := old.Plan[e.at].Nodes
	return !slices.ContainsFunc(wave, func(name string) bool {
		nr := nodes[name]
		return nr == nil || nr.State != Done
	})
}

// settleFirst settles the run before the first node it changes, of the wave, once: the nodes
// of a wave that call it together wait for the one that settles, and all get how it ended.
func (e *Engine) settleFirst(ctx context.Context, wave []string) error {
	e.settleMu.Lock()
	defer e.settleMu.Unlock()
	if !e.settledOnce {
		e.settledOnce = true
		e.settleErr = e.settle(ctx, "before "+strs.And(wave))
	}
	return e.settleErr
}

// change is called before a step that changes the node of the wave the run takes: a stage, an
// activation, a reboot or a delivery. The run settles before the first such step, and after the
// wave.
func (e *Engine) change(ctx context.Context) error {
	e.mu.Lock()
	wave := e.rec.Current
	e.rec.Settling = wave
	e.mu.Unlock()
	return e.settleFirst(ctx, wave)
}

// settleResumed ends the settle after a wave the resumed run stopped in, once that wave's nodes
// were done. It counts as the settle before the first node the resume changes.
func (e *Engine) settleResumed(ctx context.Context) error {
	old := e.req.Resume
	if old == nil || len(old.Settling) == 0 || slices.ContainsFunc(old.Settling, func(name string) bool {
		nr := resumedNode(old, name)
		return nr == nil || nr.State != Done
	}) {
		return nil
	}
	where := "after " + strs.And(old.Settling)
	e.say("run: resumed in its settle %s; settling first", where)
	e.settleMu.Lock()
	defer e.settleMu.Unlock()
	e.settledOnce = true
	e.settleErr = e.settle(ctx, where)
	return e.settleErr
}

// halt ends the run after err: Paused when a pause that lasted MaxPause stopped it, Stopped,
// requested, when a stop request ended a pause or a settle, and nothing else failed; as fail
// records it otherwise.
func (e *Engine) halt(ctx context.Context, err error) error {
	joined, ok := err.(interface{ Unwrap() []error })
	errs := []error{err}
	if ok {
		errs = joined.Unwrap()
	}
	if slices.ContainsFunc(errs, func(one error) bool { return !haltedAt(one) }) {
		return e.fail(ctx, err)
	}
	saveCtx, cancel := afterStop(ctx)
	defer cancel()
	e.mu.Lock()
	state, why := Paused, e.rec.Reason
	e.mu.Unlock()
	halted := errs[0]
	if stopped, ok := errors.AsType[*StoppedError](halted); ok {
		state, why, halted = Stopped, "requested", stopped
	} else {
		halted, _ = errors.AsType[*PausedError](halted)
	}
	if serr := e.end(saveCtx, state, why); serr != nil {
		return errors.Join(halted, serr)
	}
	return halted
}

// haltedAt reports whether err stopped a node at a safe point: a pause that lasted MaxPause, or a
// stop request during a pause or a settle.
func haltedAt(err error) bool {
	_, paused := errors.AsType[*PausedError](err)
	_, stopped := errors.AsType[*StoppedError](err)
	return paused || stopped
}

// Run steps until every wave ran, a step failed or a stop request of the context's Stopper stopped
// it between two waves, a *StoppedError then. It says what a run that went through did and records
// how the run ended, also when its context ended after the last node was done.
func (e *Engine) Run(ctx context.Context) error {
	var stop <-chan struct{}
	if s := StopperOf(ctx); s != nil {
		var done func()
		stop, done = s.listen()
		defer done()
	}
	e.stopRequested = stop
	ctx, e.cancel = context.WithCancelCause(ctx)
	defer e.cancel(nil)
	defer e.watchHealth(ctx)()
	if e.degradedStart != "" {
		e.say("cluster: the run starts on a degraded cluster: --allow-degraded=%q", e.degradedStart)
	}
	for {
		p, err := e.step(ctx)
		if err != nil {
			return err
		}
		if p.Done {
			break
		}
		select {
		case <-stop:
			saveCtx, cancel := afterStop(ctx)
			defer cancel()
			if err := e.end(saveCtx, Stopped, "requested"); err != nil {
				return err
			}
			return e.stopped(p.Wave)
		default:
		}
	}
	e.summary()
	if e.rec.State != Running {
		return nil
	}
	state, reason := Succeeded, ""
	switch {
	case e.req.Until == UntilStage || e.req.Until == UntilActivate:
		state, reason = Stopped, "until"
	case e.rec.Reason == ReasonNotHandedOver:
		reason = ReasonNotHandedOver
	}
	saveCtx, cancel := afterStop(ctx)
	defer cancel()
	return e.end(saveCtx, state, reason)
}

// fail records the run Fenced, with the newer fence, when a node refused it for one; Stopped,
// requested, when its context ended for a stop; RolledBack when each node's error is a trial
// that was rolled back; Failed otherwise; and returns err. A delivery that
// failed says what the nodes run. It saves the record also after the run's context ended, for
// saveAfterStop at most.
func (e *Engine) fail(ctx context.Context, err error) error {
	state, reason := Failed, ""
	saveCtx, cancel := afterStop(ctx)
	defer cancel()
	switch accepted, fenced := Fenced(err); {
	case fenced:
		if serr := e.end(saveCtx, FencedOut, accepted); serr != nil {
			e.warn("%v", serr)
		}
		return fencedError{withoutCancels(err)}
	case stopping(ctx):
		state, reason = Stopped, "requested"
	case e.req.Kind == KindDeliver:
		if rolledBackAlone(err) {
			state = RolledBack
		}
		e.deliverySummary(ctx)
	}
	if serr := e.end(saveCtx, state, reason); serr != nil {
		return errors.Join(err, serr)
	}
	return err
}

// rolledBackAlone reports whether err, or each error joined in it, is a trial that was rolled back.
func rolledBackAlone(err error) bool {
	errs := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs = joined.Unwrap()
	}
	return !slices.ContainsFunc(errs, func(one error) bool {
		_, ok := errors.AsType[*TrialRolledBackError](one)
		return !ok
	})
}

// fencedError is the error of a run a newer fence stopped: it matches ErrFenced and says the
// node's refusal alone, so the caller says that another run took over once.
type fencedError struct{ err error }

func (f fencedError) Error() string   { return f.err.Error() }
func (f fencedError) Unwrap() []error { return []error{ErrFenced, f.err} }

// withoutCancels is err, joined of a batch's errors, without the calls the run's own end
// cancelled, as the other nodes' calls a fence stopped; err itself when nothing else is left.
func withoutCancels(err error) error {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return err
	}
	var kept []error
	for _, e := range joined.Unwrap() {
		if _, refused := Fenced(e); refused || !cancelled(e) {
			kept = append(kept, e)
		}
	}
	if len(kept) == 0 {
		return err
	}
	return errors.Join(kept...)
}

// cancelled reports whether err is a call the run's end cancelled, by its context or its cause.
func cancelled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, ErrFenced) || connect.CodeOf(err) == connect.CodeCanceled
}

// end records how the run ended, and what a run that failed or a stop request ended left open on
// its nodes.
func (e *Engine) end(ctx context.Context, state RunState, reason string) error {
	e.mu.Lock()
	e.rec.State, e.rec.Reason = state, reason
	// A stage the run finished keeps its state, as one a refused resume kept does.
	if i := min(e.at, len(e.rec.Plan)-1); i >= 0 && e.rec.Plan[i].State != Succeeded {
		e.rec.Plan[i].State = state
	}
	e.rec.Open = nil
	if state != Paused {
		e.rec.Health = nil
	}
	if state == Failed || reason == "requested" {
		e.rec.Open = e.open()
	}
	e.mu.Unlock()
	return e.save(ctx)
}

// summary says what a run that went through did, as chalkctl said it.
func (e *Engine) summary() {
	if e.req.Kind == KindDeliver || e.req.Kind == KindReboot || e.req.Kind == KindDisrupt {
		return
	}
	images := map[string]bool{}
	for _, img := range e.req.Images {
		images[img.Name()] = true
	}
	names := strings.Join(slices.Sorted(maps.Keys(images)), ", ")
	count := strs.Count(len(e.nodes), "node")
	rollback := e.req.Kind == KindRollback
	switch {
	case rollback && e.req.Until == UntilActivate:
		e.say("staged %s on %s; it boots with their next reboot, which chalkctl node reboot runs, and an upgrade to the image they run leaves it staged", statusview.BootImageName(e.rollbackTo), count)
	case rollback:
		e.say("rolled back %s to %s", count, statusview.BootImageName(e.rollbackTo))
	case e.req.Until == UntilStage:
		e.say("staged %s on %s; chalkctl node activate makes it boot next", names, count)
	case e.req.Until == UntilActivate:
		e.say("activated %s on %s; it boots with their next reboot, which chalkctl node reboot runs", names, count)
	default:
		e.say("upgraded %s to %s", count, names)
	}
}

// call is Nodes.Call that ends the run's context once a node refuses a call for a newer fence,
// so no other goroutine of the run sends anything.
func (e *Engine) call(ctx context.Context, name string, fn func(conn *client.Conn) error) error {
	err := e.Nodes.Call(ctx, name, fn)
	e.noteFenced(err)
	return err
}
