package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// upgrade plans and runs an upgrade of the names to the image with the root hash 2…, until
// reboot, with the store, and returns the run's record and error.
func (l *lab) upgrade(e *Engine, store Store, names ...string) (*Record, error) {
	e.Store = store
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, names...))
	if err != nil {
		return nil, err
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		return rec, err
	}
	return rec, e.Run(ctx)
}

// An upgrade takes the coordinator first, alone, then the members side by side: each is staged,
// held, activated, rebooted, waited for and released, and the run says so.
func TestUpgradeTakesEachNodeThroughItsSteps(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2")
	var out lines
	rec, err := l.upgrade(l.engineOf(&out), &MemoryStore{}, "cp1", "w1", "w2")
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if got := rec.Plan[0].Waves; !equalWaves(got, [][]string{{"cp1"}, {"w1", "w2"}}) {
		t.Errorf("waves %q", got)
	}
	for name, n := range l.nodes {
		if n.called("Upgrade") != 1 || n.called("ActivateImage") != 1 || n.called("Reboot") != 1 || !slices.Equal(n.running, root(2)) {
			t.Errorf("%s got %v, runs %x", name, n.calls, n.running)
		}
		if got := rec.Plan[0].Nodes[name]; got.State != Done || got.Held {
			t.Errorf("%s ends %+v", name, got)
		}
	}
	got := l.taken()
	slices.Sort(got)
	if want := []string{"drain w1 via cp1", "drain w2 via cp1", "uncordon w1 via cp1", "uncordon w2 via cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
	for _, line := range []string{
		"w1: installing next, which it pulls from registry.lan/test@sha256:ab",
		"w1: installed next, staged as .staged-chalkos_2.efi",
		"w1: activated next, which boots next as chalkos_2+3.efi",
		"w1: rebooting into next",
		"w1: runs next, found healthy",
		"upgraded 3 nodes to next",
	} {
		if !out.has(line) {
			t.Errorf("no line %q in:\n%s", line, &out)
		}
	}
	if rec.State != Succeeded || rec.ID == "" || rec.Fence.Generation == 0 || rec.Trail.Entries == 0 {
		t.Errorf("record %+v", rec)
	}
}

// Each ensure step is skipped when the node reports it done: a node with the image staged is not
// sent it again, one that boots it next is not activated again, one that runs it is only
// released.
func TestUpgradeSkipsWhatIsObserved(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2", "w3")
	l.nodes["w1"].staged = root(2)
	l.nodes["w2"].staged, l.nodes["w2"].active = root(2), true
	l.nodes["w3"].running = root(2)
	var out lines
	if _, err := l.upgrade(l.engineOf(&out), &MemoryStore{}, "w1", "w2", "w3"); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	for name, want := range map[string][3]int{"w1": {0, 1, 1}, "w2": {0, 0, 1}, "w3": {0, 0, 0}} {
		n := l.nodes[name]
		if got := [3]int{n.called("Upgrade"), n.called("ActivateImage"), n.called("Reboot")}; got != want {
			t.Errorf("%s: upgrade, activate, reboot %v, want %v", name, got, want)
		}
	}
	if !out.has("w1: next is installed already") || !out.has("w2: next boots next already") {
		t.Errorf("lines:\n%s", &out)
	}
}

// Until stage and until activate leave the nodes there and say so.
func TestUpgradeUntil(t *testing.T) {
	for until, want := range map[Until][3]int{UntilStage: {1, 0, 0}, UntilActivate: {1, 1, 0}} {
		l := newLab(t, "cp1", "w1")
		var out lines
		e := l.engineOf(&out)
		rec, err := e.Plan(context.Background(), l.upgradeRequest(until, "w1"))
		if err != nil {
			t.Fatal(err)
		}
		ctx, _, err := e.Start(context.Background(), rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Run(ctx); err != nil {
			t.Fatalf("until %s: %v\n%s", until, err, &out)
		}
		n := l.nodes["w1"]
		if got := [3]int{n.called("Upgrade"), n.called("ActivateImage"), n.called("Reboot")}; got != want {
			t.Errorf("until %s: upgrade, activate, reboot %v, want %v", until, got, want)
		}
		if rec.State != Stopped || rec.Reason != "until" || len(l.taken()) != 0 {
			t.Errorf("until %s: record %s/%s, hooks %q", until, rec.State, rec.Reason, l.taken())
		}
	}
}

// failingStore fails the save once w1 is recorded staged, as a crash between the call and the
// save would.
type failingStore struct {
	MemoryStore
	failed bool
}

func (f *failingStore) Save(ctx context.Context, rec *Record, version string) (string, error) {
	if !f.failed && rec.Plan != nil && rec.Plan[0].Nodes["w1"].State == Staged {
		f.failed = true
		return "", errors.New("the disk is full")
	}
	return f.MemoryStore.Save(ctx, rec, version)
}

// A run that stopped between a call and its save resumes from what the node reports: the image it
// staged is not sent again.
func TestUpgradeResumesWithoutRepeatingACall(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	var out lines
	if _, err := l.upgrade(l.engineOf(&out), &failingStore{}, "w1"); err == nil || !strings.Contains(err.Error(), "the disk is full") {
		t.Fatalf("first run: %v", err)
	}
	if _, err := l.upgrade(l.engineOf(&out), &MemoryStore{}, "w1"); err != nil {
		t.Fatalf("second run: %v\n%s", err, &out)
	}
	if n := l.nodes["w1"]; n.called("Upgrade") != 1 || !slices.Equal(n.running, root(2)) {
		t.Errorf("w1 got %v", n.calls)
	}
}

// The first node refused for a newer fence ends the run: the other node of its batch is sent
// nothing more, and the record says Fenced.
func TestStaleFenceStopsTheBatch(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2")
	// w2's stage hangs until the run's context ends; w1's is refused for a newer fence.
	l.nodes["w2"].block = true
	e := l.engineOf(&lines{})
	store := &MemoryStore{}
	e.Store = store
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1", "w2"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	l.nodes["w1"].mu.Lock()
	l.nodes["w1"].stale = true
	l.nodes["w1"].mu.Unlock()
	err = e.Run(ctx)
	if !errors.Is(err, ErrFenced) {
		t.Fatalf("err = %v, want ErrFenced", err)
	}
	// The error is the node's alone, without the other node's call the fence cancelled: the
	// caller says that another run took over.
	if _, fenced := Fenced(err); !fenced || strings.Contains(err.Error(), ErrFenced.Error()) || strings.Contains(err.Error(), "canceled") {
		t.Errorf("err = %q, want the node's refusal alone", err)
	}
	if n := l.nodes["w2"]; n.called("ActivateImage") != 0 || n.called("Reboot") != 0 {
		t.Errorf("w2 got %v after the fence", n.calls)
	}
	if got, _, _ := store.Load(context.Background()); got.State != FencedOut {
		t.Errorf("record state %s", got.State)
	}
}

// A lapsed lease stops the run before its first side effect.
func TestLapsedLeaseStopsTheRun(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	e.Lease = lapsedLease{}
	if _, err := l.upgrade(e, &MemoryStore{}, "w1"); err == nil || !strings.Contains(err.Error(), "lapsed") {
		t.Fatalf("err = %v", err)
	}
	if got := l.nodes["w1"].changed(); len(got) != 0 {
		t.Errorf("w1 got %q", got)
	}
}

// A boot that settles unhealthy for the grace ends the wait with the node held.
func TestUnhealthyBootEndsTheWait(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].unhealthy = true
	rec, err := l.upgrade(l.engineOf(&lines{}), &MemoryStore{}, "w1")
	if err == nil || !strings.Contains(err.Error(), "w1: its boot of next settled and is not healthy: kubelet not running; it stays drained; run the command again to wait for it and release it") {
		t.Errorf("err = %v", err)
	}
	if got := rec.Plan[0].Nodes["w1"]; got.State != NodeFailed || !got.Held {
		t.Errorf("w1's record %+v", got)
	}
}

// A node that falls back stops the run with what it fell back to, and is recorded FellBack.
func TestFallBackStopsTheRun(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].fallBack = true
	rec, err := l.upgrade(l.engineOf(&lines{}), &MemoryStore{}, "w1")
	if err == nil || !strings.Contains(err.Error(), "w1: upgrade to") || !strings.Contains(err.Error(), "failed: rolled back to") {
		t.Errorf("err = %v", err)
	}
	if got := rec.Plan[0].Nodes["w1"]; got.State != FellBack {
		t.Errorf("w1's record %+v", got)
	}
	if l.nodes["w1"].called("Reboot") != 1 {
		t.Errorf("w1 got %v", l.nodes["w1"].calls)
	}
}

// A rollback reactivates the previous image on each node and reboots into it.
func TestRollback(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	for _, n := range l.nodes {
		n.previous = root(0)
	}
	var out lines
	e := l.engineOf(&out)
	rec, err := e.Plan(context.Background(), Request{Kind: KindRollback, All: l.names(), Until: UntilReboot, MaxUnavailable: 1, Timeout: 5 * time.Second})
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
	for name, n := range l.nodes {
		if n.called("RollbackImage") != 1 || n.called("Upgrade") != 0 || !slices.Equal(n.running, root(0)) {
			t.Errorf("%s got %v, runs %x", name, n.calls, n.running)
		}
	}
	if !out.has("rolled back 2 nodes to " + statusview.BootImageName(bootImage(root(0)))) {
		t.Errorf("lines:\n%s", &out)
	}
}

// A reboot holds the node, reboots it into the image it runs and releases it; NoHold does not
// hold it.
func TestReboot(t *testing.T) {
	for _, noHold := range []bool{false, true} {
		l := newLab(t, "cp1", "w1")
		var out lines
		e := l.engineOf(&out)
		rec, err := e.Plan(context.Background(), Request{Kind: KindReboot, Nodes: []string{"w1"}, All: l.names(), Until: UntilReboot, NoHold: noHold, Timeout: 5 * time.Second})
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
		if n := l.nodes["w1"]; n.called("Reboot") != 1 || n.boot != 1 {
			t.Errorf("w1 got %v", n.calls)
		}
		if got, want := len(l.taken()), map[bool]int{false: 2, true: 0}[noHold]; got != want {
			t.Errorf("no hold %v: hooks %q", noHold, l.taken())
		}
		if !out.has("w1: rebooting into " + statusview.BootImageName(bootImage(root(1)))) {
			t.Errorf("lines:\n%s", &out)
		}
	}
}

// deliver plans and runs the delivery of config v2 to the names, and returns the run's record and
// error.
func (l *lab) deliver(out *lines, req Request) (*Record, error) {
	e := l.engineOf(out)
	req.Kind, req.All = KindDeliver, l.names()
	rec, err := e.Plan(context.Background(), req)
	if err != nil {
		return nil, err
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		return rec, err
	}
	return rec, e.Run(ctx)
}

// A delivery on trial waits for the delivered gates and is confirmed over a new connection; a node
// that runs the config already is skipped.
func TestDeliveryOnTrial(t *testing.T) {
	l := newLab(t, "n1", "n2")
	l.nodes["n2"].config = "v2"
	var out lines
	rec, err := l.deliver(&out, Request{Nodes: []string{"n1", "n2"}, Until: UntilConfirm, Try: time.Minute})
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := l.nodes["n1"]; n.called("ApplyConfig") != 1 || n.called("ConfirmConfig") != 1 || n.trial != nil || n.config != "v2" {
		t.Errorf("n1 got %v", n.calls)
	}
	if n := l.nodes["n2"]; n.called("ApplyConfig") != 0 {
		t.Errorf("n2 got %v", n.calls)
	}
	for _, line := range []string{
		"n2 runs config v2 already",
		"n1: waiting for test to serve with the config",
		"n1: waiting for a new connection and the node's health to confirm config v2",
		"n1 keeps config v2: the trial is confirmed",
	} {
		if !out.has(line) {
			t.Errorf("no line %q in:\n%s", line, &out)
		}
	}
	if got := rec.Plan[0].Nodes["n1"]; got.State != Done || got.Trial == nil || got.Trial.Version != "v2" || got.Trial.Previous != "v1" {
		t.Errorf("n1's record %+v", got)
	}
	if rec.State != Succeeded {
		t.Errorf("run %s", rec.State)
	}
}

// An ordered delivery holds each coordinator and gives it the config on trial, then the other
// nodes for good.
func TestOrderedDeliveryHoldsTheCoordinator(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	var named []string
	l.constraints = []Constraint{changeConstraint{named: &named}}
	var out lines
	if _, err := l.deliver(&out, Request{Nodes: []string{"w1", "cp1"}, Until: UntilConfirm}); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if got, want := l.taken(), []string{"hold-delivery cp1", "delivered cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
	if n := l.nodes["cp1"]; n.called("ConfirmConfig") != 1 || n.config != "v2" {
		t.Errorf("cp1 got %v", n.calls)
	}
	if n := l.nodes["w1"]; n.called("ApplyConfig") != 1 || n.called("ConfirmConfig") != 0 || n.trial != nil {
		t.Errorf("w1 got %v", n.calls)
	}
	if !out.has("w1 runs config v2") {
		t.Errorf("lines:\n%s", &out)
	}
}

// Until deliver leaves the first node's trial open, names the commands that end it and stops.
func TestUntilDeliverLeavesTheTrialOpen(t *testing.T) {
	l := newLab(t, "n1", "n2")
	var out lines
	rec, err := l.deliver(&out, Request{Nodes: []string{"n1", "n2"}, Until: UntilDeliver})
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := l.nodes["n1"]; n.trial == nil || n.called("ConfirmConfig") != 0 {
		t.Errorf("n1 got %v", n.calls)
	}
	if got := l.nodes["n2"].changed(); len(got) != 0 {
		t.Errorf("n2 got %q", got)
	}
	if !out.has(EndTrialHint("n1")) || rec.State != Stopped || rec.Reason != "until" {
		t.Errorf("run %s/%s, lines:\n%s", rec.State, rec.Reason, &out)
	}
}

// A trial its delivered gates do not pass within its deadline is rolled back at once, which ends the
// run RolledBack with the node Pending, as before the delivery.
func TestUnservedTrialRollsBack(t *testing.T) {
	l := newLab(t, "n1")
	l.undelivered = true
	var out lines
	rec, err := l.deliver(&out, Request{Nodes: []string{"n1"}, Until: UntilConfirm, Try: time.Second})
	if err == nil || !strings.Contains(err.Error(), "config v2 was not confirmed within its trial: it does not serve with the config") {
		t.Fatalf("err = %v\n%s", err, &out)
	}
	if n := l.nodes["n1"]; n.called("RollbackConfig") != 1 || n.called("ConfirmConfig") != 0 || n.config != "v1" {
		t.Errorf("n1 got %v, runs %s", n.calls, n.config)
	}
	if !out.has("n1 runs config v1 again: config v2 was rolled back") || rec.State != RolledBack || rec.Unfinished() || rec.Plan[0].Nodes["n1"].State != Pending {
		t.Errorf("run %s, n1 %+v, lines:\n%s", rec.State, rec.Plan[0].Nodes["n1"], &out)
	}
}

// A node stays held in the words of the flavor that holds it, or by its flavor when it gives none.
func TestHeldNote(t *testing.T) {
	for _, tc := range []struct {
		n    *node
		want string
	}{
		{&node{policy: testPolicy{}, role: flavor.Role{Member: true, Held: "cordoned"}}, "it stays cordoned"},
		{&node{policy: testPolicy{}, role: flavor.Role{Member: true}}, "it stays held by its flavor"},
		{&node{role: flavor.Role{Held: "cordoned"}}, "it stays held by its flavor"},
	} {
		if got := tc.n.heldNote(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.n.role, got, tc.want)
		}
	}
}

// otherPolicy is the policy of another flavor, without hooks.
type otherPolicy struct{}

func (otherPolicy) Flavor() string             { return "other" }
func (otherPolicy) Phase(Phase) PhaseSpec      { return PhaseSpec{} }
func (otherPolicy) Constraints() []Constraint  { return nil }
func (otherPolicy) NoCoordinator(string) error { return nil }

// A delivery goes first to the coordinators of a flavor it orders, not to those of another
// flavor, which go with the other nodes.
func TestDeliveryOrdersByTheOrderedFlavor(t *testing.T) {
	e := &Engine{req: Request{Kind: KindDeliver}, ordered: map[string]bool{"test": true}, nodes: map[string]*node{
		"a":  {name: "a", flavor: "test", policy: testPolicy{}, role: flavor.Role{Member: true}},
		"b":  {name: "b", flavor: "test", policy: testPolicy{}, role: flavor.Role{Coordinator: true}},
		"c0": {name: "c0", flavor: "other", policy: otherPolicy{}, role: flavor.Role{Coordinator: true}},
	}}
	if got, want := e.Order(), []string{"b", "a", "c0"}; !slices.Equal(got, want) {
		t.Errorf("order %q, want %q", got, want)
	}
}

// run plans the request and runs it from ctx, with the store, and returns the run's record and
// error.
func (l *lab) run(ctx context.Context, e *Engine, store Store, req Request) (*Record, error) {
	e.Store = store
	rec, err := e.Plan(context.Background(), req)
	if err != nil {
		return nil, err
	}
	ctx, _, err = e.Start(ctx, rec)
	if err != nil {
		return rec, err
	}
	return rec, e.Run(ctx)
}

// A stop during the wait for a held node's health still releases it, as a completion step, and
// the record says the run stopped as requested.
func TestStopStillReleases(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.ready = func(context.Context, Exec, string) error {
		cancel()
		return errors.New("it does not serve yet")
	}
	store := &MemoryStore{}
	var out lines
	_, err := l.run(ctx, l.engineOf(&out), store, l.upgradeRequest(UntilReboot, "w1"))
	if err == nil || strings.Contains(err.Error(), "it stays drained") {
		t.Errorf("err = %v", err)
	}
	if got, want := l.taken(), []string{"drain w1 via cp1", "uncordon w1 via cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
	rec, _, _ := store.Load(context.Background())
	if rec.State != Stopped || rec.Reason != "requested" || rec.Plan[0].Nodes["w1"].Held {
		t.Errorf("record %s/%s, w1 %+v", rec.State, rec.Reason, rec.Plan[0].Nodes["w1"])
	}
}

// staleCall makes a call to node that the node refuses for a newer fence, as one another executor
// raised.
func staleCall(ctx context.Context, x Exec, node string) error {
	return x.Call(ctx, node, func(*client.Conn) error {
		detail, _ := client.NewReasonDetail(reason.StaleFence, map[string]string{"fence": "lab/2", "accepted": "lab/9"})
		return connect.NewError(connect.CodeFailedPrecondition, "fence lab/2 is older than lab/9").WithDetail(detail)
	})
}

// A node refused for a newer fence while another node of its batch is held ends the run without
// releasing the held node: the newer executor owns it.
func TestStaleFenceSkipsTheRelease(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2")
	// w1 waits for a boot that never comes; w2's ready gate is refused once w1 rebooted.
	l.nodes["w1"].noBoot = true
	l.ready = func(ctx context.Context, x Exec, node string) error {
		if node != "w2" {
			return nil
		}
		if l.nodes["w1"].called("Reboot") == 0 {
			return errors.New("w1 did not reboot yet")
		}
		return staleCall(ctx, x, node)
	}
	store := &MemoryStore{}
	_, err := l.run(context.Background(), l.engineOf(&lines{}), store, l.upgradeRequest(UntilReboot, "w1", "w2"))
	if !errors.Is(err, ErrFenced) {
		t.Fatalf("err = %v, want ErrFenced", err)
	}
	for _, h := range l.taken() {
		if strings.HasPrefix(h, "uncordon") {
			t.Errorf("released after the fence: %q", l.taken())
		}
	}
	rec, _, _ := store.Load(context.Background())
	if rec.State != FencedOut || rec.Reason != "lab/9" || !rec.Plan[0].Nodes["w1"].Held {
		t.Errorf("record %s/%s, w1 %+v", rec.State, rec.Reason, rec.Plan[0].Nodes["w1"])
	}
}

// switchLease lapses once lapsed is set.
type switchLease struct{ lapsed atomic.Bool }

func (l *switchLease) Check(time.Time) error {
	if l.lapsed.Load() {
		return errors.New("it lapsed")
	}
	return nil
}

// A lease that lapses while a hold's gates wait stops the hold before its actions.
func TestLeaseLapsesDuringAGate(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	lease := &switchLease{}
	l.gate = func(context.Context, Exec, string) error {
		lease.lapsed.Store(true)
		return nil
	}
	e := l.engineOf(&lines{})
	e.Lease = lease
	if _, err := l.run(context.Background(), e, &MemoryStore{}, l.upgradeRequest(UntilReboot, "w1")); err == nil || !strings.Contains(err.Error(), "the run's lease: it lapsed") {
		t.Fatalf("err = %v", err)
	}
	if got := l.taken(); len(got) != 0 {
		t.Errorf("hooks %q after the lease lapsed", got)
	}
	if n := l.nodes["w1"]; n.called("ActivateImage") != 0 || n.called("Reboot") != 0 {
		t.Errorf("w1 got %v", n.calls)
	}
}

// A reboot waits for a boot other than the one the node runs when the run starts, which may not
// be the one the plan read.
func TestRebootObservesUnderTheHold(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	store := &MemoryStore{}
	e.Store = store
	rec, err := e.Plan(context.Background(), Request{Kind: KindReboot, Nodes: []string{"w1"}, All: l.names(), Until: UntilReboot, Timeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	// The node reboots between the plan and the run; the run's own reboot never boots.
	w1 := l.nodes["w1"]
	w1.mu.Lock()
	w1.boot, w1.noBoot = 1, true
	w1.mu.Unlock()
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(ctx); err == nil || !strings.Contains(err.Error(), "it did not reboot yet") {
		t.Errorf("err = %v", err)
	}
	saved, _, _ := store.Load(context.Background())
	if r := saved.Plan[0].Nodes["w1"]; r.Expect == nil || r.Expect.NotBootID != "1" || r.Step != "ensure-booted" {
		t.Errorf("w1's record %+v", r)
	}
}

// A delivered gate runs only for the nodes its When selects, by the role the node has also in a
// delivery that reads no roles to order it.
func TestDeliveredGateByRole(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.servesWhen = func(r flavor.Role) bool { return r.Coordinator }
	var out lines
	if _, err := l.deliver(&out, Request{Nodes: []string{"cp1", "w1"}, Until: UntilConfirm, Try: time.Minute}); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if got, want := l.taken(), []string{"delivered cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
	for name, n := range l.nodes {
		if n.called("ConfirmConfig") != 1 {
			t.Errorf("%s got %v", name, n.calls)
		}
	}
}

// ConfirmTrial of an engine that planned nothing reads the node's role for its delivered gates.
func TestConfirmTrialWithoutAPlan(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.servesWhen = func(r flavor.Role) bool { return r.Coordinator }
	for _, n := range l.nodes {
		n.trial = &nodev1.ConfigTrial{Version: "v2", PreviousVersion: "v1"}
	}
	e := l.engineOf(&lines{})
	ctx := client.WithFence(context.Background(), client.Fence{Cluster: "lab", Generation: 1, Executor: "test"})
	for _, name := range l.names() {
		if err := e.ConfirmTrial(ctx, name, "v2", "v1", time.Now().Add(time.Minute), false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if got, want := l.taken(), []string{"delivered cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
}

// once fails its first call and passes the others.
func once() func(context.Context, Exec, string) error {
	var called atomic.Bool
	return func(context.Context, Exec, string) error {
		if called.Swap(true) {
			return nil
		}
		return errors.New("not yet")
	}
}

// A run without a timeout, and a phase without one, wait and retry rather than look once.
func TestZeroTimeoutsRetry(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.gate, l.ready = once(), once()
	req := l.upgradeRequest(UntilReboot, "w1")
	req.Timeout = 0
	var out lines
	if _, err := l.run(context.Background(), l.engineOf(&out), &MemoryStore{}, req); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
}

// failingTrail fails every append to the trail.
type failingTrail struct{ MemoryStore }

func (*failingTrail) Trail(context.Context, TrailEntry) error { return errors.New("the disk is full") }

// A trail that cannot be written warns once, and the run goes on.
func TestFailingTrailWarnsOnce(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	var out lines
	if _, err := l.run(context.Background(), l.engineOf(&out), &failingTrail{}, l.upgradeRequest(UntilReboot, "w1")); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	warned := 0
	for _, line := range out.all {
		if line == "the run's trail: the disk is full" {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("warned %d times:\n%s", warned, &out)
	}
}

// Start checks the run's lease before it takes a token, and Take checks it again before it raises
// the nodes: a lapsed lease raises none.
func TestStartChecksTheLease(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	e.Lease = lapsedLease{}
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Start(context.Background(), rec); err == nil || err.Error() != "the run's lease: it lapsed at 10:52:02" {
		t.Errorf("Start: %v", err)
	}
	_, _, err = Take(context.Background(), &MemoryStore{}, l, TakeRequest{Executor: "test", Read: l.names(), Raise: l.names(), Lease: lapsedLease{}})
	if err == nil || err.Error() != "the run's lease: it lapsed at 10:52:02" {
		t.Errorf("Take: %v", err)
	}
	for name, n := range l.nodes {
		if n.called("Fence") != 0 {
			t.Errorf("%s was raised under a lapsed lease", name)
		}
	}
}

// blockingStore's saves wait until their context ends, as a remote store that does not answer,
// and count the saves that got a live context with a deadline.
type blockingStore struct {
	MemoryStore
	bounded int
}

func (s *blockingStore) Save(ctx context.Context, _ *Record, _ string) (string, error) {
	if _, ok := ctx.Deadline(); ok && ctx.Err() == nil {
		s.bounded++
	}
	<-ctx.Done()
	return "", ctx.Err()
}

// The saves after a run stopped, of a node's failure and of how the run ended, give up after a
// while on a store that does not answer.
func TestSavesAfterAStopAreBounded(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		var out lines
		store := &blockingStore{}
		e := &Engine{Store: store, Warn: out.say, req: Request{Kind: KindUpgrade}}
		n := &node{name: "w1"}
		e.rec = &Record{Plan: []Stage{{Nodes: map[string]*NodeRecord{"w1": {}}}}}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		e.markFailed(ctx, n, errors.New("w1: stopped"))
		if err := e.fail(ctx, errors.New("w1: stopped")); err == nil || !strings.Contains(err.Error(), "save the run record") {
			t.Errorf("fail: %v", err)
		}
		if !strings.Contains(out.String(), "w1: save the run record") {
			t.Errorf("lines:\n%s", &out)
		}
		if store.bounded != 2 {
			t.Errorf("%d of 2 saves got a live context with a deadline", store.bounded)
		}
	})
}

// staleError is a node's refusal for a newer fence.
func staleError() error {
	detail, _ := client.NewReasonDetail(reason.StaleFence, map[string]string{"fence": "lab/2", "accepted": "lab/9"})
	return connect.NewError(connect.CodeFailedPrecondition, "fence lab/2 is older than lab/9").WithDetail(detail)
}

// A newer fence found after a stop still ends the completion steps, which the stop alone lets
// run: those under way and those to come.
func TestFenceAfterAStopEndsTheCompletion(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	ctx, e.cancel = context.WithCancelCause(ctx)
	e.cancel(context.Canceled)
	done, cancel, err := e.completing(ctx)
	if err != nil {
		t.Fatalf("completing after a stop: %v", err)
	}
	defer cancel()
	if err := e.call(ctx, "w1", func(*client.Conn) error { return staleError() }); err == nil {
		t.Fatal("the stale call passed")
	}
	select {
	case <-done.Done():
	case <-time.After(time.Minute):
		t.Fatal("the fence did not end the completion step under way")
	}
	if cause := context.Cause(done); !errors.Is(cause, ErrFenced) {
		t.Errorf("the completion step under way ended for %v", cause)
	}
	if _, _, err := e.completing(ctx); !errors.Is(err, ErrFenced) {
		t.Errorf("a completion step after the fence: %v", err)
	}
}

// leaseStore lapses the lease while a save waits, once armed.
type leaseStore struct {
	MemoryStore
	lease *switchLease
	armed bool
}

func (s *leaseStore) Save(ctx context.Context, rec *Record, version string) (string, error) {
	if s.armed {
		s.lease.lapsed.Store(true)
	}
	return s.MemoryStore.Save(ctx, rec, version)
}

// A lease that lapses while dispatch saves its record stops the side effect.
func TestDispatchChecksTheLeaseAfterTheSave(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	lease := &switchLease{}
	store := &leaseStore{lease: lease}
	e.Lease, e.Store = lease, store
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	store.armed = true
	if err := e.dispatch(ctx, e.nodes["w1"], Rebooting, "ensure-rebooted", nil); err == nil || err.Error() != "the run's lease: it lapsed" {
		t.Errorf("dispatch: %v", err)
	}
}

// Each hands its callback a node only while the run's lease holds, once the run started; a plan
// reads the nodes without one.
func TestEachChecksTheLease(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	lease := &switchLease{}
	lease.lapsed.Store(true)
	e.Lease = lease
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	read := func(context.Context, *client.Conn) (any, error) {
		called++
		return nil, nil
	}
	x := e.constraintExec(testPolicy{l})
	if got := x.Each(context.Background(), []string{"w1"}, read); called != 1 || got[0].Err != nil {
		t.Errorf("before the run: called %d, %+v", called, got)
	}
	lease.lapsed.Store(false)
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	lease.lapsed.Store(true)
	called = 0
	if got := x.Each(ctx, []string{"w1"}, read); called != 0 || len(got) != 1 || got[0].Err == nil || got[0].Err.Error() != "the run's lease: it lapsed" {
		t.Errorf("after the lease lapsed: called %d, %+v", called, got)
	}
}

// A node the plan found running the config is skipped only when it still runs it once the run
// reaches it.
func TestDeliverySkipReadsTheConfigAgain(t *testing.T) {
	l := newLab(t, "n1", "n2")
	l.nodes["n2"].config = "v2"
	var out lines
	e := l.engineOf(&out)
	rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"n1", "n2"}, All: l.names(), Until: UntilConfirm, Try: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	n2 := l.nodes["n2"]
	n2.mu.Lock()
	n2.config = "v1"
	n2.mu.Unlock()
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(ctx); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n2.called("ApplyConfig") != 1 || out.has("n2 runs config v2 already") {
		t.Errorf("n2 got %v; lines:\n%s", n2.calls, &out)
	}
}

// A delivery's or a confirmation's refusal for a newer fence ends the run as a call's does.
func TestStaleDeliveryFencesTheRun(t *testing.T) {
	for _, procedure := range []string{"ApplyConfig", "ConfirmConfig"} {
		l := newLab(t, "n1")
		stale := func() {
			l.nodes["n1"].mu.Lock()
			l.nodes["n1"].stale = true
			l.nodes["n1"].mu.Unlock()
		}
		if procedure == "ConfirmConfig" {
			l.onDelivered = func(string) { stale() }
		}
		e := l.engineOf(&lines{})
		rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"n1"}, All: l.names(), Until: UntilConfirm, Try: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		ctx, _, err := e.Start(context.Background(), rec)
		if err != nil {
			t.Fatal(err)
		}
		if procedure == "ApplyConfig" {
			stale()
		}
		err = e.Run(ctx)
		if !errors.Is(err, ErrFenced) || !e.isFenced() {
			t.Errorf("%s: err = %v, fenced %v", procedure, err, e.isFenced())
		}
		if l.nodes["n1"].called(procedure) != 1 || rec.State != FencedOut {
			t.Errorf("%s: n1 got %v, run %s", procedure, l.nodes["n1"].calls, rec.State)
		}
	}
}

// dispatchLog notes each dispatch a store saves and each call that changes a node, in order.
type dispatchLog struct {
	MemoryStore
	mu   sync.Mutex
	last map[string]time.Time
	log  []string
}

func (d *dispatchLog) note(line string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.log = append(d.log, line)
}

func (d *dispatchLog) Save(ctx context.Context, rec *Record, version string) (string, error) {
	d.mu.Lock()
	if d.last == nil {
		d.last = map[string]time.Time{}
	}
	if len(rec.Plan) == 0 {
		d.mu.Unlock()
		return d.MemoryStore.Save(ctx, rec, version)
	}
	for name, r := range rec.Plan[0].Nodes {
		if !r.Dispatched.Equal(d.last[name]) {
			d.last[name] = r.Dispatched
			d.log = append(d.log, "dispatch "+name+" "+r.Step)
		}
	}
	d.mu.Unlock()
	return d.MemoryStore.Save(ctx, rec, version)
}

func (d *dispatchLog) lines() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.log)
}

// Each send of a trial's confirmation or rollback is recorded before it goes out, as what it is.
func TestTrialSendsAreRecordedFirst(t *testing.T) {
	l := newLab(t, "n1")
	l.nodes["n1"].unconfirmed = 1
	store := &dispatchLog{}
	l.nodes["n1"].onChange = func(p string) { store.note("call " + p) }
	if _, err := l.run(context.Background(), l.engineOf(&lines{}), store, Request{Kind: KindDeliver, Nodes: []string{"n1"}, All: l.names(), Until: UntilConfirm, Try: time.Minute}); err != nil {
		t.Fatal(err)
	}
	want := []string{"call Fence", "dispatch n1 ensure-delivered", "call ApplyConfig", "dispatch n1 ensure-confirmed", "call ConfirmConfig", "dispatch n1 ensure-confirmed", "call ConfirmConfig"}
	if got := store.lines(); !slices.Equal(got, want) {
		t.Errorf("confirmed:\n%q, want\n%q", got, want)
	}

	l = newLab(t, "n1")
	l.undelivered = true
	store = &dispatchLog{}
	l.nodes["n1"].onChange = func(p string) { store.note("call " + p) }
	if _, err := l.run(context.Background(), l.engineOf(&lines{}), store, Request{Kind: KindDeliver, Nodes: []string{"n1"}, All: l.names(), Until: UntilConfirm, Try: time.Second}); err == nil {
		t.Fatal("an unserved trial passed")
	}
	want = []string{"call Fence", "dispatch n1 ensure-delivered", "call ApplyConfig", "dispatch n1 rollback-trial", "call RollbackConfig"}
	if got := store.lines(); !slices.Equal(got, want) {
		t.Errorf("rolled back:\n%q, want\n%q", got, want)
	}
}

// An upgrade's images are told apart by name: two images of one name are refused.
func TestPlanRefusesTwoImagesOfOneName(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2")
	req := l.upgradeRequest(UntilReboot, "w1", "w2")
	req.Images["w2"] = testImage{name: "next", root: root(3)}
	if _, err := l.engineOf(&lines{}).Plan(context.Background(), req); err == nil || err.Error() != "w1 and w2 get different images called next; an upgrade tells its images apart by their names" {
		t.Errorf("err = %v", err)
	}
}

// An upgrade that names no Until reboots its nodes, which it plans for.
func TestUpgradeUntilOmittedReboots(t *testing.T) {
	l := newLab(t, "w1")
	if _, err := l.engineOf(&lines{}).Plan(context.Background(), l.upgradeRequest("", "w1")); err == nil || err.Error() != "w1 is drained through a coordinator, but the cluster has none" {
		t.Errorf("planned a reboot without a coordinator: %v", err)
	}
	l = newLab(t, "cp1", "w1")
	rec, err := l.run(context.Background(), l.engineOf(&lines{}), &MemoryStore{}, l.upgradeRequest("", "w1"))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Inputs.Until != UntilReboot || l.nodes["w1"].called("Reboot") != 1 {
		t.Errorf("until %q, w1 got %v", rec.Inputs.Until, l.nodes["w1"].calls)
	}
}

// imageConstraint refuses every upgrade's images with refuse.
type imageConstraint struct {
	changeConstraint
	refuse error
}

func (c imageConstraint) CheckImages(context.Context, Exec, map[string][]byte) error {
	return c.refuse
}

// Plan has the constraints check an upgrade's images, unless it recovers its nodes.
func TestPlanChecksTheImages(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	refused := errors.New("w1's kubelet would be newer than the API server")
	l.constraints = []Constraint{imageConstraint{refuse: refused}}
	if _, err := l.engineOf(&lines{}).Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1")); err != refused {
		t.Errorf("err = %v", err)
	}
	req := l.upgradeRequest(UntilReboot, "w1")
	req.Recover = true
	if _, err := l.engineOf(&lines{}).Plan(context.Background(), req); err != nil {
		t.Errorf("a recovery: %v", err)
	}
}

// reboot plans and runs the reboot of w1 with a timeout of 300ms.
func (l *lab) reboot(out *lines) (*Record, error) {
	return l.run(context.Background(), l.engineOf(out), &MemoryStore{}, Request{Kind: KindReboot, Nodes: []string{"w1"}, All: l.names(), Until: UntilReboot, Timeout: 300 * time.Millisecond})
}

// A reboot into the image a node runs is told from the boot before by its boot ID: without one
// before, the node is rebooted all the same and no boot is found, so the wait ends at its timeout
// and the node stays held, healthy or not; without one after, the reboot is not found.
func TestRebootNeedsABootID(t *testing.T) {
	image := statusview.BootImageName(bootImage(root(1)))
	for _, unhealthy := range []bool{false, true} {
		l := newLab(t, "cp1", "w1")
		l.nodes["w1"].noBootID, l.nodes["w1"].unhealthy = true, unhealthy
		why := "it reported no boot ID before its reboot, so its boot cannot be told from the boot before"
		if unhealthy {
			why = "its boot settled and is not healthy: kubelet not running"
		}
		start := time.Now()
		var out lines
		_, err := l.reboot(&out)
		if err == nil || !strings.HasPrefix(err.Error(), "w1: waiting for "+image+" to be found healthy: "+why+"; ") {
			t.Errorf("unhealthy %v: err = %v", unhealthy, err)
		}
		if waited := time.Since(start); waited < 300*time.Millisecond {
			t.Errorf("unhealthy %v: the wait ended after %v, before its timeout", unhealthy, waited)
		}
		if got, want := l.taken(), []string{"drain w1 via cp1"}; l.nodes["w1"].called("Reboot") != 1 || !slices.Equal(got, want) {
			t.Errorf("unhealthy %v: w1 got %v, hooks %q", unhealthy, l.nodes["w1"].calls, got)
		}
	}

	var out lines
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].lateBootID = true
	if _, err := l.reboot(&out); err == nil || !strings.Contains(err.Error(), "it reports no boot ID") {
		t.Errorf("err = %v", err)
	}
	if got := l.taken(); slices.Contains(got, "uncordon w1 via cp1") {
		t.Errorf("released a reboot it did not find: %q", got)
	}
}

// A stop between a hold's actions releases the node its first action held; a stop before any
// action ran releases nothing.
func TestStopDuringAHold(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.hold2 = func(ctx context.Context, _ string) error {
		cancel()
		return ctx.Err()
	}
	store := &MemoryStore{}
	if _, err := l.run(ctx, l.engineOf(&lines{}), store, l.upgradeRequest(UntilReboot, "w1")); err == nil {
		t.Fatal("the stopped run passed")
	}
	if got, want := l.taken(), []string{"drain w1 via cp1", "hold2 w1", "uncordon w1 via cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
	if rec, _, _ := store.Load(context.Background()); rec.State != Stopped || rec.Plan[0].Nodes["w1"].Held {
		t.Errorf("record %s, w1 %+v", rec.State, rec.Plan[0].Nodes["w1"])
	}

	l = newLab(t, "cp1", "w1")
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	l.gate = func(context.Context, Exec, string) error {
		cancel()
		return nil
	}
	if _, err := l.run(ctx, l.engineOf(&lines{}), &MemoryStore{}, l.upgradeRequest(UntilReboot, "w1")); err == nil {
		t.Fatal("the stopped run passed")
	}
	if got := l.taken(); len(got) != 0 {
		t.Errorf("hooks %q for a node never held", got)
	}
}

// A stop skips the release's ordinary actions and still runs its completion actions after them.
func TestStopSkipsOrdinaryReleaseActions(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.unpause = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.ready = func(context.Context, Exec, string) error {
		cancel()
		return errors.New("it does not serve yet")
	}
	if _, err := l.run(ctx, l.engineOf(&lines{}), &MemoryStore{}, l.upgradeRequest(UntilReboot, "w1")); err == nil {
		t.Fatal("the stopped run passed")
	}
	if got, want := l.taken(), []string{"drain w1 via cp1", "uncordon w1 via cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
}

// A failed activation whose node's status cannot tell its boot keeps the node held.
func TestFailedActivationWithAnUnknownBootStaysHeld(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].activateFails, l.nodes["w1"].loseBoot = true, true
	rec, err := l.upgrade(l.engineOf(&lines{}), &MemoryStore{}, "w1")
	if err == nil || !strings.Contains(err.Error(), "it stays drained, as its status, which tells whether next boots next, cannot be read: its boot is unknown: the boot loader's entries cannot be read") {
		t.Errorf("err = %v", err)
	}
	if got := l.taken(); slices.Contains(got, "uncordon w1 via cp1") || !rec.Plan[0].Nodes["w1"].Held {
		t.Errorf("hooks %q, w1 %+v", got, rec.Plan[0].Nodes["w1"])
	}
}

// blockingTrail's appends wait until their context ends, as a remote store that does not answer.
type blockingTrail struct{ MemoryStore }

func (*blockingTrail) Trail(ctx context.Context, _ TrailEntry) error {
	<-ctx.Done()
	return ctx.Err()
}

// An append to the trail gives up after a while on a store that does not answer, and warns once.
func TestTrailWritesAreBounded(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		var out lines
		e := &Engine{Store: &blockingTrail{}, Warn: out.say, rec: &Record{}}
		e.say("w1: one")
		e.say("w1: two")
		if got := out.String(); got != "the run's trail: context deadline exceeded" {
			t.Errorf("lines:\n%s", got)
		}
	})
}

// started plans an upgrade of w1 and starts it with the store.
func (l *lab) started(t *testing.T, e *Engine, store Store) context.Context {
	t.Helper()
	e.Store = store
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

// A lease that lapses while Via pins its coordinator stops the call.
func TestViaChecksTheLeaseAfterThePin(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	lease := &switchLease{}
	store := &leaseStore{lease: lease}
	e.Lease = lease
	ctx := l.started(t, e, store)
	store.armed = true
	called := 0
	x := e.execFor(e.nodes["w1"], BeforeReboot, Hook{Name: "drain"})
	_, err := x.Via(ctx, "", func(error) bool { return true }, func(*client.Conn) error {
		called++
		return nil
	})
	if called != 0 || err == nil || !strings.Contains(err.Error(), "the run's lease: it lapsed") {
		t.Errorf("called %d, err = %v", called, err)
	}
}

// A coordinator's refusal for a newer fence ends Via with that refusal: no other coordinator is
// asked.
func TestViaKeepsTheStaleRefusal(t *testing.T) {
	l := newLab(t, "cp1", "cp2", "w1")
	e := l.engineOf(&lines{})
	ctx := l.started(t, e, &MemoryStore{})
	var asked []string
	x := e.execFor(e.nodes["w1"], BeforeReboot, Hook{Name: "drain"})
	via, err := x.Via(ctx, "", func(error) bool { return true }, func(conn *client.Conn) error {
		asked = append(asked, "call")
		return staleError()
	})
	if accepted, fenced := Fenced(err); !fenced || accepted != "lab/9" || len(asked) != 1 || via != "" {
		t.Errorf("asked %d, via %q, err = %v", len(asked), via, err)
	}
}

// A callback of Each refused for a newer fence ends the run: no later node's callback runs.
func TestEachNotesAStaleCallback(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	ctx := l.started(t, e, &MemoryStore{})
	var called []string
	got := e.constraintExec(testPolicy{l}).Each(ctx, []string{"w1", "cp1"}, func(_ context.Context, conn *client.Conn) (any, error) {
		info, err := conn.Info(ctx, &nodev1.InfoRequest{})
		if err != nil {
			return nil, err
		}
		called = append(called, info.NodeName)
		return nil, staleError()
	})
	if !e.isFenced() || !slices.Equal(called, []string{"w1"}) || len(got) != 2 {
		t.Fatalf("fenced %v, called %q, results %+v", e.isFenced(), called, got)
	}
	if _, fenced := Fenced(got[0].Err); !fenced || !errors.Is(got[1].Err, ErrFenced) {
		t.Errorf("results %+v", got)
	}
}

// A node that runs the config with an activation that did not finish gets the config again,
// without a trial, which the node refuses for the config it runs.
func TestDeliveryResumesAnUnfinishedActivation(t *testing.T) {
	l := newLab(t, "n1", "n2")
	n2 := l.nodes["n2"]
	n2.config = "v2"
	n2.activation = &nodev1.ConfigActivation{TargetVersion: "v2", CompletedVersion: "v1", State: nodev1.ActivationState_ACTIVATION_STATE_FAILED, FailedStep: "effect kubelet"}
	var out lines
	rec, err := l.deliver(&out, Request{Nodes: []string{"n1", "n2"}, Until: UntilConfirm, Try: time.Minute})
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n2.called("ApplyConfig") != 1 || n2.trial != nil || n2.activation != nil {
		t.Errorf("n2 got %v", n2.calls)
	}
	if !out.has("n2 runs config v2, but its activation did not finish; delivering it again") || out.has("n2 runs config v2 already") {
		t.Errorf("lines:\n%s", &out)
	}
	if rec.State != Succeeded {
		t.Errorf("run %s", rec.State)
	}
}

// A node that runs the config but gets a delivery all the same gets it for good, as on trial it
// would refuse a config that does not change it: also an ordered delivery's coordinator, which is
// held first, and with --until deliver.
func TestDeliveryRefreshesForGood(t *testing.T) {
	t.Run("coordinator", func(t *testing.T) {
		l := newLab(t, "cp1", "w1")
		var named []string
		l.constraints = []Constraint{changeConstraint{named: &named}}
		cp1 := l.nodes["cp1"]
		cp1.config = "v2"
		var out lines
		e := l.engineOf(&out)
		e.FrontEnd = refreshingFront{}
		rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, All: l.names(), Nodes: []string{"w1", "cp1"}, Until: UntilConfirm})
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
		if got, want := l.taken(), []string{"hold-delivery cp1", "delivered cp1"}; !slices.Equal(got, want) {
			t.Errorf("hooks %q, want %q", got, want)
		}
		if cp1.called("ApplyConfig") != 1 || cp1.called("ConfirmConfig") != 0 || cp1.trial != nil {
			t.Errorf("cp1 got %v", cp1.calls)
		}
	})
	t.Run("until deliver", func(t *testing.T) {
		l := newLab(t, "n1", "n2")
		l.nodes["n1"].config = "v2"
		var out lines
		e := l.engineOf(&out)
		e.FrontEnd = refreshingFront{}
		rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, All: l.names(), Nodes: []string{"n1", "n2"}, Until: UntilDeliver})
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
		if n1 := l.nodes["n1"]; n1.called("ApplyConfig") != 1 || n1.trial != nil {
			t.Errorf("n1 got %v", n1.calls)
		}
	})
}

// An ordered delivery holds a coordinator before it gives it again a config whose activation did
// not finish, as that may restart its services as much as a new one.
func TestDeliveryHoldsACoordinatorBeforeResuming(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	var named []string
	l.constraints = []Constraint{changeConstraint{named: &named}}
	cp1 := l.nodes["cp1"]
	cp1.config = "v2"
	cp1.activation = &nodev1.ConfigActivation{TargetVersion: "v2", CompletedVersion: "v1", State: nodev1.ActivationState_ACTIVATION_STATE_INTERRUPTED}
	applied := -1
	l.onHoldDelivery = func(string) { applied = cp1.called("ApplyConfig") }
	var out lines
	if _, err := l.deliver(&out, Request{Nodes: []string{"w1", "cp1"}, Until: UntilConfirm}); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if got, want := l.taken(), []string{"hold-delivery cp1", "delivered cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
	if applied != 0 || cp1.called("ApplyConfig") != 1 || cp1.activation != nil {
		t.Errorf("held after %d deliveries; cp1 got %v", applied, cp1.calls)
	}
}

// A delivery hold that runs gates alone holds nothing, so a delivery the front end then refuses
// leaves no hold in the node's record; one whose action ran records it.
func TestDeliveryRecordsAHoldOnlyAnActionMade(t *testing.T) {
	for _, gate := range []bool{true, false} {
		l := newLab(t, "cp1", "w1")
		var named []string
		l.constraints = []Constraint{changeConstraint{named: &named}}
		l.deliveryGate = gate
		l.refuseDelivery = errors.New("no config for cp1")
		var out lines
		rec, err := l.deliver(&out, Request{Nodes: []string{"w1", "cp1"}, Until: UntilConfirm})
		if err == nil {
			t.Fatalf("gate %v: delivered\n%s", gate, &out)
		}
		got := rec.Plan[0].Nodes["cp1"]
		if held := got.Step == "hold-delivery"; got.State != NodeFailed || held == gate {
			t.Errorf("gate %v: cp1's record %+v", gate, got)
		}
	}
}

// A node that runs the config by the time the run reaches it, though the plan found it running
// another, is skipped.
func TestDeliverySkipsANodeThatRunsTheConfigSinceThePlan(t *testing.T) {
	l := newLab(t, "n1", "n2")
	var out lines
	e := l.engineOf(&out)
	rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"n1", "n2"}, All: l.names(), Until: UntilConfirm, Try: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	n2 := l.nodes["n2"]
	n2.mu.Lock()
	n2.config = "v2"
	n2.mu.Unlock()
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(ctx); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n2.called("ApplyConfig") != 0 || !out.has("n2 runs config v2 already") {
		t.Errorf("n2 got %v; lines:\n%s", n2.calls, &out)
	}
}

// An ordered delivery confirms each coordinator before the next node: it cannot leave the trials
// of several nodes open. One node's trial it leaves open.
func TestOrderedDeliveryRefusesNoConfirm(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	var named []string
	l.constraints = []Constraint{changeConstraint{named: &named}}
	if _, err := l.deliver(&lines{}, Request{Nodes: []string{"w1", "cp1"}, Until: UntilConfirm, NoConfirm: true}); err == nil || err.Error() != "an ordered delivery confirms each coordinator's trial before the next node gets the config, so it cannot leave the trials of several nodes open; deliver to one node at a time to leave its trial open" {
		t.Errorf("err = %v", err)
	}
	if got := l.nodes["cp1"].changed(); len(got) != 0 {
		t.Errorf("cp1 got %q", got)
	}
	var out lines
	if _, err := l.deliver(&out, Request{Nodes: []string{"cp1"}, Until: UntilConfirm, NoConfirm: true}); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := l.nodes["cp1"]; n.trial == nil || n.called("ConfirmConfig") != 0 {
		t.Errorf("cp1 got %v", n.calls)
	}
}

// watch runs f and fails the test when it does not end within a minute, as a run that waits on a
// node that never answers.
func watch(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(time.Minute):
		t.Fatal("it did not end within a minute")
	}
}

// A rollback of a trial whose node does not answer gives up by the end of the trial's wait.
func TestTrialRollbackIsBounded(t *testing.T) {
	l := newLab(t, "n1")
	l.undelivered = true
	l.nodes["n1"].blockRollback = true
	var out lines
	var err error
	watch(t, func() {
		_, err = l.deliver(&out, Request{Nodes: []string{"n1"}, Until: UntilConfirm, Try: 300 * time.Millisecond})
	})
	if err == nil || !strings.Contains(err.Error(), "config v2 was not confirmed within its trial") {
		t.Errorf("err = %v\n%s", err, &out)
	}
}

// A rollback of a trial refused for a newer fence ends the run Fenced.
func TestStaleTrialRollbackFencesTheRun(t *testing.T) {
	l := newLab(t, "n1")
	l.undelivered = true
	l.onDelivered = func(string) {
		l.nodes["n1"].mu.Lock()
		l.nodes["n1"].stale = true
		l.nodes["n1"].mu.Unlock()
	}
	rec, err := l.deliver(&lines{}, Request{Nodes: []string{"n1"}, Until: UntilConfirm, Try: 300 * time.Millisecond})
	if !errors.Is(err, ErrFenced) {
		t.Errorf("err = %v, want ErrFenced", err)
	}
	if rec.State != FencedOut || rec.Reason != "lab/9" {
		t.Errorf("run %s/%s", rec.State, rec.Reason)
	}
}

// A run stops only where its kind does.
func TestPlanRefusesAnUntilOfAnotherKind(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	for _, req := range []Request{
		l.upgradeRequest(UntilConfirm, "w1"),
		{Kind: KindRollback, All: l.names(), Until: UntilStage},
		{Kind: KindReboot, Nodes: []string{"w1"}, All: l.names(), Until: UntilActivate},
		{Kind: KindDeliver, Nodes: []string{"w1"}, All: l.names(), Until: UntilReboot},
	} {
		_, err := l.engineOf(&lines{}).Plan(context.Background(), req)
		if err == nil || !strings.HasPrefix(err.Error(), "a run of the kind "+string(req.Kind)+" stops at ") {
			t.Errorf("%s until %s: err = %v", req.Kind, req.Until, err)
		}
	}
}

// A policy's action ends with the run's timeout.
func TestActionsEndWithTheTimeout(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.hold2 = func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	req := l.upgradeRequest(UntilReboot, "w1")
	req.Timeout = 200 * time.Millisecond
	var err error
	watch(t, func() { _, err = l.run(context.Background(), l.engineOf(&lines{}), &MemoryStore{}, req) })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
}

// A node whose boot cannot be read under the hold is neither activated nor rebooted.
func TestUnknownBootUnderTheHoldStopsTheReboot(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	w1 := l.nodes["w1"]
	l.gate = func(context.Context, Exec, string) error {
		w1.mu.Lock()
		defer w1.mu.Unlock()
		w1.bootError = "the boot loader's entries cannot be read"
		return nil
	}
	_, err := l.upgrade(l.engineOf(&lines{}), &MemoryStore{}, "w1")
	if err == nil || !strings.Contains(err.Error(), "w1: its boot is unknown: the boot loader's entries cannot be read") {
		t.Errorf("err = %v", err)
	}
	if w1.called("ActivateImage") != 0 || w1.called("Reboot") != 0 {
		t.Errorf("w1 got %v", w1.calls)
	}
}

// A stop that ends an ordinary release action still runs the completion actions after it.
func TestStopDuringAReleaseActionStillCompletes(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.unpause, l.onUnpause = true, cancel
	store := &MemoryStore{}
	if _, err := l.run(ctx, l.engineOf(&lines{}), store, l.upgradeRequest(UntilReboot, "w1")); err == nil {
		t.Fatal("the stopped run passed")
	}
	if got, want := l.taken(), []string{"drain w1 via cp1", "unpause w1 via ", "uncordon w1 via cp1"}; !slices.Equal(got, want) {
		t.Errorf("hooks %q, want %q", got, want)
	}
	if rec, _, _ := store.Load(context.Background()); rec.State != Stopped || rec.Plan[0].Nodes["w1"].Held {
		t.Errorf("record %s, w1 %+v", rec.State, rec.Plan[0].Nodes["w1"])
	}
}

// GateWait is at most the run's timeout, DefaultTimeout when it names none.
func TestGateWaitIsAtMostTheTimeout(t *testing.T) {
	e := &Engine{GateWait: time.Hour}
	if got := e.gateWait(); got != DefaultTimeout {
		t.Errorf("gate wait %v without a timeout", got)
	}
	e.req.Timeout = time.Second
	if got := e.gateWait(); got != time.Second {
		t.Errorf("gate wait %v with a timeout of 1s", got)
	}
}

// cancellingStore refuses saves once their context ended, and ends ctx once it saved w1 Done.
type cancellingStore struct {
	MemoryStore
	cancel context.CancelFunc
}

func (s *cancellingStore) Save(ctx context.Context, rec *Record, version string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	v, err := s.MemoryStore.Save(ctx, rec, version)
	if len(rec.Plan) > 0 && rec.Plan[0].Nodes["w1"].State == Done {
		s.cancel()
	}
	return v, err
}

// A run whose context ends once its last node is done records it Succeeded all the same, with the
// line that says what it did last in its trail.
func TestRunEndsSucceededAfterALateStop(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &cancellingStore{cancel: cancel}
	var out lines
	if _, err := l.run(ctx, l.engineOf(&out), store, l.upgradeRequest(UntilReboot, "w1")); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	rec, _, _ := store.Load(context.Background())
	if rec.State != Succeeded || rec.Trail.Last != "upgraded 1 node to next" || rec.Trail.Entries != len(store.Trails) {
		t.Errorf("record %s, trail %+v of %d", rec.State, rec.Trail, len(store.Trails))
	}
}

// A newer fence one node of a wave was refused for records the run Fenced, also after another
// node's error that names its reason.
func TestFenceAfterAnotherReasonInTheWave(t *testing.T) {
	detail, _ := client.NewReasonDetail(reason.TrialRecordUnreadable, nil)
	other := connect.NewError(connect.CodeFailedPrecondition, "the trial record cannot be read").WithDetail(detail)
	store := &MemoryStore{}
	e := &Engine{Store: store, req: Request{Kind: KindUpgrade}}
	e.rec = &Record{Plan: []Stage{{Nodes: map[string]*NodeRecord{}}}}
	err := e.fail(context.Background(), errors.Join(flavor.Named("w1", other), flavor.Named("w2", staleError())))
	if !errors.Is(err, ErrFenced) {
		t.Errorf("err = %v, want ErrFenced", err)
	}
	if rec, _, _ := store.Load(context.Background()); rec.State != FencedOut || rec.Reason != "lab/9" {
		t.Errorf("record %s/%s", rec.State, rec.Reason)
	}
}

// A rollback whose image is staged but does not boot next makes it boot next.
func TestRollbackActivatesAStagedImage(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	for _, n := range l.nodes {
		n.previous = root(0)
	}
	l.nodes["w1"].staged = root(0)
	var out lines
	_, err := l.run(context.Background(), l.engineOf(&out), &MemoryStore{}, Request{Kind: KindRollback, Nodes: []string{"w1"}, All: l.names(), Until: UntilReboot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := l.nodes["w1"]; n.called("RollbackImage") != 1 || !slices.Equal(n.running, root(0)) {
		t.Errorf("w1 got %v, runs %x", n.calls, n.running)
	}
}

// A node no hold action held is not released after a stop.
func TestStopDoesNotReleaseANodeNoActionHeld(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.noDrain = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.gate = func(context.Context, Exec, string) error {
		cancel()
		return nil
	}
	if _, err := l.run(ctx, l.engineOf(&lines{}), &MemoryStore{}, l.upgradeRequest(UntilReboot, "w1")); err == nil {
		t.Fatal("the stopped run passed")
	}
	if got := l.taken(); len(got) != 0 {
		t.Errorf("hooks %q for a node no action held", got)
	}
}

// A failed activation whose node booted the image meanwhile keeps the node held.
func TestFailedActivationThatBootedStaysHeld(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].activateFails, l.nodes["w1"].bootsOnFailure = true, true
	rec, err := l.upgrade(l.engineOf(&lines{}), &MemoryStore{}, "w1")
	if err == nil || !strings.Contains(err.Error(), "renaming the entry failed; w1 runs next already, so it stays drained: run the command again to wait for it and release it") {
		t.Errorf("err = %v", err)
	}
	if got := l.taken(); slices.Contains(got, "uncordon w1 via cp1") || !rec.Plan[0].Nodes["w1"].Held {
		t.Errorf("hooks %q, w1 %+v", got, rec.Plan[0].Nodes["w1"])
	}
}

// A node that restarts while its ready gates check it is released only once its new boot was
// checked too.
func TestReadyGatesCheckTheBootTheyPass(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	w1 := l.nodes["w1"]
	var once sync.Once
	l.ready = func(context.Context, Exec, string) error {
		once.Do(func() {
			w1.mu.Lock()
			defer w1.mu.Unlock()
			w1.boot++
			w1.unhealthy = true
		})
		return nil
	}
	_, err := l.upgrade(l.engineOf(&lines{}), &MemoryStore{}, "w1")
	if err == nil || !strings.Contains(err.Error(), "w1: its boot of next settled and is not healthy") {
		t.Errorf("err = %v", err)
	}
	if got := l.taken(); slices.Contains(got, "uncordon w1 via cp1") {
		t.Errorf("released an unchecked boot: %q", got)
	}
}

// A boot that settles unhealthy gets its own grace period, though the boot before used up its own
// while the node did not answer.
func TestEachBootGetsItsGrace(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	w1 := l.nodes["w1"]
	w1.unhealthy = true
	e := l.engineOf(&lines{})
	var (
		phase     int
		downUntil time.Time
		looks     int
	)
	w1.onStatus = func(health bool) error {
		switch {
		case phase == 0 && health && w1.boot == 1:
			// The first boot is found settled and unhealthy, then the node does not answer for
			// longer than the grace period and boots again.
			phase, downUntil = 1, time.Now().Add(2*e.Grace)
		case phase == 1 && time.Now().Before(downUntil):
			return connect.NewError(connect.CodeUnavailable, "rebooting")
		case phase == 1:
			phase = 2
			w1.boot++
			fallthrough
		case phase == 2 && health:
			looks++
		}
		return nil
	}
	if _, err := l.upgrade(e, &MemoryStore{}, "w1"); err == nil || !strings.Contains(err.Error(), "settled and is not healthy") {
		t.Errorf("err = %v", err)
	}
	if looks < 2 {
		t.Errorf("the second boot ended the wait at its first look")
	}
}

// A rollback sends no image: the node has it.
func TestRollbackSendsNothing(t *testing.T) {
	e := &Engine{req: Request{Kind: KindRollback}, rollbackTo: bootImage(root(0)), nodes: map[string]*node{"w1": {name: "w1"}}}
	st := &nodev1.StatusResponse{Boot: &nodev1.BootStatus{Running: bootImage(root(1)), Previous: bootImage(root(0))}}
	if e.Sends("w1", st) {
		t.Error("a rollback sends its image")
	}
}

// refreshingFront has every node that runs the config get a delivery all the same.
type refreshingFront struct{ testFrontEnd }

func (refreshingFront) Refresh(context.Context, *client.Conn, string) (bool, error) { return true, nil }

// A Refresher has a node that runs the config get a delivery all the same.
func TestDeliveryRefreshesANodeThatRunsTheConfig(t *testing.T) {
	l := newLab(t, "n1", "n2")
	l.nodes["n2"].config = "v2"
	var out lines
	e := l.engineOf(&out)
	e.FrontEnd = refreshingFront{}
	rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, All: l.names(), Nodes: []string{"n1", "n2"}, Until: UntilConfirm})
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
	if n := l.nodes["n2"]; n.called("ApplyConfig") != 1 || out.has("n2 runs config v2 already") {
		t.Errorf("n2 got %v:\n%s", n.calls, &out)
	}
}

// A node that answers that it runs the run's image already, without taking the config the run
// gives it, is delivered that config before it is done.
func TestAlreadyInstalledGetsItsConfig(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].installed = true
	var out lines
	e := l.engineOf(&out)
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetDelivery("w1", &sdk.Delivery{Encoded: config.Encoded{Text: "v2", Version: "v2"}}, ""); err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(ctx); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := l.nodes["w1"]; n.called("ApplyConfig") != 1 || n.config != "v2" {
		t.Errorf("w1 got %v and runs config %s", n.calls, n.config)
	}
	if !out.has("w1: runs next already, with config v1, not the v2 the run gives it; delivering it") {
		t.Errorf("lines:\n%s", &out)
	}
}
