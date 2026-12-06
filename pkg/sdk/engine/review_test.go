package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// A delivery of a flavor whose order has no entries goes one node at a time, in the order the
// nodes were named, as one of nodes without a descriptor.
func TestDeliveryWithoutOrderKeepsTheNamedOrder(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		named := []string{"db-3", "db-1", "db-2"}
		rec, err := e.Plan(t.Context(), Request{Kind: KindDeliver, Nodes: named, Named: named, All: c.Cluster().NodeNames(), MaxUnavailable: 3})
		if err != nil {
			t.Fatal(err)
		}
		if got := rec.Plan[0].Waves; !equalWaves(got, [][]string{{"db-3"}, {"db-1"}, {"db-2"}}) {
			t.Errorf("waves %q", got)
		}
	})
}

// An on.each gate does not pass while a node of the cluster could not be read: it is retried,
// reading the node again, and passes once the node answers; one that stays down fails the node
// at the phase's timeout.
func TestOnEachGateWaitsForAnUnreadNode(t *testing.T) {
	gate := `"phases": {"beforeReboot": {"gates": [{"hook": "quorum", "on": {"each": "role.voter && node.name != target.name"}, "args": {"excluding": "target.name"}}], "timeout": "1m"}}`
	for _, comes := range []bool{true, false} {
		testwait.Bubble(t, func(t *testing.T) {
			d := acmeDescriptor(t, gate)
			nodes := acmeNodes(3, "")
			nodes[2].Down = true
			c, e, out := acmeLab(t, d, nodes...)
			if comes {
				go func() {
					time.Sleep(20 * time.Second)
					unlock := c.Lock()
					defer unlock()
					nodes[2].Down = false
				}()
			}
			_, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
			called := slices.ContainsFunc(callsOf(c, "quorum"), func(call string) bool { return strings.HasPrefix(call, "quorum on db-3") })
			switch {
			case comes && (err != nil || !called):
				t.Errorf("db-3 back: err = %v, quorum on db-3 called %v\n%s", err, called, out)
			case !comes && (err == nil || !strings.Contains(err.Error(), "quorum does not pass on a node the run could not read: db-3")):
				t.Errorf("db-3 down: err = %v", err)
			case !comes && len(reboots(c)) != 0:
				t.Errorf("reboots %q", reboots(c))
			}
		})
	}
}

// change.image says whether the run boots the node into another image: an upgrade until stage or
// until activate boots none.
func TestChangeImageOnlyForAReboot(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"constraints": [{"name": "no-image", "rule": "cluster.nodes.all(n, !n.after.change.image)", "message": "'an image changes'"}]`)
		c, _, _ := acmeLab(t, d, acmeNodes(3, "")...)
		for until, refused := range map[Until]bool{UntilStage: false, UntilActivate: false, UntilReboot: true} {
			_, e, _ := acmeLab(t, d)
			e.Nodes, e.Dial = c, c.Dial
			req := acmeUpgrade(c, acmeImage(t, d), "db-1")
			req.Until = until
			if _, err := e.Plan(t.Context(), req); (err != nil) != refused {
				t.Errorf("until %s: err = %v", until, err)
			}
		}
	})
}

// A node a reboot's hold holds, which turns out to run the run's image, gets its config without
// a pause at a safe point it is not at, also while the cluster is degraded.
func TestDeliverInstalledDoesNotPauseAHeldNode(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}]},
			"beforeDelivery": {"gates": [{"hook": "gate", "on": "target"}]},
			"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true}]}}`)
		// The drain finds db-1 running the run's image already, as another run left it, and the
		// cluster degraded, which a look sees while the drain is asked again.
		nodes[0].Script = map[string][]string{"drain": {"RETRY 15s", "OK"}}
		c.OnCall = func(hook, node string) {
			if hook != "drain" || node != "db-1" {
				return
			}
			c.OnCall = nil
			nodes[0].Running, nodes[0].Staged, nodes[0].Active = root(2), nil, false
			setHealthy(nodes, false, "db-1")
		}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.MaxPause = time.Minute
		rec, err := e.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.SetDelivery("db-1", &sdk.Delivery{Encoded: config.Encoded{Text: "v2", Version: "v2"}}, ""); err != nil {
			t.Fatal(err)
		}
		ctx, _, err := e.Start(t.Context(), rec)
		if err != nil {
			t.Fatal(err)
		}
		e.Run(ctx)
		if out.index("run: paused: ClusterDegraded at a safe point (before db-1's hold)") >= 0 || !slices.Contains(c.Events(), "apply db-1") {
			t.Errorf("events %q; lines:\n%s", c.Events(), out)
		}
	})
}

// failingClear is a store that fails the save that takes back a write's sent pin.
type failingClear struct {
	MemoryStore
	mu   sync.Mutex
	sent map[string]bool
}

func (s *failingClear) Save(ctx context.Context, rec *Record, version string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sent == nil {
		s.sent = map[string]bool{}
	}
	for _, c := range rec.Choices {
		if s.sent[c.Step] && !c.Sent {
			return "", errors.New("the disk is full")
		}
		s.sent[c.Step] = s.sent[c.Step] || c.Sent
	}
	return s.MemoryStore.Save(ctx, rec, version)
}

// A write whose call never left, and whose sent pin cannot be taken back, is not run on another
// node: it is asked of its pinned node again, which a resume would ask too.
func TestUnclearedPinStopsTheWrite(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"actions": [{"hook": "member-remove", "on": {"anyOf": "role.voter && node.name != target.name"}, "args": {"node": "target.name"}}]}}`)
		nodes := acmeNodes(3, "")
		c, e, out := acmeLab(t, d, nodes...)
		// db-2's next call after db-1 is staged does not leave the client.
		c.OnEvent = func(ev simnode.Event) {
			if ev.Kind == simnode.KindStage && ev.Node == "db-1" {
				nodes[1].Unreached = 1
			}
		}
		e.Store = &failingClear{}
		runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if got := callsOf(c, "member-remove"); slices.ContainsFunc(got, func(call string) bool { return strings.HasPrefix(call, "member-remove on db-3") }) {
			t.Errorf("the write ran on another node than its pinned db-2: %q\n%s", got, out)
		}
	})
}

// A health hook that never answers ends at the client's call timeout, and the look asks the next
// node of its on.anyOf.
func TestHealthCallTimeout(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, _, h, _ := healthLab(t, "")
		unlock := c.Lock()
		nodes[0].Script = map[string][]string{"health": {"HANG"}}
		unlock()
		start := time.Now()
		ok, obs, _ := h.look(t.Context())
		if !ok || time.Since(start) != client.CallTimeout {
			t.Errorf("look = %v, %+v after %v, want OK from db-2 after %v", ok, obs, time.Since(start), client.CallTimeout)
		}
	})
}

// A stop asked for before the run settles before its first wave stops it there, whatever the
// settle finds.
func TestStopBeforeTheFirstSettle(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, _, e, out, d := pauseLab(t, drainAndUncordon)
		s := NewStopper()
		s.Stop()
		rec, err := runIn(WithStopper(t.Context(), s), e, acmeUpgrade(c, acmeImage(t, d)))
		if stopped, ok := errors.AsType[*StoppedError](err); !ok || stopped.At != "before db-1" || rec.State != Stopped {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if got := c.Events(); slices.ContainsFunc(got, func(ev string) bool { return strings.HasPrefix(ev, "stage") }) {
			t.Errorf("events %q", got)
		}
	})
}

// A pause whose limit ends as a recovery settles stops the run Paused: it does not resume. The
// limit and the look end at one instant, which the bubble orders either way; the pause must
// stop in both.
func TestPauseEndsAtItsLimitAlsoWhenHealthSettlesThen(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		_, _, e, h, _ := healthLab(t, "")
		e.rec = &Record{ID: "lab-1"}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go h.run(ctx)
		synctest.Wait()
		// Health has been OK all along: the pause's settle ends with its first look a minute after
		// its start, as its limit does.
		err := e.pause(ctx, PausedGateTimeout, HealthObservation{Result: "DENIED"}, "before db-1's hold", time.Minute)
		if _, ok := errors.AsType[*PausedError](err); !ok || e.rec.State != Paused {
			t.Errorf("err = %v, record %s", err, e.rec.State)
		}
	})
}

// A pause resumes only once every cluster health settled together: one that degraded while
// another settled is waited for again.
func TestPauseWaitsForEveryHealthAgain(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		_, _, e, h1, _ := healthLab(t, "")
		h2 := newHealth(e, h1.p)
		h1.settle, h2.settle = 0, 0
		e.healths = []*health{h1, h2}
		e.rec = &Record{ID: "lab-1"}
		denied := HealthObservation{Result: "DENIED", Reason: "acmedb/LAGGING"}
		h1.note(time.Now(), false, denied, nil)
		h2.note(time.Now(), false, denied, nil)
		done := make(chan error, 1)
		time.Sleep(time.Second)
		go func() { done <- e.pause(t.Context(), PausedDegraded, denied, "after db-1", time.Hour) }()
		synctest.Wait()
		time.Sleep(time.Second)
		h1.note(time.Now(), true, HealthObservation{Result: "OK"}, nil)
		synctest.Wait()
		h1.note(time.Now(), false, denied, nil)
		h2.note(time.Now(), true, HealthObservation{Result: "OK"}, nil)
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("the pause ended with %v while h1 is degraded", err)
		default:
		}
		time.Sleep(time.Second)
		h1.note(time.Now(), true, HealthObservation{Result: "OK"}, nil)
		if err := <-done; err != nil || e.rec.State != Running {
			t.Errorf("err = %v, record %s", err, e.rec.State)
		}
	})
}

// The settle after a wave counts from one point for every cluster health: two that have been
// healthy settle in one settle's time, not two.
func TestSettleOfTwoHealthsTogether(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		_, _, e, h1, _ := healthLab(t, "")
		h2 := newHealth(e, h1.p)
		e.healths = []*health{h1, h2}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go h1.run(ctx)
		go h2.run(ctx)
		time.Sleep(time.Minute)
		start := time.Now()
		if err := e.settle(ctx, "after db-1"); err != nil {
			t.Fatal(err)
		}
		if waited := time.Since(start); waited > 70*time.Second {
			t.Errorf("settled after %v, want a minute", waited)
		}
	})
}

// waveNodes reach a node whose status call puts it in the run's current wave, as a wave that
// starts while a look asks it.
type waveNodes struct {
	c    *simnode.Cluster
	e    *Engine
	node string
}

func (w waveNodes) Cluster() flavor.Cluster { return w.c.Cluster() }

func (w waveNodes) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return flavor.ViaFirst(ctx, w.Call, names, next, fn)
}

func (w waveNodes) Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
	if node == w.node {
		w.e.mu.Lock()
		w.e.rec.Current = []string{node}
		w.e.mu.Unlock()
		return flavor.Named(node, errors.New("connection refused"))
	}
	return w.c.Call(ctx, node, fn)
}

// A node a wave took while a look asked it is not counted unhealthy.
func TestHealthDoesNotCountANodeTheWaveTook(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, _, e, h, _ := healthLab(t, "")
		e.rec = &Record{ID: "lab-1"}
		e.Nodes = waveNodes{c, e, "db-3"}
		if obs, ok := h.nodes(t.Context()); !ok {
			t.Errorf("nodes = %+v", obs)
		}
	})
}
