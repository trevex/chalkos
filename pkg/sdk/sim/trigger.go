package sim

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// Trigger is when something happens in a simulation: at a virtual time since the start, or a
// delay after an event that a Selector matches. Its text is "90s", "reboot db-1",
// "reboot db-1#2 +10s" or "hook drain on db-2: OK". The zero Trigger is the start.
type Trigger struct {
	// At is the virtual time since the start of a trigger without an event.
	At time.Duration
	// Event is the event the trigger waits for, nil for one at a time; Delay how long after it the
	// trigger fires.
	Event *Selector
	Delay time.Duration
}

// IsZero reports whether t is the start of the simulation, as an empty field gives it.
func (t Trigger) IsZero() bool { return t.Event == nil && t.At == 0 }

// String is the trigger's text, which ParseTrigger reads back.
func (t Trigger) String() string {
	if t.Event == nil {
		return t.At.String()
	}
	if t.Delay != 0 {
		return t.Event.String() + " +" + t.Delay.String()
	}
	return t.Event.String()
}

// ParseTrigger reads a trigger's text: a duration, or a selector with an optional "+<duration>".
func ParseTrigger(s string) (Trigger, error) {
	words := strings.Fields(s)
	if len(words) == 0 {
		return Trigger{}, nil
	}
	if len(words) == 1 {
		if d, err := time.ParseDuration(words[0]); err == nil {
			if d < 0 {
				return Trigger{}, fmt.Errorf("trigger %q: a negative time", s)
			}
			return Trigger{At: d}, nil
		}
	}
	var t Trigger
	if last := words[len(words)-1]; strings.HasPrefix(last, "+") {
		d, err := time.ParseDuration(last[1:])
		if err != nil || d < 0 {
			return Trigger{}, fmt.Errorf("trigger %q: the delay %s is not a duration", s, last)
		}
		t.Delay, words = d, words[:len(words)-1]
	}
	sel, err := parseSelector(words)
	if err != nil {
		return Trigger{}, fmt.Errorf("trigger %q: %w", s, err)
	}
	t.Event = &sel
	return t, nil
}

// UnmarshalText reads a trigger from a scenario file.
func (t *Trigger) UnmarshalText(b []byte) error {
	v, err := ParseTrigger(string(b))
	if err != nil {
		return err
	}
	*t = v
	return nil
}

// MarshalText writes the trigger as its text.
func (t Trigger) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

// The kinds of events a Selector selects that are not a simulated node's: a run's changes of
// state, waves and stages, and the faults a scenario injects.
const (
	// KindRun is "run R started" and the other states a run reaches, "run R wave K", "run R
	// stage S" and a disruption's "run R handed over N".
	KindRun simnode.Kind = "run"
	// KindDown and KindUp are a node a fault took down and brought up again.
	KindDown simnode.Kind = "down"
	KindUp   simnode.Kind = "up"
	// KindResume is a run resumed by another.
	KindResume simnode.Kind = "resume"
)

// nodeKinds are the kinds of events of one node: "<kind> [node]".
var nodeKinds = []simnode.Kind{
	simnode.KindPull, simnode.KindStage, simnode.KindActivate, simnode.KindDeactivate,
	simnode.KindReboot, simnode.KindBoot, simnode.KindFallback, simnode.KindHang,
	simnode.KindApply, simnode.KindConfirm, simnode.KindRollbackConfig, KindDown, KindUp,
}

// runEvents are what a "run R <event>" selector names after the run, besides wave and stage.
var runEvents = []string{"started", "paused", "resumed", "stopped", "failed", "succeeded", "fenced", "rolled-back"}

// results are the first words a hook's answer may have.
var results = []string{"OK", "RETRY", "DENIED", "FAILED", "HANG"}

// Selector selects events by their words, each field it sets matching the event's: "reboot db-1"
// is any reboot of db-1, "hook quorum: DENIED" any denied quorum call. Nth picks the nth event it
// matches, "reboot db-1#2"; 0 and 1 pick the first.
type Selector struct {
	Kind simnode.Kind
	// Node is the node of a node's event, or the node a hook runs on.
	Node string
	// Hook, Target and Result select hook calls: the hook, the node a call is for, and the first
	// words of its answer, "DENIED" or "DENIED LAGGING".
	Hook, Target, Result string
	// Executor is the executor of a crash.
	Executor string
	// Run is the run of a run's event or a resume; RunEvent what happened to the run: "paused",
	// "wave 2", "stage upgrade".
	Run, RunEvent string
	Nth           int
}

// String is the selector's text.
func (s Selector) String() string {
	words := []string{string(s.Kind)}
	switch s.Kind {
	case simnode.KindHook:
		words = append(words, s.Hook)
		if s.Node != "" {
			words = append(words, "on", s.Node)
		}
		if s.Target != "" {
			words = append(words, "for", s.Target)
		}
		if s.Result != "" {
			words[len(words)-1] += ":"
			words = append(words, s.Result)
		}
	case simnode.KindCrash:
		words = append(words, s.Executor)
	case KindRun:
		words = append(words, s.Run, s.RunEvent)
	case KindResume:
		words = append(words, s.Run)
	default:
		if s.Node != "" {
			words = append(words, s.Node)
		}
	}
	text := strings.Join(words, " ")
	if s.Nth > 1 {
		text += "#" + strconv.Itoa(s.Nth)
	}
	return text
}

// parseSelector reads a selector's words.
func parseSelector(words []string) (Selector, error) {
	var s Selector
	// #n ends the selector's last word.
	last := &words[len(words)-1]
	if word, n, ok := strings.Cut(*last, "#"); ok {
		nth, err := strconv.Atoi(n)
		if err != nil || nth < 1 || word == "" {
			return s, fmt.Errorf("%q: #n takes a number from 1", *last)
		}
		words = slices.Clone(words)
		words[len(words)-1], s.Nth = word, nth
	}
	s.Kind = simnode.Kind(words[0])
	args := words[1:]
	switch {
	case s.Kind == simnode.KindHook:
		return s, s.parseHook(args)
	case s.Kind == simnode.KindCrash:
		if len(args) != 1 {
			return s, fmt.Errorf("crash takes an executor")
		}
		s.Executor = args[0]
	case s.Kind == KindRun:
		if len(args) < 2 {
			return s, fmt.Errorf("run takes a run and what happened to it")
		}
		s.Run, s.RunEvent = args[0], strings.Join(args[1:], " ")
		switch ev := args[1:]; {
		case len(ev) == 1 && slices.Contains(runEvents, ev[0]):
		case len(ev) == 2 && ev[0] == "wave":
			if k, err := strconv.Atoi(ev[1]); err != nil || k < 1 {
				return s, fmt.Errorf("run %s wave %s: a wave is a number from 1", s.Run, ev[1])
			}
		case len(ev) == 2 && ev[0] == "stage":
		case len(ev) == 3 && ev[0] == "handed" && ev[1] == "over":
		default:
			return s, fmt.Errorf("run %s %s: not %s, wave K, stage S or handed over N", s.Run, s.RunEvent, strings.Join(runEvents, ", "))
		}
	case s.Kind == KindResume:
		if len(args) != 1 {
			return s, fmt.Errorf("resume takes a run")
		}
		s.Run = args[0]
	case slices.Contains(nodeKinds, s.Kind):
		if len(args) > 1 {
			return s, fmt.Errorf("%s takes one node", s.Kind)
		}
		if len(args) == 1 {
			s.Node = args[0]
		}
	default:
		return s, fmt.Errorf("no event %q", words[0])
	}
	return s, nil
}

// parseHook reads "H [on N] [for T]", whose last word may end in ":" before the answer's words.
func (s *Selector) parseHook(args []string) error {
	var call []string
	for i, w := range args {
		if before, ok := strings.CutSuffix(w, ":"); ok {
			call = append(call, before)
			s.Result = strings.Join(args[i+1:], " ")
			if s.Result == "" || !slices.Contains(results, strings.Fields(s.Result)[0]) {
				return fmt.Errorf("hook: the answer %q is not %s", s.Result, strings.Join(results, ", "))
			}
			break
		}
		call = append(call, w)
	}
	if len(call) == 0 || call[0] == "" {
		return fmt.Errorf("hook takes a hook")
	}
	s.Hook = call[0]
	for rest := call[1:]; len(rest) > 0; rest = rest[2:] {
		if len(rest) < 2 {
			return fmt.Errorf("hook %s: %q takes a node", s.Hook, rest[0])
		}
		switch rest[0] {
		case "on":
			s.Node = rest[1]
		case "for":
			s.Target = rest[1]
		default:
			return fmt.Errorf("hook %s: %q is not on or for", s.Hook, rest[0])
		}
	}
	return nil
}

// Matches reports whether e is an event s selects, regardless of Nth: a node's event, or one a
// simulation records of a run, a fault or a resume.
func (s Selector) Matches(e simnode.Event) bool {
	if e.Kind != s.Kind || s.Node != "" && e.Node != s.Node {
		return false
	}
	switch s.Kind {
	case KindRun:
		return e.Run == s.Run && e.Detail == s.RunEvent
	case KindResume:
		return e.Run == s.Run
	case simnode.KindHook:
		return e.Hook == s.Hook && (s.Target == "" || e.Target == s.Target) && wordsPrefix(e.Result, s.Result)
	case simnode.KindCrash:
		return e.Executor == s.Executor
	}
	return true
}

// wordsPrefix reports whether prefix's words begin text's.
func wordsPrefix(text, prefix string) bool {
	p, t := strings.Fields(prefix), strings.Fields(text)
	return len(p) <= len(t) && slices.Equal(p, t[:len(p)])
}
