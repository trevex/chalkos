package simnode

import (
	"fmt"
	"strings"
	"time"
)

// Kind is what an event records.
type Kind string

const (
	// KindRequest is a request a node took, before it handles it.
	KindRequest Kind = "request"
	// KindHook is a hook call a node answered, or answered again from its recorded result.
	KindHook Kind = "hook"
	// The changes a node makes: an upgrade's pull and stage, the slot changes, a reboot, and
	// config applied, confirmed and rolled back.
	KindPull       Kind = "pull"
	KindStage      Kind = "stage"
	KindActivate   Kind = "activate"
	KindDeactivate Kind = "deactivate"
	// KindReboot is a node going down for a reboot. Its boot time later, KindBoot is the node up
	// on what boots next, KindFallback up on the image it ran instead of the activated one, and
	// KindHang a boot that never comes up.
	KindReboot   Kind = "reboot"
	KindBoot     Kind = "boot"
	KindFallback Kind = "fallback"
	KindHang     Kind = "hang"
	// KindCrash is an executor cut off by View.Crash; it has no node.
	KindCrash          Kind = "crash"
	KindApply          Kind = "apply"
	KindConfirm        Kind = "confirm"
	KindRollbackConfig Kind = "rollback-config"
)

// Event is one thing that happened on a node, at the bubble's virtual time.
type Event struct {
	At   time.Time
	Kind Kind
	Node string
	// Run is the run an event a simulator records is of, as a run's change of state.
	Run string
	// Fence is the generation of the fence a side effect came with, as the node accepted it: of a
	// change an executor made, or a write hook's call; zero for the others.
	Fence uint64
	// Executor is the executor whose View sent the request, or made the change or hook call, or
	// that crashed; it is empty for the cluster's own calls and for what a node does by itself,
	// such as a boot or a trial's rollback at its deadline.
	Executor string
	// Procedure is a request's method, as "Status".
	Procedure string
	// Hook is a hook call's hook; Staged whether the staged image's hook ran, Target the node the
	// call is for, Args its arguments as JSON, Attempt the caller's attempt. Replayed is set when
	// the node answered a write hook's recorded result again without running it.
	Hook, Target, Args string
	Staged, Replayed   bool
	Attempt            uint32
	// Result is a hook call's answer as the script gives it, "OK" or "RETRY 2s"; a replayed
	// call's is the recorded result, "OK".
	Result string
	// Detail qualifies a change: "on trial" for an apply, "at the trial's deadline" for a
	// rollback-config.
	Detail string
}

// String is the event as Events gives it: "reboot cp1", "apply cp1 on trial", "hook drain on cp1
// for w1: OK", "request cp1 Status", "crash alice", "run upgrade paused". It leaves out the
// executor of a change.
func (e Event) String() string {
	switch e.Kind {
	case KindCrash:
		return "crash " + e.Executor
	case KindRequest:
		return fmt.Sprintf("request %s %s", e.Node, e.Procedure)
	case KindHook:
		if e.Replayed {
			return fmt.Sprintf("hook %s on %s (replayed): %s", e.Hook, e.Node, e.Result)
		}
		return fmt.Sprintf("hook %s: %s", e.call(), e.Result)
	}
	words := []string{string(e.Kind)}
	for _, w := range []string{e.Node, e.Run, e.Detail} {
		if w != "" {
			words = append(words, w)
		}
	}
	return strings.Join(words, " ")
}

// call is a hook call as the trail names it: "quorum on cp2 (staged) for cp1 with {...}".
func (e Event) call() string {
	s := e.Hook + " on " + e.Node
	if e.Staged {
		s += " (staged)"
	}
	if e.Target != "" {
		s += " for " + e.Target
	}
	if e.Args != "" {
		s += " with " + e.Args
	}
	return s
}
