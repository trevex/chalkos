// Package engine runs rollouts: it plans a change of images or config over a cluster's nodes and
// takes each node through observed, recorded and fenced steps. chalkctl runs it to completion. It
// names no flavor: a flavor's Policy decides its nodes' gates, actions and constraints, and its
// flavor.Roles their roles. Every command that changes nodes takes a fencing token through Take,
// which saves it in a Store's record; chalkctl's FileStore holds the cluster's run lock meanwhile.
package engine

import (
	"time"

	"github.com/trevex/chalkos/pkg/client"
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
}

// RecordFence is the token the last command of the cluster took, and the executor that took it.
type RecordFence struct {
	Cluster    string `json:"cluster"`
	Generation uint64 `json:"generation"`
	Executor   string `json:"executor,omitempty"`
}

// String is the token, cluster/generation.
func (f RecordFence) String() string {
	return client.Fence{Cluster: f.Cluster, Generation: f.Generation}.String()
}

// Unfinished reports whether r is a run that did not succeed: running, stopped, failed or fenced.
func (r *Record) Unfinished() bool { return r != nil && r.ID != "" && r.State != Succeeded }
