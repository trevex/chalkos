// Package engine runs rollouts: it plans a change of images or config over a cluster's nodes and
// takes each node through observed, recorded and fenced steps. chalkctl runs it to completion. It
// names no flavor: a flavor's Policy decides its nodes' gates, actions and constraints, and its
// flavor.Roles their roles. Every command that changes nodes takes a fencing token through Take,
// which saves it in a Store's record; chalkctl's FileStore holds the cluster's run lock meanwhile.
package engine

import (
	"time"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// APIVersion is the run record's schema; it changes freely until chalkos is public.
const APIVersion = "engine.chalkos.dev/v1alpha1"

// Kind is what a run does.
type Kind string

const (
	KindUpgrade  Kind = "upgrade"
	KindRollback Kind = "rollback"
	KindReboot   Kind = "reboot"
	KindDeliver  Kind = "deliver"
	// KindDisrupt holds one node, hands it to whoever interrupts it in place, and releases it once
	// it is back: a reboot whose Reboot is someone else's.
	KindDisrupt Kind = "disrupt"
)

// RunState is where a run stands.
type RunState string

const (
	// Running is a run under way, or one whose executor stopped without recording why.
	Running RunState = "Running"
	// Stopped is a run that reached its Until or was asked to stop.
	Stopped RunState = "Stopped"
	// Failed is a run a node's error ended.
	Failed RunState = "Failed"
	// FencedOut is a run a newer executor's fence ended.
	FencedOut RunState = "Fenced"
	// Succeeded is a run that took every node where it was asked to.
	Succeeded RunState = "Succeeded"
	// Paused is a run that waits for its cluster's health at a safe point, or that stopped there
	// after its --max-pause; --resume continues it.
	Paused RunState = "Paused"
	// RolledBack is a delivery that ended with a trial nothing confirmed, which the node or the
	// run rolled back: its nodes run the config from before, and nothing is left to resume.
	RolledBack RunState = "RolledBack"
)

// Record is a cluster's run record: the last run of the cluster, or, without one, only the fence
// the last command took.
type Record struct {
	APIVersion string `json:"apiVersion"`
	// ID names the run, as "lab-20261202-43"; empty for a record of a command's fence alone.
	ID       string      `json:"id,omitempty"`
	Cluster  string      `json:"cluster"`
	Kind     Kind        `json:"kind,omitempty"`
	Executor string      `json:"executor,omitempty"`
	Fence    RecordFence `json:"fence"`
	State    RunState    `json:"state,omitempty"`
	Started  time.Time   `json:"started,omitzero"`
	Updated  time.Time   `json:"updated,omitzero"`
	Inputs   Inputs      `json:"inputs,omitzero"`
	Plan     []Stage     `json:"plan,omitempty"`
	// Plans counts the calls of the plan hooks of the run's descriptors: one for each start and
	// resume of a run whose flavor plans its stages.
	Plans   int      `json:"plans,omitempty"`
	Current []string `json:"current,omitempty"`
	// Settling is the wave the run settles after, from the first step that changes one of its
	// nodes until the settle ended; a resume of a run stopped in that settle, once the wave's
	// nodes were done, settles first.
	Settling []string     `json:"settling,omitempty"`
	Choices  []Choice     `json:"choices,omitempty"`
	Trail    TrailSummary `json:"trail,omitzero"`
	Resumes  []Resumed    `json:"resumes,omitempty"`
	// Reason says why a Stopped run stopped: "until" for its Until, "requested" for a stop asked
	// for, as with Ctrl-C. For a Fenced run it is the newer token a node accepted, as "lab/44";
	// for a Paused one what paused it: "ClusterDegraded" or "GateTimeout". A disruption whose
	// HandOver handed the node to nobody records ReasonNotHandedOver from then on, which it ends
	// with when it succeeds.
	Reason string `json:"reason,omitempty"`
	// Open says what a stopped or failed run left open on its nodes, such as "w2: cordoned".
	Open []string `json:"open,omitempty"`
	// Health is what paused the run: its cluster's last unhealthy look, or the last answer of a
	// gate whose timeout pauses.
	Health *HealthObservation `json:"health,omitempty"`
	// Degraded is the reason --allow-degraded gave to start the run on a cluster whose health was
	// not OK.
	Degraded string `json:"degraded,omitempty"`
	// Handover records that the cluster's runs moved to or from the chalkos controller. chalkctl
	// refuses to run a cluster whose handover names a controller it moved to.
	Handover *Handover `json:"handover,omitempty"`
}

// ReasonNotHandedOver is the Reason of a disruption whose HandOver handed the node to nobody.
const ReasonNotHandedOver = "not handed over"

// HealthObservation is an unhealthy look at a cluster's health: the answer's result and reason,
// its message, and since when health has been so.
type HealthObservation struct {
	Result  string    `json:"result"`
	Reason  string    `json:"reason,omitempty"`
	Message string    `json:"message,omitempty"`
	Since   time.Time `json:"since"`
}

// RecordFence is the token the last command of the cluster took, and the executor that took it.
type RecordFence struct {
	Cluster    string `json:"cluster"`
	Generation uint64 `json:"generation"`
	Executor   string `json:"executor,omitempty"`
}

// Handover says that a cluster's runs moved between chalkctl and the chalkos controller.
type Handover struct {
	// To is the location of the controller that runs the cluster now, as
	// kubernetes://admin@lab/chalkos; empty once the cluster came back.
	To string `json:"to,omitempty"`
	// From is the location the cluster came back from, which chalkctl cluster export writes.
	From string    `json:"from,omitempty"`
	At   time.Time `json:"at"`
}

// String is the token, cluster/generation.
func (f RecordFence) String() string {
	return client.Fence{Cluster: f.Cluster, Generation: f.Generation}.String()
}

// Unfinished reports whether r is a run that did not succeed: running, stopped, failed or fenced.
// A delivery whose trial was rolled back is finished: resuming it would only try the config again.
func (r *Record) Unfinished() bool {
	return r != nil && r.ID != "" && r.State != Succeeded && r.State != RolledBack
}

// Until is how far a run takes its nodes.
type Until string

const (
	// UntilStage stops once a node's image is staged.
	UntilStage Until = "stage"
	// UntilActivate stops once it boots next.
	UntilActivate Until = "activate"
	// UntilReboot reboots the node into it, held by its policy, and waits until it is healthy.
	UntilReboot Until = "reboot"
	// UntilDeliver delivers config to the first node that does not run it, on trial, and leaves
	// the trial open.
	UntilDeliver Until = "deliver"
	// UntilConfirm delivers to every node and confirms each trial.
	UntilConfirm Until = "confirm"
)

// Inputs are what a run was asked to do, which --resume runs again unchanged.
type Inputs struct {
	Command string `json:"command,omitempty"`
	// Nodes are the nodes the command named, none for every node; Image the image it named.
	Nodes          []string `json:"nodes,omitempty"`
	Image          string   `json:"image,omitempty"`
	Until          Until    `json:"until,omitempty"`
	MaxUnavailable int      `json:"maxUnavailable,omitempty"`
	Timeout        string   `json:"timeout,omitempty"`
	Try            string   `json:"try,omitempty"`
	Recover        bool     `json:"recover,omitempty"`
	RetryFailed    bool     `json:"retryFailed,omitempty"`
	NoHold         bool     `json:"noHold,omitempty"`
	NoConfirm      bool     `json:"noConfirm,omitempty"`
	Options        Options  `json:"options,omitempty"`
	// Set are the values of descriptor flags the run was given, by flavor.
	Set Options `json:"set,omitempty"`
	// AllowDisruption lets gates pass that say the cluster loses availability.
	AllowDisruption bool `json:"allowDisruption,omitempty"`
	// AllowDegraded is the reason the run may start on a cluster whose health is not OK; MaxPause
	// how long a pause may last before the run stops.
	AllowDegraded string `json:"allowDegraded,omitempty"`
	MaxPause      string `json:"maxPause,omitempty"`
	// Images are the images an upgrade stages, by name.
	Images map[string]ImageInput `json:"images,omitempty"`
	// Documents are the versions of the config each node gets, by node.
	Documents      map[string]string `json:"documents,omitempty"`
	ConfigWithheld bool              `json:"configWithheld,omitempty"`
	// RollbackTo is the root hash, in hex, of the image a rollback boots.
	RollbackTo string `json:"rollbackTo,omitempty"`
	// Flags are the front end's flags the run was given whose values it does not keep, as
	// "--ignore-unit", which a resume cannot give again.
	Flags []string `json:"flags,omitempty"`
}

// ImageInput is an image an upgrade stages.
type ImageInput struct {
	Nodes []string `json:"nodes"`
	// To is its store's root hash, in hex; Source where the front end read it, as an image
	// directory or a registry reference.
	To     string `json:"to"`
	Source string `json:"source,omitempty"`
}

// Stage is a stage of a run's plan: its waves of nodes and where each node stands. A run has one
// stage named after its kind, or the stages a flavor's plan hook answered, and then the rest
// stage for the nodes they did not take. A stage of a plan keeps what the hook answered of it;
// one that has not started has no state, and one skipped because its done held says "done".
type Stage struct {
	Stage    string                 `json:"stage"`
	Delivery string                 `json:"delivery"`
	State    RunState               `json:"state,omitempty"`
	Skipped  string                 `json:"skipped,omitempty"`
	Waves    [][]string             `json:"waves"`
	Nodes    map[string]*NodeRecord `json:"nodes"`
	Select   string                 `json:"select,omitempty"`
	Requires string                 `json:"requires,omitempty"`
	Done     string                 `json:"done,omitempty"`
	Versions map[string]any         `json:"versions,omitempty"`
	// Config and Image are what the stage gives its nodes: Image is "running" or "desired".
	Config *orchestration.StageConfig `json:"config,omitempty"`
	Image  string                     `json:"image,omitempty"`
	// Order is the stage's own order, which made its waves; the descriptor's when empty.
	Order []orchestration.Wave `json:"order,omitempty"`
	// first are the nodes the stage's order takes one at a time, which a delivery holds and puts
	// on trial; nil for a stage not of a plan.
	first map[string]bool
}

// The deliveries of a stage.
const (
	DeliveryReboot = "reboot"
	DeliveryLive   = "live"
)

// NodeState is where a node of a run stands.
type NodeState string

const (
	Pending    NodeState = "Pending"
	Staging    NodeState = "Staging"
	Staged     NodeState = "Staged"
	Holding    NodeState = "Holding"
	Activating NodeState = "Activating"
	Rebooting  NodeState = "Rebooting"
	// HandedOver is a disruption's node that the run held and handed over: the infrastructure may
	// interrupt it, and the run waits for it to come back.
	HandedOver NodeState = "HandedOver"
	NodeReady  NodeState = "Ready"
	Releasing  NodeState = "Releasing"
	Delivering NodeState = "Delivering"
	Trial      NodeState = "Trial"
	Confirming NodeState = "Confirming"
	Done       NodeState = "Done"
	FellBack   NodeState = "FellBack"
	NodeFailed NodeState = "Failed"
)

// NodeRecord is where a node of a run stands, and what the run dispatched to it last.
type NodeRecord struct {
	// Role is "coordinator", "member" or empty.
	Role string `json:"role,omitempty"`
	// Delivery is how the node's stage of a plan changes it, once the stage started: "reboot" into
	// another image, or "live" for config alone.
	Delivery string    `json:"delivery,omitempty"`
	State    NodeState `json:"state"`
	// Step is the ensure step the node is in, as "ensure-booted".
	Step string `json:"step,omitempty"`
	// Held is set while the node's policy holds it: once its hold's actions passed, until its
	// release.
	Held bool `json:"held,omitempty"`
	// Holds counts the holds the run started of the node, which name the current hold's steps.
	Holds      int          `json:"holds,omitempty"`
	Dispatched time.Time    `json:"dispatched,omitzero"`
	Expect     *Expect      `json:"expect,omitempty"`
	Trial      *TrialRecord `json:"trial,omitempty"`
	Error      string       `json:"error,omitempty"`
}

// Expect is what the side effect dispatched last makes the node report once it took effect.
type Expect struct {
	RootHash  string `json:"rootHash,omitempty"`
	NotBootID string `json:"notBootId,omitempty"`
	Version   string `json:"version,omitempty"`
	// Certificate is the fingerprint of the node certificate the run delivered.
	Certificate string `json:"certificate,omitempty"`
}

// TrialRecord is a config the run delivered on trial.
type TrialRecord struct {
	Version  string    `json:"version"`
	Previous string    `json:"previous"`
	Deadline time.Time `json:"deadline"`
}

// Choice is a node a hook picked through Exec.Via, pinned for the run and its resumes. Sent is set
// for a write from before its call until the call is known never to have left: a write the node
// may have run is asked of no other node.
type Choice struct {
	Step string `json:"step"`
	Node string `json:"node"`
	Sent bool   `json:"sent,omitempty"`
}

// TrailSummary is the last line of a run's trail and how many it has.
type TrailSummary struct {
	Last    string `json:"last,omitempty"`
	Entries int    `json:"entries,omitempty"`
}

// Resumed is a resume of a run, under a new fence.
type Resumed struct {
	At       time.Time   `json:"at"`
	Fence    RecordFence `json:"fence"`
	Executor string      `json:"executor,omitempty"`
}
