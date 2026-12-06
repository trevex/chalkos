package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// The built-in invariants, which a scenario's Disable turns off by name.
const (
	// Progress holds when a run that is neither ended nor Paused changes something at least once
	// per Stall: its record, a node, or a line of a new kind in its trail. A run that breaks it is
	// stopped.
	Progress = "progress"
	// Terminates holds when every run ends, or stops Paused, within Horizon of its start. A run
	// that breaks it is stopped.
	Terminates = "terminates"
	// Deadlock holds when the simulation never blocks with nothing left to wake it.
	Deadlock = "deadlock"
	// MaxUnavailable holds when the nodes a run has taken at once, from its hold's first action
	// until it is up again (Holding, Activating or Rebooting), are of one wave. A node that is up
	// and only waits for its release does not count: a resume walks the steps of the nodes it
	// finished again, releasing them once more, which the nodes answer from their replays.
	MaxUnavailable = "maxUnavailable"
	// DeadExecutors holds when no request reaches a node from an executor after its crash.
	DeadExecutors = "deadExecutors"
	// NoOrphanHolds holds when, once every run ended, each node with an activated image that did
	// not boot, an open config trial, or that the model's HoldState holds, is named in a run's
	// record: in its nodes, not Done, or in what it left Open.
	NoOrphanHolds = "noOrphanHolds"
	// Fences holds when the side effects each node accepts carry fences of generations that
	// never go down: no executor's side effect is accepted after the node accepted a newer
	// fence.
	Fences = "fences"
)

var builtins = []string{Progress, Terminates, Deadlock, MaxUnavailable, DeadExecutors, NoOrphanHolds, Fences}

// The defaults of a scenario's Stall and Horizon.
const (
	DefaultStall   = time.Hour
	DefaultHorizon = 48 * time.Hour
)

// broke reports a built-in invariant's break, unless the scenario disabled it.
func (rt *runtime) broke(name, format string, args ...any) {
	if _, off := rt.sc.Disable[name]; off {
		return
	}
	rt.problem("invariant %s: %s", name, fmt.Sprintf(format, args...))
}

// runWatch is what the progress watchdog knows of a run.
type runWatch struct {
	mu    sync.Mutex
	last  time.Time
	state engine.RunState
	// kinds are the kinds of lines the run said, digits replaced.
	kinds map[string]bool
	line  string
}

// touch notes a change of the run.
func (w *runWatch) touch() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = time.Now()
}

var digits = regexp.MustCompile(`[0-9]+`)

// said notes a line of the run's trail, a change when its kind is new.
func (w *runWatch) said(line string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.line = line
	if kind := digits.ReplaceAllString(line, "#"); !w.kinds[kind] {
		w.kinds[kind] = true
		w.last = time.Now()
	}
}

// watchRun checks that run r, started at start, changes something every Stall and ends within
// Horizon; it stops a run that does neither by cancelling it, and ends with done.
func (rt *runtime) watchRun(r Run, w *runWatch, start time.Time, cancel context.CancelFunc, done <-chan struct{}) {
	stall, horizon := orDefault(rt.sc.Stall, DefaultStall), orDefault(rt.sc.Horizon, DefaultHorizon)
	for {
		w.mu.Lock()
		next := min(w.last.Add(stall).Sub(start), horizon)
		w.mu.Unlock()
		timer := time.NewTimer(time.Until(start.Add(next)))
		select {
		case <-done:
			timer.Stop()
			return
		case <-timer.C:
		}
		now := time.Now()
		w.mu.Lock()
		last, state, line := w.last, w.state, w.line
		if state == engine.Paused {
			// A pause waits for health; it is no stall.
			w.last = now
		}
		w.mu.Unlock()
		switch {
		case now.Sub(start) >= horizon:
			rt.broke(Terminates, "run %s did not end within %v of its start", r.Name, horizon)
			cancel()
			return
		case state != engine.Paused && now.Sub(last) >= stall:
			rt.broke(Progress, "run %s changed nothing for %v, since +%v; its last line: %q", r.Name, stall, last.Sub(epoch), line)
			if _, off := rt.sc.Disable[Progress]; !off {
				cancel()
				return
			}
			// Disabled, the watchdog looks again a stall later.
			w.touch()
		}
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// same reports whether two records are alike but for when they were saved and their trail's
// summary, which change with every line.
func same(a, b *engine.Record) bool {
	if a == nil || b == nil {
		return a == b
	}
	strip := func(r *engine.Record) []byte {
		c := *r
		c.Updated, c.Trail = time.Time{}, engine.TrailSummary{}
		data, _ := json.Marshal(c)
		return data
	}
	return bytes.Equal(strip(a), strip(b))
}

// taken checks MaxUnavailable over a saved record: the nodes the run has taken are of one wave.
func (rt *runtime) taken(run string, rec *engine.Record) {
	for _, st := range rec.Plan {
		waves := map[int]bool{}
		var nodes []string
		for k, wave := range st.Waves {
			for _, name := range wave {
				n := st.Nodes[name]
				if n != nil && (n.State == engine.Holding || n.State == engine.Activating || n.State == engine.Rebooting) {
					waves[k+1] = true
					nodes = append(nodes, name)
				}
			}
		}
		if len(waves) > 1 {
			rt.broke(MaxUnavailable, "run %s has taken %s at once, of waves %v of stage %s, at +%v", run, strings.Join(nodes, ", "), sortedKeys(waves), st.Stage, time.Since(epoch))
		}
	}
}

func sortedKeys(m map[int]bool) []int {
	var ks []int
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// fenced checks Fences over an event of cluster, whose lock is held.
func (rt *runtime) fenced(cluster string, e simnode.Event) {
	if e.Fence == 0 {
		return
	}
	rt.mu.Lock()
	key := [2]string{cluster, e.Node}
	last := rt.fences[key]
	rt.fences[key] = max(last, e.Fence)
	rt.mu.Unlock()
	if e.Fence < last {
		rt.broke(Fences, "%s accepted %q of executor %s with fence generation %d, after one of generation %d", e.Node, e, e.Executor, e.Fence, last)
	}
}

// dead checks DeadExecutors over an event of cluster, whose lock is held.
func (rt *runtime) dead(cluster string, e simnode.Event) {
	rt.mu.Lock()
	key := [2]string{cluster, e.Executor}
	switch {
	case e.Kind == simnode.KindCrash:
		rt.crashed[key] = true
		rt.mu.Unlock()
	case e.Kind == simnode.KindRequest && rt.crashed[key]:
		rt.mu.Unlock()
		rt.broke(DeadExecutors, "%s reached %s from executor %s after its crash", e.Procedure, e.Node, e.Executor)
	default:
		rt.mu.Unlock()
	}
}

// orphans checks NoOrphanHolds once every run ended.
func (rt *runtime) orphans() {
	rt.mu.Lock()
	records := map[string][]*engine.Record{}
	for _, r := range rt.sc.runs() {
		if rec := rt.res.records[r.Name]; rec != nil {
			records[r.Cluster] = append(records[r.Cluster], rec)
		}
	}
	rt.mu.Unlock()
	for _, c := range rt.sc.Clusters {
		cl := rt.clusters[c.Name]
		unlock := cl.Lock()
		for _, name := range slices.Sorted(maps.Keys(cl.Nodes)) {
			n := cl.Nodes[name]
			var why []string
			if n.Active {
				why = append(why, "an activated image that did not boot")
			}
			if n.Trial() {
				why = append(why, "an open config trial")
			}
			if rt.w.model != nil && rt.w.model.m.HoldState != "" {
				held, err := rt.w.model.holds("model.holdState", rt.vars(c.Name, name, "", nil))
				if err != nil {
					rt.problem("%v, on %s", err, name)
				} else if held {
					why = append(why, "a hold the model's holdState sees")
				}
			}
			if len(why) > 0 && !named(records[c.Name], name) {
				rt.broke(NoOrphanHolds, "%s is left with %s, and no run's record names it", name, strings.Join(why, " and "))
			}
		}
		unlock()
	}
}

// named reports whether one of the records names node: in its nodes, not Done, or in Open.
func named(records []*engine.Record, node string) bool {
	for _, rec := range records {
		for _, st := range rec.Plan {
			if n := st.Nodes[node]; n != nil && n.State != engine.Done && n.State != engine.Pending && n.State != "" {
				return true
			}
		}
		if slices.ContainsFunc(rec.Open, func(o string) bool { return strings.HasPrefix(o, node+":") || strings.Contains(o, " "+node) }) {
			return true
		}
	}
	return false
}

// bubble runs f in a synctest bubble of t and gives a deadlock of the bubble as an error, with
// the stacks of the bubble's goroutines that run the engine or the simulation.
func bubble(t *testing.T, f func(t *testing.T)) (err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		if msg := fmt.Sprint(p); strings.HasPrefix(msg, "deadlock") {
			err = fmt.Errorf("%s:\n%s", msg, stacks())
			return
		}
		panic(p)
	}()
	synctest.Test(t, f)
	return nil
}

// stacks are the goroutines' stacks that have a frame of the engine, the simulation or the
// simulated nodes, each cut to those frames.
func stacks() string {
	buf := make([]byte, 1<<20)
	buf = buf[:goruntime.Stack(buf, true)]
	var out []string
	for g := range strings.SplitSeq(string(buf), "\n\n") {
		lines := strings.Split(g, "\n")
		var keep []string
		for i := 1; i+1 < len(lines); i += 2 {
			if strings.Contains(lines[i], "pkg/sdk/engine") || strings.Contains(lines[i], "pkg/sdk/simnode") {
				keep = append(keep, "  "+lines[i], "  "+lines[i+1])
			}
		}
		if len(keep) > 0 {
			out = append(out, lines[0]+"\n"+strings.Join(keep, "\n"))
		}
	}
	return strings.Join(out, "\n")
}
