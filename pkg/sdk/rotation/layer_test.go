package rotation_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/sdk"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// fakeLayer runs the service-account key's rotation as a layer would: each node applies a phase
// it is delivered, side by side or in turn, and the rotation pauses after its refresh.
type fakeLayer struct {
	c      *rotationtest.Cluster
	inTurn bool
	// deliver, when set, runs in each delivery.
	deliver func(name string)
	// guard, when set, is the finish's guard.
	guard *rotation.Guard
	// deliverErr, when set, fails each delivery.
	deliverErr error

	mu       sync.Mutex
	applied  map[string]clustersecrets.Phase
	notReady map[string]bool
}

var beginKey = rotation.Request{Kind: clustersecrets.RotateServiceAccountKey, Begin: true}

func newFakeLayer(c *rotationtest.Cluster) *fakeLayer {
	return &fakeLayer{c: c, applied: map[string]clustersecrets.Phase{}, notReady: map[string]bool{}}
}

func (l *fakeLayer) Name() string { return "fake" }

func (l *fakeLayer) Kinds() []clustersecrets.RotationKind {
	return []clustersecrets.RotationKind{clustersecrets.RotateServiceAccountKey}
}

func (l *fakeLayer) CheckStart(context.Context, *rotation.Run) error { return nil }

func (l *fakeLayer) Converge(ctx context.Context, r *rotation.Run) ([]rotation.NodeWait, error) {
	phase := r.Rotation().Phase
	var names []string
	for _, n := range r.Nodes() {
		names = append(names, n.Name)
	}
	c := rotation.Convergence{
		What: "to apply the phase",
		Done: "%s applied the phase",
		Deliver: func(_ context.Context, name string) error {
			l.c.Record("deliver " + name)
			if l.deliver != nil {
				l.deliver(name)
			}
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.deliverErr != nil {
				return l.deliverErr
			}
			l.applied[name] = phase
			return nil
		},
		Check: func(_ context.Context, name string, _ *nodev1.StatusResponse) error {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.applied[name] != phase {
				return errors.New("has not applied it")
			}
			return nil
		},
	}
	if !l.inTurn {
		return r.Converge(ctx, names, c), nil
	}
	return r.ConvergeInTurn(ctx, names, c, func(_ context.Context, name string) *rotation.NodeWait {
		l.c.Record("ready " + name)
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.notReady[name] {
			return &rotation.NodeWait{Node: name, What: "etcd's members to be healthy", Err: errors.New("member x is a learner")}
		}
		return nil
	}), nil
}

func (l *fakeLayer) Complete(context.Context, *rotation.Run) error { return nil }

func (l *fakeLayer) PausesAfter(_ clustersecrets.RotationKind, phase clustersecrets.Phase) bool {
	return phase == clustersecrets.PhaseRefresh
}

func (l *fakeLayer) Paused(context.Context, *rotation.Run) ([]string, error) {
	return []string{"recreate the Secret s"}, nil
}

func (l *fakeLayer) FinishGuard(_ context.Context, _ *rotation.Run, now bool) (*rotation.Guard, error) {
	if l.guard == nil || now && l.guard.Overridable {
		return nil, nil
	}
	g := *l.guard
	return &g, nil
}

func (l *fakeLayer) Finished(clustersecrets.RotationKind) (string, string) {
	return "every node applied the finish", ""
}

// A rotation in turn sends at most one node its delivery per Step, the first that has not applied
// the phase, once it and every node before it are ready; the last node is looked at once more
// before the phase is applied, and a node that already applied it is sent nothing.
func TestConvergeInTurn(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c")
	l := newFakeLayer(c)
	l.inTurn = true
	d.Layers = []sdk.Layer{l}
	nodes := c.RotationNodes("a", "b", "c")
	var said []string
	sayInto(d, &said)
	if _, err := d.Step(t.Context(), store, nodes, beginKey); err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{
		{"ready a", "deliver a"},
		{"ready a", "ready b", "deliver b"},
		{"ready a", "ready b", "ready c", "deliver c"},
		{"ready a", "ready b", "ready c"},
	} {
		p, err := d.Step(t.Context(), store, nodes, beginKey)
		if err != nil {
			t.Fatal(err)
		}
		if events := c.TakeEvents(); !slices.Equal(events, want) {
			t.Errorf("step %d: events %v, want %v", i, events, want)
		}
		if last := i == 3; last != (p.Saved == rotation.TransitionApplied) || !last && (len(p.WaitingFor.Nodes) != 1 || p.WaitingFor.Nodes[0].What != fmt.Sprintf("%c to apply the phase", 'a'+i)) {
			t.Errorf("step %d: saved %q, waiting for %+v", i, p.Saved, p.WaitingFor.Nodes)
		}
	}
	for _, name := range []string{"a", "b", "c"} {
		if !slices.Contains(said, "  "+name+" applied the phase") {
			t.Errorf("said %q, want %s applied", said, name)
		}
	}
}

// A node that is not ready stops the rotation in turn before it: neither it nor a node after it
// is sent anything until it is.
func TestConvergeInTurnStopsAtANodeNotReady(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c")
	l := newFakeLayer(c)
	l.inTurn, l.notReady["b"] = true, true
	d.Layers = []sdk.Layer{l}
	nodes := c.RotationNodes("a", "b", "c")
	for range 3 {
		if _, err := d.Step(t.Context(), store, nodes, beginKey); err != nil {
			t.Fatal(err)
		}
	}
	c.TakeEvents()
	p, err := d.Step(t.Context(), store, nodes, beginKey)
	if err != nil {
		t.Fatal(err)
	}
	if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "b" || w[0].What != "etcd's members to be healthy" {
		t.Fatalf("waiting for %+v, want b's etcd", w)
	}
	if events := c.TakeEvents(); !slices.Equal(events, []string{"ready a", "ready b"}) {
		t.Errorf("events %v, want b's look alone after a", events)
	}
	l.mu.Lock()
	l.notReady["b"] = false
	l.mu.Unlock()
	if p := stepUntil(t, d, store, nodes, beginKey, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionApplied }); p.Rotation.Phase != clustersecrets.PhaseAccept {
		t.Errorf("applied %+v, want the accept", p.Rotation)
	}
}

// Converge brings at most a few nodes to a phase at a time, and as many as that side by side.
func TestConvergeBoundsTheNodesSideBySide(t *testing.T) {
	names := []string{"n0", "n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8", "n9"}
	c, store, d := newLab(t, names...)
	l := newFakeLayer(c)
	var active, peak atomic.Int32
	full := make(chan struct{})
	var once sync.Once
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	l.deliver = func(string) {
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		if n == 8 {
			once.Do(func() { close(full) })
		}
		// The first eight wait for each other, so the Step had them in flight together.
		select {
		case <-full:
		case <-ctx.Done():
		}
	}
	d.Layers = []sdk.Layer{l}
	nodes := c.RotationNodes(names...)
	if _, err := d.Step(ctx, store, nodes, beginKey); err != nil {
		t.Fatal(err)
	}
	p, err := d.Step(ctx, store, nodes, beginKey)
	if err != nil || p.Saved != rotation.TransitionApplied {
		t.Fatalf("%+v, %v; want the accept applied", p, err)
	}
	if got := peak.Load(); got != 8 {
		t.Errorf("%d nodes at a time, want 8", got)
	}
}

// A guard keeps the finish waiting until it passes, saving nothing; Now goes past an overridable
// one. A guard without Until requeues after GuardRequeue. The pause after the refresh names the
// layer's notes.
func TestStepWaitsForAGuard(t *testing.T) {
	c, store, d := newLab(t, "a")
	l := newFakeLayer(c)
	until := time.Now().Add(time.Hour)
	l.guard = &rotation.Guard{Reason: "tokens of the old key are renewed until then", Until: until, Overridable: true}
	d.Layers = []sdk.Layer{l}
	nodes := c.RotationNodes("a")
	p := stepUntil(t, d, store, nodes, beginKey, func(p rotation.Progress) bool { return p.WaitingFor.Proceed != nil })
	if g := p.WaitingFor.Proceed; g.Phase != clustersecrets.PhaseRefresh || g.Next != rotation.ProceedFinish || !slices.Equal(g.Notes, []string{"recreate the Secret s"}) {
		t.Fatalf("gate %+v, want the pause after the refresh with the layer's notes", g)
	}
	req := beginKey
	req.Proceed = rotation.ProceedFinish
	p, err := d.Step(t.Context(), store, nodes, req)
	if err != nil {
		t.Fatal(err)
	}
	if g := p.WaitingFor.Guard; g == nil || g.Kind != clustersecrets.RotateServiceAccountKey || !g.Until.Equal(until) || p.Saved != rotation.TransitionNone {
		t.Fatalf("guard %+v, saved %q", g, p.Saved)
	}
	if p.RequeueAfter <= 59*time.Minute || p.RequeueAfter > time.Hour {
		t.Errorf("requeue after %v, want until the guard passes", p.RequeueAfter)
	}
	l.guard = &rotation.Guard{Reason: "objects stay under the old key"}
	if p, err := d.Step(t.Context(), store, nodes, req); err != nil || p.WaitingFor.Guard == nil || p.RequeueAfter != rotation.GuardRequeue {
		t.Errorf("a guard without Until: %+v, %v; want a requeue after GuardRequeue", p, err)
	}
	l.guard.Overridable = true
	req.Now = true
	if p, err := d.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionFinish {
		t.Errorf("with Now: %+v, %v; want the finish saved", p, err)
	}
}

// In an applied phase, a node in turn that has not confirmed it is sent its delivery only once
// every node before it and it are ready, as before the phase was applied, and counts once it
// confirms only while it is ready too.
func TestConvergeInTurnInAnAppliedPhase(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c")
	l := newFakeLayer(c)
	l.inTurn = true
	d.Layers = []sdk.Layer{l}
	stepUntil(t, d, store, c.RotationNodes("a", "b"), beginKey, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionApplied })
	c.TakeEvents()
	p, err := d.Step(t.Context(), store, c.RotationNodes("a", "b", "c"), beginKey)
	if err != nil {
		t.Fatal(err)
	}
	if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "c" || p.Saved != rotation.TransitionNone {
		t.Fatalf("waiting for %+v, saved %q; want c", w, p.Saved)
	}
	if events, want := c.TakeEvents(), []string{"ready a", "ready b", "ready c", "deliver c"}; !slices.Equal(events, want) {
		t.Errorf("events %v, want %v", events, want)
	}
	// c applied it but is not ready yet, as a learner: it does not count until it is.
	l.mu.Lock()
	l.notReady["c"] = true
	l.mu.Unlock()
	if p, err = d.Step(t.Context(), store, c.RotationNodes("a", "b", "c"), beginKey); err != nil {
		t.Fatal(err)
	}
	if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "c" || p.Saved != rotation.TransitionNone {
		t.Fatalf("waiting for %+v, saved %q; want c not ready", w, p.Saved)
	}
	l.mu.Lock()
	l.notReady["c"] = false
	l.mu.Unlock()
	if p, err = d.Step(t.Context(), store, c.RotationNodes("a", "b", "c"), beginKey); err != nil || p.Saved != rotation.TransitionApplied {
		t.Fatalf("%+v, %v; want the phase recorded applied again once c is ready", p, err)
	}
}

// A delivery that ran out of time is not sent again on the next Step, as the node may still apply
// it; it waits for the node instead.
func TestConvergeKeepsADeliveryThatTimedOut(t *testing.T) {
	c, store, d := newLab(t, "a")
	l := newFakeLayer(c)
	l.deliverErr = fmt.Errorf("apply: %w", context.DeadlineExceeded)
	d.Layers = []sdk.Layer{l}
	nodes := c.RotationNodes("a")
	if _, err := d.Step(t.Context(), store, nodes, beginKey); err != nil {
		t.Fatal(err)
	}
	p, err := d.Step(t.Context(), store, nodes, beginKey)
	if err != nil || len(p.WaitingFor.Nodes) != 1 || !p.WaitingFor.Nodes[0].Failed {
		t.Fatalf("%+v, %v; want a's delivery failed", p, err)
	}
	l.mu.Lock()
	l.deliverErr = nil
	l.mu.Unlock()
	c.TakeEvents()
	p, err = d.Step(t.Context(), store, nodes, beginKey)
	if err != nil || len(p.WaitingFor.Nodes) != 1 || p.WaitingFor.Nodes[0].Failed {
		t.Fatalf("%+v, %v; want a waited for", p, err)
	}
	if events := c.TakeEvents(); len(events) != 0 {
		t.Errorf("the delivery that timed out was sent again: %v", events)
	}
}
