package engine

import (
	"context"
	"errors"
	"time"

	"google.golang.org/protobuf/types/known/anypb"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Phase is where in a node's steps a policy's hooks run.
type Phase string

const (
	// BeforeReboot holds a node before the image a run activated boots: gates, then actions.
	BeforeReboot Phase = "beforeReboot"
	// Ready checks a rebooted node serves its cluster again: gates, on every look of the wait.
	Ready Phase = "ready"
	// AfterReboot releases a node once it is ready: actions, which run also after a stop request
	// or another node's failure.
	AfterReboot Phase = "afterReboot"
	// BeforeDelivery holds a coordinator before an ordered delivery changes what it runs.
	BeforeDelivery Phase = "beforeDelivery"
	// Delivered checks a node serves its cluster with the config on trial: gates, retried until
	// the trial's deadline.
	Delivered Phase = "delivered"
)

// Options are a run's flavor options, by flavor and then by name, such as
// {"kubernetes": {"allowDowntime": "true"}}; a front end fills them from its flags.
type Options map[string]map[string]string

// PolicyParams are what a flavor's policy is built with for a run.
type PolicyParams struct {
	// Options are the flavor's options of the run.
	Options map[string]string
	// Timeout bounds the run's waits for each node and its actions, such as a drain.
	Timeout time.Duration
	// GateWait is how long a phase's gates are retried, such as a wait for etcd's quorum.
	GateWait time.Duration
	// AllowDisruption lets gates pass that say the cluster loses availability, as
	// --allow-disruption does.
	AllowDisruption bool
}

// Orchestrated is a flavor whose nodes a run holds, checks and orders through a Policy. A node
// whose flavor has none has no role: no holds and no gates, in batches by name.
type Orchestrated interface {
	Policy(p PolicyParams) Policy
}

// Policy is a flavor's part in a run: its phases' hooks, the constraints on versions its cluster
// keeps, and its error when a held member has no coordinator to act through. The flavor's
// flavor.Roles reads its nodes' roles.
type Policy interface {
	Flavor() string
	Phase(p Phase) PhaseSpec
	Constraints() []Constraint
	// NoCoordinator is the error of a run that must hold node, a member, through a coordinator
	// while the cluster has none.
	NoCoordinator(node string) error
}

// PhaseSpec is a phase's hooks: gates are retried until Timeout and must all pass, then actions
// run, each retried while it asks to be with a poll.Later error. A Timeout of 0 is the run's
// PolicyParams.GateWait. Rerun runs the gates again after an action ran; OnTimeout says what a
// gate's timeout does: OnTimeoutFail, as when empty, or OnTimeoutPause.
type PhaseSpec struct {
	Gates, Actions []Hook
	Timeout        time.Duration
	Rerun          bool
	OnTimeout      string
}

// What a gate's timeout does.
const (
	OnTimeoutFail  = "fail"
	OnTimeoutPause = "pause"
)

// Hook is a gate or an action of a phase.
type Hook struct {
	// Name names it in the record's pinned choices and trail, as "etcd-quorum".
	Name string
	// Step names it in its step in place of Name, as a descriptor's step does with its place in
	// the phase, "actions[1]/drain", so two steps of one hook have a result and a pin each.
	Step string
	// When selects the nodes it runs for, by role; nil runs it for every node. Go policies set it.
	When func(flavor.Role) bool
	// Applies, when set, decides in place of When for the target, as a descriptor's step's when
	// does over the target's facts, config and change.
	Applies func(ctx context.Context, x Exec, target string) (bool, error)
	// Completion marks an action that releases a node, which runs also after a stop request or
	// another node's failure, never after another executor took over.
	Completion bool
	// Run runs it for the target. A gate's poll.Permanent error denies at once, any other error is
	// retried until the phase's timeout, a poll.Later one after its delay. An action's poll.Later
	// error is retried the same way, until the run's timeout; any other ends the run.
	Run func(ctx context.Context, x Exec, target string) error
}

// Constraint is a bound a flavor's cluster keeps across its nodes, such as Kubernetes's version
// skew: a delivery that changes what it bounds goes to the coordinators first, one at a time, each
// held and on trial until it serves.
type Constraint interface {
	Name() string
	// CheckImages refuses an upgrade in which a node, by name, installs an image of the facts that
	// breaks the bound against what the cluster's nodes run.
	CheckImages(ctx context.Context, x Exec, facts map[string]*anypb.Any) error
	// Changes says how delivering the cluster's config to node changes what the bound compares,
	// against running, the node's config, as "the API server from 1.37.1 to 1.37.2"; "" for
	// none.
	Changes(x Exec, node string, running config.Redacted) (string, error)
	// CheckConfig refuses delivering the config to the nodes named when it breaks the bound.
	CheckConfig(ctx context.Context, x Exec, named []string) error
	// Summary says which nodes run what the bound compares, as a delivery that stopped prints it.
	Summary(ctx context.Context, x Exec) []string
}

// Exec is what a policy's hooks and constraints reach the cluster with.
type Exec interface {
	// Say prints a line of the run's progress and adds it to the trail.
	Say(format string, args ...any)
	// Call runs fn on a connection to node; fn's error names the node. It fails without a call
	// once the run may send nothing more: its lease lapsed or it ended.
	Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error
	// Via calls fn on a coordinator: the run's pinned choice for this hook first, then prefer
	// when it is one, then the others, moving on past those whose error next accepts. It pins the
	// coordinator it tries in the record before it calls it, and fails with ErrNoCoordinator
	// while the cluster has none. It fails as Call does, and asks no other coordinator, once the
	// run may send nothing more or cannot save its choice.
	Via(ctx context.Context, prefer string, next func(error) bool, fn func(conn *client.Conn) error) (string, error)
	// Option is the flavor's option of the run, as "true"; "" when unset.
	Option(name string) string
	// Poll is the time between two looks at what a hook waits for.
	Poll() time.Duration
	// Cluster is the cluster the run changes.
	Cluster() flavor.Cluster
	// Each runs fn on each node of names whose image carries the policy's flavor, one after the
	// other, or with nil on every node of the cluster. A node that cannot be reached is given with
	// its error; once the run started, so is a node the run may send nothing more, as after its
	// lease lapsed, without fn.
	Each(ctx context.Context, names []string, fn func(ctx context.Context, conn *client.Conn) (any, error)) []NodeResult
}

// NodeResult is what Each read of a node.
type NodeResult struct {
	Node  string
	Value any
	Err   error
}

// ErrNoCoordinator is Exec.Via's error while the cluster has no coordinator to ask.
var ErrNoCoordinator = errors.New("the cluster has no coordinator to ask; pass --fleet")
