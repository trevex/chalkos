// Package orchestration reads a flavor's orchestration descriptor, the checked JSON of the
// image's chalkos.orchestration: its roles, waves, phases, health, constraints, consistency rules,
// flags, plan hook and rotations. It holds the CEL environment the descriptor's expressions are checked and
// evaluated in, and the checks an image's build runs. chalkd links it for those checks and its
// boot's health hooks; the engine for runs. It imports no part of the SDK.
package orchestration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"
)

// APIVersion is the descriptor's schema version; it changes freely until chalkos is public.
const APIVersion = "orchestration.chalkos.dev/v1alpha1"

// File is the descriptor's name in an image's contract directory and contract layer.
const File = "orchestration.json"

// Descriptor is a flavor's orchestration descriptor. Every string named Expr, When, Select or
// Rule is CEL, checked against the environment of its place (Env).
type Descriptor struct {
	APIVersion string `json:"apiVersion"`
	Flavor     string `json:"flavor"`
	// Facts is the hook whose answer is node.status.<flavor>, polled on each node once per engine
	// step; Plan the hook that splits a change into stages.
	Facts *HookRef `json:"facts,omitempty"`
	Plan  *HookRef `json:"plan,omitempty"`
	// Changes are typed fields over running and desired config and image: change.<flavor>.<name>.
	Changes map[string]string `json:"changes,omitempty"`
	// Roles name a node's roles: each true expression's name.
	Roles map[string]string `json:"roles,omitempty"`
	// Coordinator and Member name the roles the engine treats as coordinator and member;
	// "coordinator" and "member" when empty. HoldNote says how a held member stays, as
	// "cordoned".
	Coordinator string   `json:"coordinator,omitempty"`
	Member      string   `json:"member,omitempty"`
	HoldNote    string   `json:"holdNote,omitempty"`
	Messages    Messages `json:"messages,omitzero"`
	Order       []Wave   `json:"order,omitempty"`
	Health      *Health  `json:"health,omitempty"`
	// Phases by name: beforeReboot, ready, afterReboot, beforeDelivery, delivered.
	Phases      map[string]Phase `json:"phases,omitempty"`
	Constraints []Rule           `json:"constraints,omitempty"`
	Consistency []Rule           `json:"consistency,omitempty"`
	Flags       map[string]Flag  `json:"flags,omitempty"`
	Status      Status           `json:"status,omitzero"`
	// Commands names the flavor's chalkctl commands, and Operations are their subcommands.
	Commands   *Commands            `json:"commands,omitempty"`
	Operations map[string]Operation `json:"operations,omitempty"`
	// Rotations are what the flavor does in the rotations of its materials, by the material or
	// group a rotation names; one without an entry rotates generically.
	Rotations map[string]Rotation `json:"rotations,omitempty"`
	// Bootstrap initializes an uninitialized cluster on one node; Join then brings the other nodes
	// in by waves. They go together.
	Bootstrap *Bootstrap `json:"bootstrap,omitempty"`
	Join      *Join      `json:"join,omitempty"`
	// MaxNodes bounds the clusters cost estimates assume; 100 when 0.
	MaxNodes int `json:"maxNodes,omitempty"`
}

// Phases are the phases a descriptor may name, sorted.
var Phases = []string{"afterReboot", "beforeDelivery", "beforeReboot", "delivered", "ready", "remove", "revoke"}

// actionPhases are the phases of actions alone: remove runs before chalkctl node remove retires a
// node's name, revoke for each entry of the revocation lists, with entry in PlaceRevoke.
var actionPhases = []string{"remove", "revoke"}

// Bootstrap is how a cluster is initialized: on the first node by name that Select holds for,
// which gets its materials first, the Actions run, a DENIED with a reason of Done counting as
// initialized already. ClusterID, CEL over steps, gives the ID the secrets file records;
// ClusterIDOf, CEL over a running node, the ID it reports, which a later run compares with it.
type Bootstrap struct {
	Select      string   `json:"select"`
	Actions     []Step   `json:"actions"`
	Done        []string `json:"done,omitempty"`
	ClusterID   string   `json:"clusterId"`
	ClusterIDOf string   `json:"clusterIdOf,omitempty"`
}

// Join is how nodes join an initialized cluster: in the waves of Order, each wave released its
// materials once every endpoint Endpoints names answers, and done once Joined holds for each of
// its nodes, within Timeout (20m when 0). Until then a node is joining: CountsForQuorum says
// whether it counts, and ExpectDegraded is the degradation a join causes.
type Join struct {
	Order           []Wave          `json:"order"`
	Joined          string          `json:"joined"`
	CountsForQuorum string          `json:"countsForQuorum,omitempty"`
	ExpectDegraded  *ExpectDegraded `json:"expectDegraded,omitempty"`
	Endpoints       string          `json:"endpoints,omitempty"`
	Timeout         Duration        `json:"timeout,omitzero"`
}

// DefaultJoinTimeout is how long a node of a join wave has to join when Join.Timeout is 0.
const DefaultJoinTimeout = 20 * time.Minute

// Rotation is what a rotation of a material or group does in each of its phases besides
// delivering the holders their materials. The nodes Each selects take every phase one at a time,
// in the order the caller passes them: Before must pass before a node's turn, the node gets its
// materials and then Hooks run on it, and the node counts once Gate passes on it. The other
// holders get their materials side by side after them. Refresh runs once every node applied the
// refresh phase. The finish waits until FinishAfter, CEL giving a duration, has passed since the
// switch, and until each of FinishGuards passes. A rotation never pauses for the operator.
// Before, Gate, Hooks, FinishGuards and their when and args are CEL of PlaceRotation, FinishAfter
// of PlaceRotationFinish.
type Rotation struct {
	Each         string                 `json:"each,omitempty"`
	Before       *Step                  `json:"before,omitempty"`
	Gate         *Step                  `json:"gate,omitempty"`
	Hooks        []Step                 `json:"hooks,omitempty"`
	Refresh      *Step                  `json:"refresh,omitempty"`
	FinishAfter  string                 `json:"finishAfter,omitempty"`
	FinishGuards map[string]FinishGuard `json:"finishGuards,omitempty"`
}

// FinishGuard is a read hook the finish waits for, on.anyOf or on.each: it passes once the hook
// answers OK, on every node for on.each. A RETRY says the cluster gets there on its own, a DENIED
// that someone must act; a hook that does not answer holds the guard too. None of these fails
// the rotation.
type FinishGuard struct {
	Step
	// ExpectWithin is how long after the refresh was applied the guard usually passes; past it the
	// guard is reported overdue, and still holds. Zero never reports it.
	ExpectWithin Duration `json:"expectWithin,omitzero"`
	// Timeout bounds one call of the hook; DefaultGuardTimeout when zero, at most the driver's
	// timeout. A call that runs out of time holds the guard as unanswered.
	Timeout Duration `json:"timeout,omitzero"`
	// RefreshOnRetry runs the rotation's refresh again after a RETRY, at most once per the
	// driver's timeout, as for a rewrite of objects under an old key.
	RefreshOnRetry bool `json:"refreshOnRetry,omitempty"`
	// Overridable is false for a guard finishNow never passes, as one that keeps data readable;
	// true when unset.
	Overridable *bool `json:"overridable,omitempty"`
}

// CanOverride reports whether finishNow passes the guard.
func (g FinishGuard) CanOverride() bool { return g.Overridable == nil || *g.Overridable }

// DefaultGuardTimeout bounds one call of a finish guard's hook whose Timeout is zero.
const DefaultGuardTimeout = time.Minute

// rotationStep is a step of a rotation and its path below the rotation.
type rotationStep struct {
	Step
	path string
	// target is set for a step that runs about the node in turn: on it, without on.
	target bool
}

// steps are the rotation's steps in the order of their paths.
func (r Rotation) steps() []rotationStep {
	var out []rotationStep
	one := func(path string, s *Step, target bool) {
		if s != nil {
			out = append(out, rotationStep{*s, path, target})
		}
	}
	one("before", r.Before, true)
	for _, name := range slices.Sorted(maps.Keys(r.FinishGuards)) {
		g := r.FinishGuards[name]
		one("finishGuards."+name, &g.Step, false)
	}
	one("gate", r.Gate, true)
	for i, s := range r.Hooks {
		one(fmt.Sprintf("hooks[%d]", i), &s, true)
	}
	one("refresh", r.Refresh, false)
	return out
}

// HookRef names a hook of the image's hook table.
type HookRef struct {
	Hook string `json:"hook"`
}

// Messages replace the engine's own words for a flavor.
type Messages struct {
	// NoCoordinator is the error of a run that must hold a member through a coordinator the
	// cluster lacks; %s is the member.
	NoCoordinator string `json:"noCoordinator,omitempty"`
}

// Wave selects the nodes of a run's next waves: those Select holds for and no earlier wave took,
// at most MaxParallel at once, or the run's --max-unavailable when 0. When, over change, skips
// the wave for a run it does not hold for, whose nodes fall to later waves.
type Wave struct {
	Select      string `json:"select"`
	MaxParallel int    `json:"maxParallel,omitempty"`
	When        string `json:"when,omitempty"`
}

// Health is how the engine judges a node's boot (Node, run by chalkd) and the cluster (Cluster,
// Expect, Settle, Interval, Tolerate).
type Health struct {
	Node     []Step   `json:"node,omitempty"`
	Cluster  []Step   `json:"cluster,omitempty"`
	Expect   string   `json:"expect,omitempty"`
	Settle   Duration `json:"settle,omitzero"`
	Interval Duration `json:"interval,omitzero"`
	Tolerate Tolerate `json:"tolerate,omitzero"`
}

// Tolerate is the degradation outside a run's current wave that does not pause it.
type Tolerate struct {
	MaxUnhealthyNodes int `json:"maxUnhealthyNodes,omitempty"`
}

// Phase is a phase's gates and actions, how long its gates are retried, what a timeout does, and
// the degradation it causes.
type Phase struct {
	Gates          []Step          `json:"gates,omitempty"`
	Actions        []Step          `json:"actions,omitempty"`
	Timeout        Duration        `json:"timeout,omitzero"`
	OnTimeout      string          `json:"onTimeout,omitempty"` // "pause" or "fail"; "fail" when empty
	ExpectDegraded *ExpectDegraded `json:"expectDegraded,omitempty"`
}

// Step is a call of a hook: where it runs, for which nodes, with which arguments.
type Step struct {
	Hook string `json:"hook"`
	// On is where the step runs; a node health hook has none: it runs on the booting node.
	On On `json:"on,omitzero"`
	// When selects the targets the step runs for; every target when empty.
	When string `json:"when,omitempty"`
	// Args are CEL, each giving the argument of its name.
	Args map[string]string `json:"args,omitempty"`
	// Completion marks an afterReboot action that runs also after a stop or failure.
	Completion bool        `json:"completion,omitempty"`
	Disruptive *Disruptive `json:"disruptive,omitempty"`
	// Done are reasons a DENIED answer counts as OK with.
	Done []string `json:"done,omitempty"`
	// MaxParallel bounds an on.each step's calls at once; 1 when 0.
	MaxParallel int `json:"maxParallel,omitempty"`
}

// On is where a step runs: on the target, on one node AnyOf selects (the engine picks and pins
// it), or on every node Each selects.
type On struct {
	Target bool
	AnyOf  string
	Each   string
}

// IsZero reports an On that names no place, as a node health hook's.
func (o On) IsZero() bool { return o == On{} }

// MarshalJSON writes "target", {"anyOf": …} or {"each": …}.
func (o On) MarshalJSON() ([]byte, error) {
	switch {
	case o.Target:
		return json.Marshal("target")
	case o.AnyOf != "":
		return json.Marshal(map[string]string{"anyOf": o.AnyOf})
	case o.Each != "":
		return json.Marshal(map[string]string{"each": o.Each})
	}
	return []byte("null"), nil
}

// UnmarshalJSON reads "target", {"anyOf": …} or {"each": …}.
func (o *On) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		if s != "target" {
			return fmt.Errorf("on: %q; it is \"target\", {\"anyOf\": …} or {\"each\": …}", s)
		}
		*o = On{Target: true}
		return nil
	}
	var m struct {
		AnyOf string `json:"anyOf"`
		Each  string `json:"each"`
	}
	if err := strict(data, &m); err != nil {
		return fmt.Errorf("on: %w", err)
	}
	if (m.AnyOf == "") == (m.Each == "") {
		return errors.New(`on: give one of anyOf and each`)
	}
	*o = On{AnyOf: m.AnyOf, Each: m.Each}
	return nil
}

// Disruptive is a gate's condition under which it passes only with --allow-disruption, and why.
type Disruptive struct {
	When   string `json:"when"`
	Reason string `json:"reason"`
}

// ExpectDegraded is the degradation a phase causes: health results When holds for don't pause
// the run, for at most For from the phase's start to the end of the node's settle.
type ExpectDegraded struct {
	When string   `json:"when"`
	For  Duration `json:"for"`
}

// Rule is a constraint or consistency rule: CEL that must hold, and the message (CEL giving a
// string) of a run it refuses.
type Rule struct {
	Name    string `json:"name"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// Flag is a run flag: --set <flavor>.<name>=<value>.
type Flag struct {
	Type    string `json:"type"` // "bool", "int" or "string"
	Default any    `json:"default"`
	Help    string `json:"help"`
}

// Status is what chalkctl status shows of the flavor: columns by name, each CEL over node, and
// the read hooks whose facts, of the display schema status.chalkos.dev/v1, are the flavor's
// section of a node's status. Hook takes the reader role; Admin, which adds what readers must not
// see, the admin role.
type Status struct {
	Hook    string   `json:"hook,omitempty"`
	Admin   string   `json:"admin,omitempty"`
	Columns []Column `json:"columns,omitempty"`
}

// Column is a column of chalkctl status: its name and its CEL over node.
type Column struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Duration is a duration written as Go's time.ParseDuration reads it, such as "2m".
type Duration time.Duration

// MarshalJSON writes the duration as time.Duration's String gives it.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// UnmarshalJSON reads a string time.ParseDuration reads.
func (d *Duration) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("a duration is a string such as \"2m\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Decode reads a descriptor, refusing another apiVersion and unknown fields.
func Decode(data []byte) (*Descriptor, error) {
	var head struct {
		APIVersion string `json:"apiVersion"`
	}
	// The first value alone, so a version is refused before what follows it.
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&head); err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	if head.APIVersion != APIVersion {
		return nil, fmt.Errorf("%s is of %s; this chalkos reads %s", File, head.APIVersion, APIVersion)
	}
	var d Descriptor
	if err := strict(data, &d); err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	if d.Flavor == "" {
		return nil, fmt.Errorf("%s names no flavor", File)
	}
	return &d, nil
}

// strict decodes one JSON value into v, refusing unknown fields and data after it.
func strict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("data after the JSON value")
	}
	return nil
}
