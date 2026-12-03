package engine

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// deliverUntil runs a delivery of config v2 to the names with the store, as far as until, on
// trial for a minute, and returns the record it left.
func (l *lab) deliverUntil(t *testing.T, store Store, until Until, names ...string) *Record {
	t.Helper()
	var out lines
	e := l.engineOf(&out)
	e.Store = store
	rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: names, Named: names, All: l.names(), Until: until, Try: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(ctx); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	got, _, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// resume plans req as a resume of rec on a new engine of the lab with the store, resumes it and
// runs it.
func (l *lab) resume(store Store, out *lines, rec *Record, req Request) (Taken, error) {
	e := l.engineOf(out)
	e.Store = store
	req.Resume = rec
	planned, err := e.Plan(context.Background(), req)
	if err != nil {
		return Taken{}, err
	}
	ctx, taken, err := e.Resume(context.Background(), planned)
	if err != nil {
		return taken, err
	}
	return taken, e.Run(ctx)
}

// A resume confirms a trial the run left open once the delivered gates pass, delivers nothing
// again, keeps the run's ID and records the resume under a new fence.
func TestResumeConfirmsAnOpenTrial(t *testing.T) {
	l := newLab(t, "n1")
	store := &MemoryStore{}
	rec := l.deliverUntil(t, store, UntilDeliver, "n1")
	if rec.State != Stopped || rec.Plan[0].Nodes["n1"].State != Trial || l.nodes["n1"].trial == nil {
		t.Fatalf("after until deliver: %+v, n1 %+v", rec, rec.Plan[0].Nodes["n1"])
	}
	var out lines
	taken, err := l.resume(store, &out, rec, Request{Kind: KindDeliver, Nodes: []string{"n1"}, Named: []string{"n1"}, All: l.names(), Until: UntilConfirm, Try: time.Minute})
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := l.nodes["n1"]; n.trial != nil || n.called("ConfirmConfig") != 1 || n.called("ApplyConfig") != 1 {
		t.Errorf("n1 got %v, trial %v\n%s", n.calls, n.trial, &out)
	}
	got, _, _ := store.Load(context.Background())
	if got.ID != rec.ID || got.Started != rec.Started || len(got.Resumes) != 1 || got.Resumes[0].Fence.Generation != taken.Fence.Generation || got.Fence.Generation != taken.Fence.Generation || got.State != Succeeded {
		t.Errorf("record after the resume %+v", got)
	}
	if got.Trail.Entries <= rec.Trail.Entries {
		t.Errorf("trail %+v, before the resume %+v", got.Trail, rec.Trail)
	}
}

// A trial the node rolled back by itself is recorded so, and the node gets its delivery again.
func TestResumeRedeliversATrialTheNodeRolledBack(t *testing.T) {
	l := newLab(t, "n1")
	store := &MemoryStore{}
	rec := l.deliverUntil(t, store, UntilDeliver, "n1")
	n := l.nodes["n1"]
	n.mu.Lock()
	n.config, n.trial = "v1", nil
	n.mu.Unlock()
	var out lines
	if _, err := l.resume(store, &out, rec, Request{Kind: KindDeliver, Nodes: []string{"n1"}, Named: []string{"n1"}, All: l.names(), Until: UntilConfirm, Try: time.Minute}); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n.called("ApplyConfig") != 2 || n.called("ConfirmConfig") != 1 || !out.has("n1: config v2 was rolled back by the node before the run confirmed it") {
		t.Errorf("n1 got %v:\n%s", n.calls, &out)
	}
}

// A resume of a delivery that left the first node's trial open confirms it, though the plan of
// several nodes refuses a trial other than the run's, and goes on to the next node.
func TestResumeContinuesADeliveryOfSeveralNodes(t *testing.T) {
	l := newLab(t, "n1", "n2")
	store := &MemoryStore{}
	rec := l.deliverUntil(t, store, UntilDeliver, "n1", "n2")
	var out lines
	if _, err := l.resume(store, &out, rec, Request{Kind: KindDeliver, Nodes: []string{"n1", "n2"}, Named: []string{"n1", "n2"}, All: l.names(), Until: UntilConfirm, Try: time.Minute}); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	for _, name := range []string{"n1", "n2"} {
		if n := l.nodes[name]; n.trial != nil || n.config != "v2" || n.called("ApplyConfig") != 1 || n.called("ConfirmConfig") != 1 {
			t.Errorf("%s got %v, trial %v", name, n.calls, n.trial)
		}
	}
}

// A resume keeps the run's pinned choices, which its hooks try first.
func TestResumeKeepsPinnedChoices(t *testing.T) {
	l := newLab(t, "cp1", "cp2", "w1")
	store := &MemoryStore{}
	rec, err := l.upgrade(l.engineOf(&lines{}), store, "w1")
	if err != nil {
		t.Fatal(err)
	}
	rec.Choices = []Choice{{Step: "upgrade/w1/afterReboot/uncordon", Node: "cp2"}}
	rec.State = Stopped
	l.mu.Lock()
	l.events = nil
	l.mu.Unlock()
	var out lines
	if _, err := l.resume(store, &out, rec, l.upgradeRequest(UntilReboot, "w1")); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if got := l.taken(); !slices.Contains(got, "uncordon w1 via cp2") {
		t.Errorf("hooks %q, want the uncordon through the pinned cp2", got)
	}
}

// A resume refuses inputs that differ from those the run recorded, before it sends anything.
func TestResumeRefusesChangedInputs(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2")
	store := &MemoryStore{}
	e := l.engineOf(&lines{})
	e.Store = store
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilStage, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Start(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	fences := l.nodes["w1"].called("Fence")
	req := l.upgradeRequest(UntilStage, "w1")
	req.Images = map[string]Image{"w1": testImage{"next", root(3)}}
	_, err = l.resume(store, &lines{}, rec, req)
	want := "w1 gets next " + strings.Repeat("03", 6) + " now, and run " + rec.ID + " recorded next " + strings.Repeat("02", 6) + "; rerun without --resume to plan afresh"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %s", err, want)
	}
	if l.nodes["w1"].called("Fence") != fences {
		t.Errorf("w1 got %v", l.nodes["w1"].calls)
	}
	// An upgrade of every node takes on a node the inventory added since.
	_, err = l.resume(store, &lines{}, rec, l.upgradeRequest(UntilStage, "w1", "w2"))
	if want := "the run now changes w2, which run " + rec.ID + " did not plan; rerun without --resume to plan afresh"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %s", err, want)
	}
}
