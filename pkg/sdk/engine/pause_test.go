package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// drainAndUncordon are a hold's drain and the completion action that undoes it.
const drainAndUncordon = `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}]},
	"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true}]}}`

// pauseLab is acmeLab of three healthy nodes whose descriptor has clusterHealth and the fields
// given, with the time each line was said.
func pauseLab(t *testing.T, fields string) (*simnode.Cluster, []*simnode.Node, *Engine, *timedLines, []byte) {
	t.Helper()
	d := acmeDescriptor(t, clusterHealth+", "+fields)
	nodes := acmeNodes(3, "")
	setHealthy(nodes, true)
	c, e, _ := acmeLab(t, d, nodes...)
	out := &timedLines{}
	e.Say, e.Warn = out.say, out.say
	return c, nodes, e, out, d
}

// timedLines are the lines an engine says, with when.
type timedLines struct {
	lines
	mu sync.Mutex
	at map[string]time.Time
}

func (o *timedLines) say(format string, args ...any) {
	o.lines.say(format, args...)
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.at == nil {
		o.at = map[string]time.Time{}
	}
	o.at[o.all[len(o.all)-1]] = time.Now()
}

// when is the time the line was said; the zero time when it was not.
func (o *timedLines) when(line string) time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.at[line]
}

// index is the position of the first line that starts with prefix; -1 without one.
func (o *timedLines) index(prefix string) int {
	o.lines.mu.Lock()
	defer o.lines.mu.Unlock()
	return slices.IndexFunc(o.all, func(l string) bool { return strings.HasPrefix(l, prefix) })
}

// degradeAt has health turn unhealthy, with the node down, when the hook answers on the node,
// for how long, or until the test ends.
func degradeAt(t *testing.T, c *simnode.Cluster, nodes []*simnode.Node, hookName, node string, how time.Duration) {
	c.OnCall = func(h, n string) {
		if h != hookName || n != node {
			return
		}
		c.OnCall = nil
		setHealthy(nodes, false, node)
		go func() {
			select {
			case <-time.After(how):
			case <-t.Context().Done():
				return
			}
			unlock := c.Lock()
			defer unlock()
			setHealthy(nodes, true)
		}()
	}
}

// A run refuses to start on a degraded cluster, unless it allows it, which its record keeps.
func TestHealthPreflight(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, drainAndUncordon)
		nodes[0].Script = map[string][]string{"health": {"DENIED LAGGING db-3 behind"}}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		_, err := runAll(t, e, req)
		if !errors.Is(err, ErrDegraded) || err.Error() != `lab: cluster health DENIED acmedb/LAGGING "db-3 behind"; the run starts on a healthy cluster, or with --allow-degraded=<why> to start anyway` {
			t.Fatalf("err = %v", err)
		}
		if len(reboots(c)) != 0 {
			t.Errorf("reboots %q", reboots(c))
		}
		_, e, _ = acmeLab(t, d)
		e.Nodes, e.Dial = c, c.Dial
		e.Say, e.Warn = out.say, out.say
		req.AllowDegraded = "db-3 is being replaced"
		// The degradation pauses the run at its first safe point; it ends once db-3 caught up.
		go func() {
			time.Sleep(3 * time.Minute)
			unlock := c.Lock()
			defer unlock()
			nodes[0].Script = nil
		}()
		rec, err := runAll(t, e, req)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if rec.Degraded != "db-3 is being replaced" || rec.Inputs.AllowDegraded != "db-3 is being replaced" || rec.State != Succeeded {
			t.Errorf("record degraded %q, inputs %q, state %s", rec.Degraded, rec.Inputs.AllowDegraded, rec.State)
		}
		if !out.has(`cluster: the run starts on a degraded cluster: --allow-degraded="db-3 is being replaced"`) {
			t.Errorf("lines:\n%s", out)
		}
	})
}

// The cluster settles before the first node and after each: each reboot comes a minute of health
// after the start or the node before.
func TestSettleBetweenWaves(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, _, e, out, d := pauseLab(t, drainAndUncordon)
		start := time.Now()
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d))); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		var at []time.Duration
		for _, name := range []string{"db-1", "db-2", "db-3"} {
			at = append(at, out.when(name+": rebooting into acme-2").Sub(start))
		}
		if at[0] != time.Minute || at[1]-at[0] != time.Minute || at[2]-at[1] != time.Minute {
			t.Errorf("reboots at %v, want each a minute after the start or the one before", at)
		}
		if !out.has("cluster: settle 1m: OK") {
			t.Errorf("lines:\n%s", out)
		}
	})
}

// Health that degrades during db-1's hold pauses the run once db-1 is released, never between
// its drain and its uncordon, which runs while degraded; the run resumes a minute after health
// is OK again.
func TestPauseResumesAfterSettle(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, drainAndUncordon)
		degradeAt(t, c, nodes, "drain", "db-1", 2*time.Minute)
		rec, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d)))
		if err != nil || rec.State != Succeeded {
			t.Fatalf("%v, %s\n%s", err, rec.State, out)
		}
		paused := "run: paused: ClusterDegraded at a safe point (after db-1); resumes 1m after the cluster is healthy"
		uncordon, pause := out.index("db-1: afterReboot action uncordon"), out.index(paused)
		if uncordon < 0 || pause < 0 || uncordon > pause || !out.has("run: resumed") {
			t.Fatalf("uncordon at %d, pause at %d; lines:\n%s", uncordon, pause, out)
		}
		if !out.has(`cluster: health DENIED chalkos.dev/EXPECT_FAILED "facts.healthy"`) || !out.has("cluster: health OK") {
			t.Errorf("lines:\n%s", out)
		}
		drained := out.when(`db-1: beforeReboot action drain on db-1: OK ""`)
		if waited := out.when("db-2: rebooting into acme-2").Sub(drained); waited < 3*time.Minute {
			t.Errorf("db-2 rebooted %v after db-1's drain, want after the degradation's 2m and a minute", waited)
		}
	})
}

// A pause longer than MaxPause stops the run Paused at its safe point; a resume of it continues
// with the next node once health settled.
func TestMaxPauseStopsAndResumeContinues(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, drainAndUncordon)
		degradeAt(t, c, nodes, "drain", "db-1", time.Hour)
		store := &MemoryStore{}
		e.Store = store
		req := acmeUpgrade(c, acmeImage(t, d))
		req.MaxPause = 5 * time.Minute
		start := time.Now()
		rec, err := runAll(t, e, req)
		paused, ok := errors.AsType[*PausedError](err)
		if !ok || paused.At != "after db-1" || paused.Health.Reason != "chalkos.dev/EXPECT_FAILED" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if !strings.HasPrefix(err.Error(), "paused lab-") || !strings.HasSuffix(err.Error(), ` after db-1: DENIED chalkos.dev/EXPECT_FAILED "facts.healthy"`) {
			t.Errorf("err = %v", err)
		}
		if rec.State != Paused || rec.Reason != PausedDegraded || rec.Health == nil || rec.Health.Result != "DENIED" || rec.Inputs.MaxPause != "5m0s" {
			t.Errorf("record %s %s %+v, inputs max pause %q", rec.State, rec.Reason, rec.Health, rec.Inputs.MaxPause)
		}
		if nr := rec.Plan[0].Nodes["db-2"]; nr.State != Pending {
			t.Errorf("db-2 %+v, want pending", nr)
		}
		if took := time.Since(start); took > 8*time.Minute {
			t.Errorf("the run stopped after %v", took)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) {
			t.Errorf("reboots %q", got)
		}
		unlock := c.Lock()
		setHealthy(nodes, true)
		unlock()
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		e2.Say, e2.Warn = out.say, out.say
		req.Resume = rec
		rec, err = resumeIn(t.Context(), e2, req)
		if err != nil || rec.State != Succeeded {
			t.Fatalf("resume: %v, %s\n%s", err, rec.State, out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1", "db-2", "db-3"}) {
			t.Errorf("reboots %q", got)
		}
		if rec.Health != nil || rec.Reason != "" {
			t.Errorf("record health %+v, reason %q", rec.Health, rec.Reason)
		}
	})
}

// A resume walks the nodes the run finished without a settle around them: it settles once,
// before the first node it changes, as after a controller restart that resumes a run part way.
func TestResumeSettlesOnlyAroundUnfinishedNodes(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, drainAndUncordon)
		degradeAt(t, c, nodes, "drain", "db-2", time.Hour)
		store := &MemoryStore{}
		e.Store = store
		req := acmeUpgrade(c, acmeImage(t, d))
		req.MaxPause = 5 * time.Minute
		rec, err := runAll(t, e, req)
		if paused, ok := errors.AsType[*PausedError](err); !ok || paused.At != "after db-2" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		unlock := c.Lock()
		setHealthy(nodes, true)
		unlock()
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		e2.Say, e2.Warn = out.say, out.say
		req.Resume = rec
		start := time.Now()
		rec, err = resumeIn(t.Context(), e2, req)
		if err != nil || rec.State != Succeeded {
			t.Fatalf("resume: %v, %s\n%s", err, rec.State, out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1", "db-2", "db-3"}) {
			t.Errorf("reboots %q", got)
		}
		if waited := out.when("db-3: rebooting into acme-2").Sub(start); waited != time.Minute {
			t.Errorf("db-3 rebooted %v after the resume, want after one settle of a minute\n%s", waited, out)
		}
		for _, name := range []string{"db-1", "db-2"} {
			if !out.has(name + ": finished before the run was resumed; settled around only if changed again") {
				t.Errorf("%s not said finished:\n%s", name, out)
			}
		}
	})
}

// stopAfterSettles has the engine's run stop between two waves once the cluster settled the
// count of times, as a stop request right after a settle does.
func stopAfterSettles(e *Engine, out *timedLines, count int) *Stopper {
	s := NewStopper()
	settles := 0
	e.Say = func(format string, args ...any) {
		out.say(format, args...)
		if fmt.Sprintf(format, args...) == "cluster: settle 1m: OK" {
			if settles++; settles == count {
				s.Stop()
			}
		}
	}
	return s
}

// A node the resumed run finished, rolled back while the run was stopped, is upgraded again
// only after the cluster settled, and the cluster settles after it before the next node.
func TestResumeSettlesBeforeANodeRolledBack(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, drainAndUncordon)
		store := &MemoryStore{}
		e.Store = store
		// Before db-1, after db-1 and after db-2.
		stopper := stopAfterSettles(e, out, 3)
		req := acmeUpgrade(c, acmeImage(t, d))
		rec, err := runIn(WithStopper(t.Context(), stopper), e, req)
		if stopped, ok := errors.AsType[*StoppedError](err); !ok || stopped.After != "db-2" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		unlock := c.Lock()
		nodes[0].Running, nodes[0].Staged, nodes[0].Active = root(1), nil, false
		unlock()
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		e2.Say, e2.Warn = out.say, out.say
		req.Resume = rec
		start := time.Now()
		rec, err = resumeIn(t.Context(), e2, req)
		if err != nil || rec.State != Succeeded {
			t.Fatalf("resume: %v, %s\n%s", err, rec.State, out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1", "db-2", "db-1", "db-3"}) {
			t.Errorf("reboots %q", got)
		}
		db1, db3 := out.when("db-1: rebooting into acme-2"), out.when("db-3: rebooting into acme-2")
		if waited := db1.Sub(start); waited != time.Minute {
			t.Errorf("db-1 rebooted %v after the resume, want after a settle of a minute\n%s", waited, out)
		}
		if waited := db3.Sub(db1); waited < time.Minute {
			t.Errorf("db-3 rebooted %v after db-1, want after a settle of a minute\n%s", waited, out)
		}
	})
}

// A delivery's node the resumed run finished that gets a refresh on the resume is settled before
// and after, as a node the run delivers to.
func TestResumeSettlesAfterARefresh(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, _, e, out, d := pauseLab(t, drainAndUncordon)
		store := &MemoryStore{}
		e.Store = store
		stopper := stopAfterSettles(e, out, 3)
		names := c.Cluster().NodeNames()
		req := Request{Kind: KindDeliver, Nodes: names, Named: names, All: names}
		rec, err := runIn(WithStopper(t.Context(), stopper), e, req)
		if stopped, ok := errors.AsType[*StoppedError](err); !ok || stopped.After != "db-2" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store, e2.FrontEnd = c, c.Dial, store, refreshingFront{}
		e2.Say, e2.Warn = out.say, out.say
		req.Resume = rec
		start := time.Now()
		rec, err = resumeIn(t.Context(), e2, req)
		if err != nil || rec.State != Succeeded {
			t.Fatalf("resume: %v, %s\n%s", err, rec.State, out)
		}
		refreshed := func(name string) time.Time {
			return out.when(name + " runs config v2, but gets a delivery all the same; delivering it for good")
		}
		if waited := refreshed("db-1").Sub(start); waited != time.Minute {
			t.Errorf("db-1 refreshed %v after the resume, want after a settle of a minute\n%s", waited, out)
		}
		if waited := refreshed("db-2").Sub(refreshed("db-1")); waited < time.Minute {
			t.Errorf("db-2 refreshed %v after db-1, want after a settle of a minute\n%s", waited, out)
		}
	})
}

// A run stopped in the settle after its last wave, its nodes done, is resumed to that settle: it
// succeeds only once the cluster was healthy for the settle.
func TestResumeEndsTheLastSettle(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, drainAndUncordon)
		degradeAt(t, c, nodes, "drain", "db-3", time.Hour)
		store := &MemoryStore{}
		e.Store = store
		req := acmeUpgrade(c, acmeImage(t, d))
		req.MaxPause = 5 * time.Minute
		rec, err := runAll(t, e, req)
		if paused, ok := errors.AsType[*PausedError](err); !ok || paused.At != "after db-3" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		unlock := c.Lock()
		setHealthy(nodes, true)
		unlock()
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		e2.Say, e2.Warn = out.say, out.say
		req.Resume = rec
		start := time.Now()
		rec, err = resumeIn(t.Context(), e2, req)
		if err != nil || rec.State != Succeeded || rec.Settling != nil {
			t.Fatalf("resume: %v, %s, settling %q\n%s", err, rec.State, rec.Settling, out)
		}
		if took := time.Since(start); took != time.Minute {
			t.Errorf("the resume succeeded after %v, want after a settle of a minute\n%s", took, out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1", "db-2", "db-3"}) {
			t.Errorf("reboots %q", got)
		}
		if !out.has("run: resumed in its settle after db-3; settling first") {
			t.Errorf("lines:\n%s", out)
		}
	})
}

// A gate's timeout in a phase that pauses on one pauses the run before the node's hold, and the
// phase runs again once health settled; pauses longer than MaxPause in all stop the run Paused
// with the gate's last answer.
func TestGateTimeoutPauses(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`], "timeout": "1m", "onTimeout": "pause"}}`)
		nodes[1].Script = map[string][]string{"quorum": {"DENIED LAGGING behind"}}
		go func() {
			time.Sleep(4 * time.Minute)
			unlock := c.Lock()
			defer unlock()
			nodes[1].Script = nil
		}()
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !out.has("run: paused: GateTimeout at a safe point (before db-1's hold); resumes 1m after the cluster is healthy") || !out.has("run: resumed") {
			t.Errorf("lines:\n%s", out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) {
			t.Errorf("reboots %q", got)
		}

		c, nodes, e, out, d = pauseLab(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`], "timeout": "1m", "onTimeout": "pause"}}`)
		nodes[1].Script = map[string][]string{"quorum": {"DENIED LAGGING behind"}}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.MaxPause = 5 * time.Minute
		rec, err := runAll(t, e, req)
		if paused, ok := errors.AsType[*PausedError](err); !ok || paused.At != "before db-1's hold" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		want := HealthObservation{Result: "DENIED", Reason: "acmedb/LAGGING", Message: "behind"}
		if rec.State != Paused || rec.Reason != PausedGateTimeout || rec.Health == nil || rec.Health.Result != want.Result || rec.Health.Reason != want.Reason || rec.Health.Message != want.Message {
			t.Errorf("record %s %s %+v", rec.State, rec.Reason, rec.Health)
		}
		if len(reboots(c)) != 0 || len(callsOf(c, "drain")) != 0 {
			t.Errorf("events %q", c.Events())
		}
	})
}

// expectingDrain is drainAndUncordon whose hold expects the target's degradation for the limit.
func expectingDrain(limit string) string {
	return `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}],
		"expectDegraded": {"when": "facts.down == [target.name]", "for": "` + limit + `"}},
	"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true}]}}`
}

// A degradation the phase expects does not pause the run: the trail says each use, and the
// cluster settles after the node before the next.
func TestExpectedDegradation(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, expectingDrain("15m"))
		degradeAt(t, c, nodes, "drain", "db-1", 2*time.Minute)
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d))); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if out.index("run: paused") >= 0 || out.index("cluster: health DENIED") >= 0 {
			t.Errorf("the expected degradation paused the run:\n%s", out)
		}
		if !out.has("db-1: expected degradation: facts.healthy, 10s of 15m") {
			t.Errorf("lines:\n%s", out)
		}
		drained := out.when(`db-1: beforeReboot action drain on db-1: OK ""`)
		if waited := out.when("db-2: rebooting into acme-2").Sub(drained); waited < 3*time.Minute {
			t.Errorf("db-2 rebooted %v after db-1's drain, want after the degradation's 2m and a minute", waited)
		}
	})
}

// A degradation that outlasts the phase's limit pauses the run as any other.
func TestExpectedDegradationOutlasted(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, expectingDrain("1m"))
		degradeAt(t, c, nodes, "drain", "db-1", 3*time.Minute)
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d))); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !out.has("run: paused: ClusterDegraded at a safe point (after db-1); resumes 1m after the cluster is healthy") || !out.has("run: resumed") {
			t.Errorf("lines:\n%s", out)
		}
	})
}

// stopAtStore ends the run's context once it saved the node at the step.
type stopAtStore struct {
	MemoryStore
	node, step string
	cancel     context.CancelFunc
}

func (s *stopAtStore) Save(ctx context.Context, rec *Record, version string) (string, error) {
	v, err := s.MemoryStore.Save(ctx, rec, version)
	if len(rec.Plan) > 0 {
		if nr := rec.Plan[0].Nodes[s.node]; nr != nil && nr.Step == s.step {
			s.cancel()
		}
	}
	return v, err
}

// unsentReboot is a cluster whose node's next call after its reboot was dispatched is stopped
// before it leaves the client, as a stop that comes then.
type unsentReboot struct {
	c *simnode.Cluster
	MemoryStore
	node   string
	cancel context.CancelFunc
	mu     sync.Mutex
	armed  bool
}

func (u *unsentReboot) Save(ctx context.Context, rec *Record, version string) (string, error) {
	if len(rec.Plan) > 0 {
		if nr := rec.Plan[0].Nodes[u.node]; nr != nil && nr.Step == "ensure-rebooted" {
			u.mu.Lock()
			u.armed = true
			u.mu.Unlock()
		}
	}
	return u.MemoryStore.Save(ctx, rec, version)
}

func (u *unsentReboot) Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
	u.mu.Lock()
	armed := u.armed && node == u.node
	u.armed = u.armed && !armed
	u.mu.Unlock()
	if armed {
		u.cancel()
		return flavor.Named(node, client.Unsent(ctx.Err()))
	}
	return u.c.Call(ctx, node, fn)
}

func (u *unsentReboot) Cluster() flavor.Cluster { return u.c.Cluster() }

func (u *unsentReboot) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return flavor.ViaFirst(ctx, u.Call, names, next, fn)
}

// A stop that keeps the reboot from leaving the client undoes the activation, as one before the
// reboot's dispatch does.
func TestStopBeforeTheRebootIsSent(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, drainAndUncordon)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		u := &unsentReboot{c: c, node: "db-1", cancel: cancel}
		e.Nodes, e.Store = u, u
		if _, err := runIn(ctx, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err == nil {
			t.Fatalf("the stopped run passed\n%s", out)
		}
		events := c.Events()
		deactivated := slices.Index(events, "deactivate db-1")
		uncordon := slices.IndexFunc(events, func(e string) bool { return strings.HasPrefix(e, "hook uncordon on db-1") })
		if deactivated < 0 || uncordon < deactivated || len(reboots(c)) != 0 {
			t.Errorf("events %q, want the activation undone before the uncordon, and no reboot", events)
		}
	})
}

// A stop after the image's activation and before the reboot undoes the activation before the
// node's release, so no reboot the run does not hold boots the image; the image stays staged.
func TestStopAfterActivationDeactivates(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, drainAndUncordon)
		nodes := acmeNodes(3, "")
		c, e, out := acmeLab(t, d, nodes...)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e.Store = &stopAtStore{node: "db-1", step: "ensure-rebooted", cancel: cancel}
		if _, err := runIn(ctx, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err == nil {
			t.Fatalf("the stopped run passed\n%s", out)
		}
		events := c.Events()
		activated, deactivated := slices.Index(events, "activate db-1"), slices.Index(events, "deactivate db-1")
		uncordon := slices.IndexFunc(events, func(e string) bool { return strings.HasPrefix(e, "hook uncordon on db-1") })
		if activated < 0 || deactivated < activated || uncordon < deactivated || len(reboots(c)) != 0 {
			t.Errorf("events %q, want the activation undone before the uncordon, and no reboot", events)
		}
		unlock := c.Lock()
		active := nodes[0].Active
		unlock()
		if nr := e.Record().Plan[0].Nodes["db-1"]; active || nr.State != Staged || nr.Held {
			t.Errorf("db-1 active %v, record %+v", active, nr)
		}
	})
}

// A resume finds a trial the node rolled back at its deadline while the run did not run, records
// it so, and delivers the node again.
func TestResumeAfterTheNodeRolledBack(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"delivered": {"gates": [{"hook": "caught-up", "on": "target"}]}}`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		store := &MemoryStore{}
		e.Store = store
		// The run ends while db-1's config is on trial, as a crash would.
		ctx, crash := context.WithCancelCause(t.Context())
		c.OnCall = func(hook, _ string) {
			if hook == "caught-up" {
				crash(ErrFenced)
			}
		}
		names := c.Cluster().NodeNames()
		req := Request{Kind: KindDeliver, Nodes: names, Named: names, All: names, Try: 5 * time.Minute}
		rec, err := runIn(ctx, e, req)
		if err == nil || rec.Plan[0].Nodes["db-1"].Trial == nil {
			t.Fatalf("err = %v, db-1 %+v\n%s", err, rec.Plan[0].Nodes["db-1"], out)
		}
		unlock := c.Lock()
		c.OnCall = nil
		unlock()
		time.Sleep(6 * time.Minute)
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		e2.Say, e2.Warn = out.say, out.say
		req.Resume = rec
		if rec, err = resumeIn(t.Context(), e2, req); err != nil || rec.State != Succeeded {
			t.Fatalf("resume: %v\n%s", err, out)
		}
		if !out.has("db-1: config v2 was rolled back by the node before the run confirmed it") {
			t.Errorf("lines:\n%s", out)
		}
		applied := 0
		for _, ev := range c.Events() {
			if ev == "apply db-1 on trial" {
				applied++
			}
		}
		if applied != 2 || !slices.Contains(c.Events(), "confirm db-1") {
			t.Errorf("events %q, want db-1 delivered again and confirmed", c.Events())
		}
	})
}

// A paused run whose nodes now get newer config is not resumed: the command run again without
// --resume plans afresh.
func TestResumeOfAPausedRunRefusesNewerConfig(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, `"phases": {"delivered": {"gates": [{"hook": "caught-up", "on": "target"}]}}`)
		degradeAt(t, c, nodes, "caught-up", "db-1", time.Hour)
		store := &MemoryStore{}
		e.Store = store
		names := c.Cluster().NodeNames()
		req := Request{Kind: KindDeliver, Nodes: names, Named: names, All: names, MaxPause: time.Minute}
		rec, err := runAll(t, e, req)
		if _, ok := errors.AsType[*PausedError](err); !ok || rec.State != Paused {
			t.Fatalf("err = %v, state %s\n%s", err, rec.State, out)
		}
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store, e2.FrontEnd = c, c.Dial, store, v3FrontEnd{}
		req.Resume = rec
		_, err = resumeIn(t.Context(), e2, req)
		if err == nil || !strings.Contains(err.Error(), "db-1 gets config v3 now, and run "+rec.ID+" recorded config v2; rerun without --resume to plan afresh") {
			t.Errorf("err = %v", err)
		}
	})
}

// A degradation while db-2 pulls its image pauses the run before db-2's hold: db-2 is not drained
// until the run resumed.
func TestPauseBeforeHold(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, drainAndUncordon)
		nodes[1].Pull = 30 * time.Second
		c.OnEvent = func(ev simnode.Event) {
			if ev.Kind != simnode.KindPull || ev.Node != "db-2" {
				return
			}
			c.OnEvent = nil
			degradeAt(t, c, nodes, "health", "db-1", 2*time.Minute)
		}
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d))); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		pause := out.index("run: paused: ClusterDegraded at a safe point (before db-2's hold)")
		resumed, drained := out.index("run: resumed"), out.index("db-2: beforeReboot action drain")
		if pause < 0 || resumed < pause || drained < resumed {
			t.Errorf("pause at %d, resumed at %d, db-2 drained at %d; lines:\n%s", pause, resumed, drained, out)
		}
	})
}

// A stop requested during a pause ends the run at once, Stopped at the pause's safe point.
func TestStopDuringAPause(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, drainAndUncordon)
		degradeAt(t, c, nodes, "drain", "db-1", time.Hour)
		s := NewStopper()
		e.Say = func(format string, args ...any) {
			out.say(format, args...)
			if strings.HasPrefix(fmt.Sprintf(format, args...), "run: paused") {
				s.Stop()
			}
		}
		start := time.Now()
		rec, err := runIn(WithStopper(t.Context(), s), e, acmeUpgrade(c, acmeImage(t, d)))
		stopped, ok := errors.AsType[*StoppedError](err)
		if !ok || stopped.Error() != "stopped "+rec.ID+" after db-1" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if rec.State != Stopped || rec.Reason != "requested" || rec.Health != nil {
			t.Errorf("record %s %s %+v", rec.State, rec.Reason, rec.Health)
		}
		if took := time.Since(start); took > 2*time.Minute {
			t.Errorf("the run stopped after %v", took)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) {
			t.Errorf("reboots %q", got)
		}
	})
}

// Without cluster health, a gate's timeout in a phase that pauses runs the phase again at once,
// until MaxPause, without a pause to wait in.
func TestGateTimeoutWithoutHealth(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`], "timeout": "1m", "onTimeout": "pause"}}`)
		nodes := acmeNodes(3, "")
		nodes[1].Script = map[string][]string{"quorum": {"DENIED LAGGING behind"}}
		c, e, out := acmeLab(t, d, nodes...)
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.MaxPause = 3 * time.Minute
		rec, err := runAll(t, e, req)
		if _, ok := errors.AsType[*PausedError](err); !ok || rec.State != Paused || rec.Reason != PausedGateTimeout {
			t.Fatalf("err = %v, record %s %s\n%s", err, rec.State, rec.Reason, out)
		}
		if strings.Contains(out.String(), "run: paused") || strings.Contains(out.String(), "run: resumed") ||
			!out.has(`run: GateTimeout before db-1's hold: DENIED acmedb/LAGGING "behind"; running the phase again`) {
			t.Errorf("lines:\n%s", out)
		}
	})
}

// A node whose activation a stop could not undo stays held, and says why.
func TestStopAfterActivationUndoFails(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, drainAndUncordon)
		nodes := acmeNodes(3, "")
		nodes[0].DeactivateFails = true
		c, e, out := acmeLab(t, d, nodes...)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e.Store = &stopAtStore{node: "db-1", step: "ensure-rebooted", cancel: cancel}
		_, err := runIn(ctx, e, acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if err == nil || !strings.Contains(err.Error(), "db-1: acme-2 boots next and the run could not undo that: ") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if nr := e.Record().Plan[0].Nodes["db-1"]; !nr.Held || len(callsOf(c, "uncordon")) != 0 {
			t.Errorf("db-1 %+v, uncordon calls %q", nr, callsOf(c, "uncordon"))
		}
	})
}

// A delivery that stops at its first trial neither settles after it nor pauses with it open,
// however the cluster's health is.
func TestUntilDeliverDoesNotPause(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, _ := pauseLab(t, `"phases": {"beforeDelivery": {"gates": [{"hook": "gate", "on": "target"}]}}`)
		degradeAt(t, c, nodes, "gate", "db-1", time.Hour)
		names := c.Cluster().NodeNames()
		rec, err := runAll(t, e, Request{Kind: KindDeliver, Nodes: names, Named: names, All: names, Until: UntilDeliver})
		if err != nil || rec.State != Stopped || rec.Reason != "until" {
			t.Fatalf("%v, record %s %s\n%s", err, rec.State, rec.Reason, out)
		}
		if out.index("run: paused") >= 0 || !slices.Contains(c.Events(), "apply db-1 on trial") || slices.Contains(c.Events(), "apply db-2 on trial") {
			t.Errorf("events %q; lines:\n%s", c.Events(), out)
		}
	})
}

// While the run settles after a wave, health hooks follow the roles as they change: a leader that
// moved during the wave is asked, not the node that led before.
func TestSettleFollowsChangedRoles(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"health": {"cluster": [{"hook": "health", "on": {"anyOf": "role.leader"}}], "settle": "1m", "interval": "10s"}, `+drainAndUncordon)
		nodes := acmeNodes(3, "db-2")
		setHealthy(nodes, true)
		c, e, out := acmeLab(t, d, nodes...)
		c.OnCall = func(hook, node string) {
			if hook == "drain" && node == "db-1" {
				nodes[0].Facts["leader"], nodes[1].Facts["leader"] = true, false
				nodes[1].Script = map[string][]string{"health": {"RETRY 1s not the leader"}}
			}
		}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.MaxPause = 5 * time.Minute
		if rec, err := runAll(t, e, req); err != nil || rec.State != Succeeded {
			t.Fatalf("%v\n%s", err, out)
		}
	})
}

// A rollback a stop interrupted after its activation leaves the image staged, which its resume
// activates again rather than rolling back once more, which the node refuses then.
func TestRollbackResumesAfterAnUndoneActivation(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, drainAndUncordon)
		nodes := acmeNodes(3, "")
		for _, n := range nodes {
			n.Previous = root(2)
		}
		c, e, out := acmeLab(t, d, nodes...)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		store := &stopAtStore{node: "db-1", step: "ensure-rebooted", cancel: cancel}
		e.Store = store
		req := Request{Kind: KindRollback, Nodes: []string{"db-1"}, Named: []string{"db-1"}, All: c.Cluster().NodeNames()}
		rec, err := runIn(ctx, e, req)
		if err == nil || !slices.Contains(c.Events(), "deactivate db-1") {
			t.Fatalf("err = %v, events %q\n%s", err, c.Events(), out)
		}
		store.node = ""
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		e2.Say, e2.Warn = out.say, out.say
		req.Resume = rec
		if rec, err = resumeIn(t.Context(), e2, req); err != nil || rec.State != Succeeded {
			t.Fatalf("resume: %v\n%s", err, out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) || !slices.Contains(c.Events(), "activate db-1") {
			t.Errorf("events %q", c.Events())
		}
	})
}

// readyPause is a ready gate that pauses the run once it outlasts its timeout.
const readyPause = `"phases": {"ready": {"gates": [{"hook": "caught-up", "on": "target"}], "timeout": "1m", "onTimeout": "pause"}}`

// A ready gate's timeout in a ready phase that pauses on one pauses the run at the node's ready
// gate, with the node held on its new image, and asks the gates again once health settled.
func TestReadyGateTimeoutPauses(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, readyPause)
		nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
		go func() {
			time.Sleep(4 * time.Minute)
			unlock := c.Lock()
			defer unlock()
			nodes[0].Script = nil
		}()
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !out.has("run: paused: GateTimeout at a safe point (at db-1's ready gate); resumes 1m after the cluster is healthy") || !out.has("run: resumed") {
			t.Errorf("lines:\n%s", out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) {
			t.Errorf("reboots %q", got)
		}
	})
}

// Pauses at a ready gate longer than MaxPause stop the run Paused with the gate's last answer and
// the node held on its new image; --resume waits for its ready gates again, without a reboot.
func TestReadyGatePauseStopsAndResumeContinues(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, readyPause)
		nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
		store := &MemoryStore{}
		e.Store = store
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.MaxPause = 5 * time.Minute
		rec, err := runAll(t, e, req)
		if paused, ok := errors.AsType[*PausedError](err); !ok || paused.At != "at db-1's ready gate" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if rec.State != Paused || rec.Reason != PausedGateTimeout || rec.Health == nil || rec.Health.Result != "DENIED" || rec.Health.Reason != "acmedb/LAGGING" {
			t.Errorf("record %s %s %+v", rec.State, rec.Reason, rec.Health)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) {
			t.Errorf("reboots %q", got)
		}
		unlock := c.Lock()
		nodes[0].Script = nil
		unlock()
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial, e2.Store = c, c.Dial, store
		e2.Say, e2.Warn = out.say, out.say
		req.Resume = rec
		rec, err = resumeIn(t.Context(), e2, req)
		if err != nil || rec.State != Succeeded {
			t.Fatalf("resume: %v, %s\n%s", err, rec.State, out)
		}
		if got := reboots(c); !slices.Equal(got, []string{"db-1"}) {
			t.Errorf("reboots after the resume %q", got)
		}
	})
}

// A pause at a ready gate that outlasts MaxPause keeps the gate's answer, which paused the run,
// in the record and the error, though cluster health degraded during the pause.
func TestReadyGatePauseKeepsTheGateAnswer(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, readyPause)
		nodes[0].Script = map[string][]string{"caught-up": {"DENIED LAGGING behind"}}
		degradeAt(t, c, nodes, "caught-up", "db-1", time.Hour)
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.MaxPause = 5 * time.Minute
		rec, err := runAll(t, e, req)
		paused, ok := errors.AsType[*PausedError](err)
		if !ok {
			t.Fatalf("err = %v\n%s", err, out)
		}
		for what, h := range map[string]*HealthObservation{"record": rec.Health, "error": &paused.Health} {
			if h == nil || h.Result != "DENIED" || h.Reason != "acmedb/LAGGING" || h.Message != "behind" {
				t.Errorf("the %s's health %+v, want the gate's DENIED acmedb/LAGGING", what, h)
			}
		}
		if rec.Reason != PausedGateTimeout {
			t.Errorf("reason %q", rec.Reason)
		}
	})
}

// A ready gate whose RETRY asks for a look after the ready phase's timeout, and after the wait's
// --timeout, pauses the run at the phase's timeout rather than failing it at --timeout.
func TestReadyGateRetryPastTheTimeoutPauses(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, d := pauseLab(t, readyPause)
		nodes[0].Script = map[string][]string{"caught-up": {"RETRY 120s still catching up"}}
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.Timeout, req.MaxPause = 90*time.Second, 5*time.Minute
		rec, err := runAll(t, e, req)
		if paused, ok := errors.AsType[*PausedError](err); !ok || paused.At != "at db-1's ready gate" {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if rec.State != Paused || rec.Reason != PausedGateTimeout || rec.Health == nil || rec.Health.Result != "RETRY" {
			t.Errorf("record %s %s %+v", rec.State, rec.Reason, rec.Health)
		}
		if !out.has("run: paused: GateTimeout at a safe point (at db-1's ready gate); resumes 1m after the cluster is healthy") {
			t.Errorf("lines:\n%s", out)
		}
	})
}

// A delivery to nodes that run the config already changes none of them, so it does not settle:
// it ends at once. Once one node needs the config, the run settles before that node and after its
// wave alone.
func TestDeliverySettlesOnlyAroundChanges(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c, nodes, e, out, _ := pauseLab(t, drainAndUncordon)
		for _, n := range nodes {
			n.Version = "v2"
		}
		start := time.Now()
		req := Request{Kind: KindDeliver, Nodes: c.Cluster().NodeNames(), All: c.Cluster().NodeNames()}
		if rec, err := runAll(t, e, req); err != nil || rec.State != Succeeded {
			t.Fatalf("%v\n%s", err, out)
		}
		if took := time.Since(start); took != 0 || out.has("cluster: settle 1m: OK") {
			t.Errorf("a delivery that changes nothing took %v:\n%s", took, out)
		}
		for _, name := range []string{"db-1", "db-2", "db-3"} {
			if !out.has(name + " runs config v2 already") {
				t.Errorf("no line that %s runs the config already:\n%s", name, out)
			}
		}

		_, nodes, e, out, _ = pauseLab(t, drainAndUncordon)
		for _, n := range nodes {
			n.Version = "v2"
		}
		nodes[1].Version = "v1"
		start = time.Now()
		if rec, err := runAll(t, e, req); err != nil || rec.State != Succeeded {
			t.Fatalf("%v\n%s", err, out)
		}
		settles := 0
		for _, l := range out.all {
			if strings.HasPrefix(l, "cluster: settle 1m") {
				settles++
			}
		}
		if took := time.Since(start); settles != 2 || took < 2*time.Minute {
			t.Errorf("a delivery to db-2 alone settled %d times in %v, want twice, before and after db-2:\n%s", settles, took, out)
		}
	})
}
