package engine

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/sdk/engine/enginetest"
	"github.com/trevex/chalkos/pkg/testwait"
)

// drainAndUncordon are a hold's drain and the completion action that undoes it.
const drainAndUncordon = `"phases": {"beforeReboot": {"actions": [{"hook": "drain", "on": "target"}]},
	"afterReboot": {"actions": [{"hook": "uncordon", "on": "target", "completion": true}]}}`

// pauseLab is acmeLab of three healthy nodes whose descriptor has clusterHealth and the fields
// given, with the time each line was said.
func pauseLab(t *testing.T, fields string) (*enginetest.Cluster, []*enginetest.Node, *Engine, *timedLines, []byte) {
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
func degradeAt(t *testing.T, c *enginetest.Cluster, nodes []*enginetest.Node, hookName, node string, how time.Duration) {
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
		if err == nil || err.Error() != `lab: cluster health DENIED acmedb/LAGGING "db-3 behind"; the run starts on a healthy cluster, or with --allow-degraded=<why> to start anyway` {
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

// The cluster settles before the first node and after each: the first reboot comes a minute of
// health after the start, and each other after a look after the node before.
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
		if at[0] != time.Minute || at[1]-at[0] != 10*time.Second || at[2]-at[1] != 10*time.Second {
			t.Errorf("reboots at %v, want 1m, then each 10s after the one before", at)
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
