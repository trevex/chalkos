package sim

import (
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// A trigger's text reads back as it was written, into a typed selector.
func TestParseTrigger(t *testing.T) {
	for _, c := range []struct {
		text string
		want Trigger
	}{
		{"90s", Trigger{At: 90 * time.Second}},
		{"reboot db-1", Trigger{Event: &Selector{Kind: simnode.KindReboot, Node: "db-1"}}},
		{"reboot db-1#2 +10s", Trigger{Event: &Selector{Kind: simnode.KindReboot, Node: "db-1", Nth: 2}, Delay: 10 * time.Second}},
		{"boot", Trigger{Event: &Selector{Kind: simnode.KindBoot}}},
		{"hook drain on db-2", Trigger{Event: &Selector{Kind: simnode.KindHook, Hook: "drain", Node: "db-2"}}},
		{"hook quorum on db-1 for db-3: DENIED LAGGING", Trigger{Event: &Selector{Kind: simnode.KindHook, Hook: "quorum", Node: "db-1", Target: "db-3", Result: "DENIED LAGGING"}}},
		{"hook quorum: DENIED", Trigger{Event: &Selector{Kind: simnode.KindHook, Hook: "quorum", Result: "DENIED"}}},
		{"crash alice +10m", Trigger{Event: &Selector{Kind: simnode.KindCrash, Executor: "alice"}, Delay: 10 * time.Minute}},
		{"run upgrade paused", Trigger{Event: &Selector{Kind: KindRun, Run: "upgrade", RunEvent: "paused"}}},
		{"run upgrade wave 3", Trigger{Event: &Selector{Kind: KindRun, Run: "upgrade", RunEvent: "wave 3"}}},
		{"run d handed over node-1 +30s", Trigger{Event: &Selector{Kind: KindRun, Run: "d", RunEvent: "handed over node-1"}, Delay: 30 * time.Second}},
		{"down db-2", Trigger{Event: &Selector{Kind: KindDown, Node: "db-2"}}},
		{"resume first", Trigger{Event: &Selector{Kind: KindResume, Run: "first"}}},
	} {
		got, err := ParseTrigger(c.text)
		if err != nil {
			t.Errorf("%q: %v", c.text, err)
			continue
		}
		back, err := ParseTrigger(got.String())
		if err != nil || back.String() != got.String() || got.At != c.want.At || got.Delay != c.want.Delay || (got.Event == nil) != (c.want.Event == nil) || got.Event != nil && *got.Event != *c.want.Event {
			t.Errorf("%q reads as %#v (%s), want %#v", c.text, got.Event, got, c.want.Event)
		}
	}
	for _, c := range []struct{ text, want string }{
		{"-1s", "a negative time"},
		{"reboot db-1 db-2", "reboot takes one node"},
		{"reboot db-1 +soon", "the delay +soon is not a duration"},
		{"reboot db-1#0", "#n takes a number from 1"},
		{"rebooted db-1", `no event "rebooted"`},
		{"hook quorum: MAYBE", "is not OK, RETRY, DENIED, FAILED, HANG"},
		{"hook quorum at db-1", `"at" is not on or for`},
		{"hook quorum on", `"on" takes a node`},
		{"run upgrade", "run takes a run and what happened to it"},
		{"run upgrade wave x", "a wave is a number from 1"},
		{"run upgrade exploded", "not started, paused"},
		{"run d handed over", "not started, paused"},
		{"crash", "crash takes an executor"},
	} {
		if _, err := ParseTrigger(c.text); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %s", c.text, err, c.want)
		}
	}
}

// A selector matches a node's event by the fields it sets, a hook's result by its first words.
func TestSelectorMatches(t *testing.T) {
	call := simnode.Event{Kind: simnode.KindHook, Node: "db-1", Hook: "quorum", Target: "db-3", Result: "DENIED LAGGING db-3 is behind"}
	for _, c := range []struct {
		sel  string
		ev   simnode.Event
		want bool
	}{
		{"reboot db-1", simnode.Event{Kind: simnode.KindReboot, Node: "db-1"}, true},
		{"reboot db-1", simnode.Event{Kind: simnode.KindReboot, Node: "db-2"}, false},
		{"reboot", simnode.Event{Kind: simnode.KindReboot, Node: "db-2"}, true},
		{"boot db-1", simnode.Event{Kind: simnode.KindReboot, Node: "db-1"}, false},
		{"hook quorum", call, true},
		{"hook quorum: DENIED", call, true},
		{"hook quorum: DENIED LAGGING", call, true},
		{"hook quorum: DENIED STALE", call, false},
		{"hook quorum: OK", call, false},
		{"hook quorum on db-1 for db-3", call, true},
		{"hook quorum for db-2", call, false},
		{"hook drain", call, false},
		{"crash alice", simnode.Event{Kind: simnode.KindCrash, Executor: "alice"}, true},
		{"crash alice", simnode.Event{Kind: simnode.KindCrash, Executor: "bob"}, false},
		{"run upgrade paused", simnode.Event{Kind: KindRun}, false},
	} {
		tr, err := ParseTrigger(c.sel)
		if err != nil {
			t.Fatal(err)
		}
		if got := tr.Event.Matches(c.ev); got != c.want {
			t.Errorf("%q matches %q: %v, want %v", c.sel, c.ev, got, c.want)
		}
	}
}
