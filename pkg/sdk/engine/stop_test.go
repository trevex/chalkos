package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// A stop request lets the wave that runs end, released, and stops the run before the next; the
// record says Stopped, requested, with nothing left open.
func TestStopBetweenWaves(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2")
	stopper := NewStopper()
	images := map[string]Image{"w1": testImage{"next", root(2)}, "w2": testImage{"next", root(2)}}
	req := Request{Kind: KindUpgrade, Nodes: []string{"w1", "w2"}, All: l.names(), Images: images, Until: UntilReboot, MaxUnavailable: 1, Timeout: 5 * time.Second}
	// The first wave's release asks for the stop, as a Ctrl-C during it does.
	l.onUncordon = func() error {
		if !stopper.Stop() {
			t.Error("no run listens for the stop")
		}
		return nil
	}
	store := &MemoryStore{}
	_, err := l.run(WithStopper(context.Background(), stopper), l.engineOf(&lines{}), store, req)
	stopped, ok := errors.AsType[*StoppedError](err)
	if !ok || stopped.After != "w1" {
		t.Fatalf("err = %v, want a stop after w1", err)
	}
	if l.nodes["w2"].called("Upgrade") != 0 || l.nodes["w1"].called("Reboot") != 1 {
		t.Errorf("w1 %v, w2 %v", l.nodes["w1"].calls, l.nodes["w2"].calls)
	}
	got, _, _ := store.Load(context.Background())
	if got.State != Stopped || got.Reason != "requested" || len(got.Open) != 0 || stopped.ID != got.ID {
		t.Errorf("record %s %s, open %q", got.State, got.Reason, got.Open)
	}
	if stopper.Stop() {
		t.Error("a run still listens after it ended")
	}
}

// A run that stops at once, as at a second Ctrl-C, and one that fails, record what they left open
// on their nodes.
func TestOpenAfterAStopOrAFailure(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.gate = func(context.Context, Exec, string) error {
		cancel()
		return nil
	}
	store := &MemoryStore{}
	e := l.engineOf(&lines{})
	if _, err := l.run(ctx, e, store, l.upgradeRequest(UntilReboot, "w1")); err == nil {
		t.Fatal("the stopped run passed")
	}
	want := []string{"w1: staged next"}
	if rec, _, _ := store.Load(context.Background()); rec.State != Stopped || !slices.Equal(rec.Open, want) || !slices.Equal(e.Open(), want) {
		t.Errorf("record %s, open %q, engine %q", rec.State, rec.Open, e.Open())
	}

	l = newLab(t, "cp1", "w1")
	l.nodes["w1"].activateFails, l.nodes["w1"].loseBoot = true, true
	store = &MemoryStore{}
	if _, err := l.upgrade(l.engineOf(&lines{}), store, "w1"); err == nil {
		t.Fatal("the failed run passed")
	}
	if rec, _, _ := store.Load(context.Background()); rec.State != Failed || !slices.Equal(rec.Open, []string{"w1: drained"}) {
		t.Errorf("record %s, open %q", rec.State, rec.Open)
	}
}
