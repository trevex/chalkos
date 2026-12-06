package sim

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simrand"
)

// ExploreSpec makes a scenario an exploration: each seed injects faults at the rates of Faults,
// each decision keyed by the seed and a stable name of its point, so the order of goroutines does
// not change it. An exploration checks invariants, not expectations.
type ExploreSpec struct {
	// Seeds are the seeds a check runs, as "1-64".
	Seeds string `yaml:"seeds,omitempty" json:"seeds,omitempty"`
	// Schedules runs each seed that many times and compares the histories: different histories
	// of one outcome are reported as schedule-sensitive, different outcomes fail.
	Schedules int `yaml:"schedules,omitempty" json:"schedules,omitempty"`
	// Horizon replaces the scenario's.
	Horizon time.Duration `yaml:"horizon,omitempty" json:"horizon,omitempty"`
	Faults  FaultRates    `yaml:"faults,omitempty" json:"faults,omitzero"`
	// Only, when set, are the decisions that may fire, by key, as a shrunk failure keeps them.
	Only []string `yaml:"only,omitempty" json:"only,omitempty"`
	// CrashAt every adds a crash sweep: a run per side effect of a clean run, its executor
	// crashing right after the node took it and resumed after each wait of ResumeAfter.
	CrashAt     string          `yaml:"crashAt,omitempty" json:"crashAt,omitempty"`
	ResumeAfter []time.Duration `yaml:"resumeAfter,omitempty" json:"resumeAfter,omitempty"`
}

// FaultRates are the probabilities of the faults an exploration injects.
type FaultRates struct {
	// Down takes a node down for Lasting, per node and virtual minute.
	Down Rate `yaml:"down,omitempty" json:"down,omitzero"`
	// BootFails, FallsBack and BootHangs are per reboot.
	BootFails float64 `yaml:"bootFails,omitempty" json:"bootFails,omitempty"`
	FallsBack float64 `yaml:"fallsBack,omitempty" json:"fallsBack,omitempty"`
	BootHangs float64 `yaml:"bootHangs,omitempty" json:"bootHangs,omitempty"`
	// LoseAnswers is per side effect: the node took it, its answer is lost.
	LoseAnswers float64 `yaml:"loseAnswers,omitempty" json:"loseAnswers,omitempty"`
	// HookRetry, HookDenied, HookFailed and HookHang are per hook call a scenario does not script.
	HookRetry  float64 `yaml:"hookRetry,omitempty" json:"hookRetry,omitempty"`
	HookDenied float64 `yaml:"hookDenied,omitempty" json:"hookDenied,omitempty"`
	HookFailed float64 `yaml:"hookFailed,omitempty" json:"hookFailed,omitempty"`
	HookHang   float64 `yaml:"hookHang,omitempty" json:"hookHang,omitempty"`
	// HealthFlap degrades every cluster health hook for Lasting, per virtual minute.
	HealthFlap Rate `yaml:"healthFlap,omitempty" json:"healthFlap,omitzero"`
	// Crash crashes the executor of a side effect, per side effect, and resumes its run after
	// ResumeAfter.
	Crash CrashRate `yaml:"crash,omitempty" json:"crash,omitzero"`
}

// Rate is a probability and how long what it injects lasts, drawn from the range.
type Rate struct {
	Rate    float64         `yaml:"rate" json:"rate"`
	Lasting []time.Duration `yaml:"lasting,omitempty" json:"lasting,omitempty"`
}

// CrashRate is a probability of a crash and the range of the wait for its resume.
type CrashRate struct {
	Rate        float64         `yaml:"rate" json:"rate"`
	ResumeAfter []time.Duration `yaml:"resumeAfter,omitempty" json:"resumeAfter,omitempty"`
}

// span is a range of two durations as simrand draws it; one gives both ends, none zero.
func span(d []time.Duration) simrand.Range {
	switch len(d) {
	case 0:
		return simrand.Range{}
	case 1:
		return simrand.Range{Min: d[0], Max: d[0]}
	}
	return simrand.Range{Min: d[0], Max: d[1]}
}

// Seeds are the seeds from to to.
func Seeds(from, to uint64) []uint64 {
	var s []uint64
	for i := from; i <= to; i++ {
		s = append(s, i)
	}
	return s
}

// ParseSeeds reads "1-64", "7" or "1,5,9-12".
func ParseSeeds(text string) ([]uint64, error) {
	var seeds []uint64
	for part := range strings.SplitSeq(text, ",") {
		a, b, ranged := strings.Cut(strings.TrimSpace(part), "-")
		from, err := strconv.ParseUint(a, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("seeds %q: %q is not a seed", text, a)
		}
		to := from
		if ranged {
			if to, err = strconv.ParseUint(b, 10, 64); err != nil || to < from {
				return nil, fmt.Errorf("seeds %q: %q does not end a range from %d", text, b, from)
			}
		}
		seeds = append(seeds, Seeds(from, to)...)
	}
	return seeds, nil
}

// check validates an exploration's spec.
func (x *ExploreSpec) check(e *errs) {
	if x.Seeds != "" {
		if _, err := ParseSeeds(x.Seeds); err != nil {
			e.add("explore.seeds", "%v", err)
		}
	}
	f := x.Faults
	for name, p := range map[string]float64{"down": f.Down.Rate, "bootFails": f.BootFails, "fallsBack": f.FallsBack, "bootHangs": f.BootHangs,
		"loseAnswers": f.LoseAnswers, "hookRetry": f.HookRetry, "hookDenied": f.HookDenied, "hookFailed": f.HookFailed, "hookHang": f.HookHang,
		"healthFlap": f.HealthFlap.Rate, "crash": f.Crash.Rate} {
		if p < 0 || p > 1 {
			e.add("explore.faults."+name, "the rate %v is not from 0 to 1", p)
		}
	}
	for name, d := range map[string][]time.Duration{"down.lasting": f.Down.Lasting, "healthFlap.lasting": f.HealthFlap.Lasting, "crash.resumeAfter": f.Crash.ResumeAfter} {
		if len(d) > 2 || len(d) == 2 && d[1] < d[0] {
			e.add("explore.faults."+name, "takes a duration or a range [from, to]")
		}
	}
	if x.Schedules < 0 {
		e.add("explore.schedules", "is not negative")
	}
	if x.CrashAt != "" && x.CrashAt != "every" {
		e.add("explore.crashAt", "%q is not every", x.CrashAt)
	}
}

// exploring is a simulation's exploration: its seed, its rates, and the faults that fired.
type exploring struct {
	seed  uint64
	rates FaultRates
	// counts count the decision points of a kind, which key the next; fired are the faults that
	// fired, as "down db-5 at +17m for 4m12s"; crashes counts the crashes.
	counts  map[string]int
	fired   []string
	keys    []string
	crashes int
	// only, when set, are the decisions that may fire, by key: a shrink's.
	only map[string]bool
	// flapUntil is the end of a health flap.
	flapUntil time.Time
}

// decide draws whether the decision of key, the nth of its point, happens at rate. rt.mu is
// held.
func (x *exploring) decide(point string, rate float64) (string, bool) {
	if rate <= 0 {
		return "", false
	}
	x.counts[point]++
	key := fmt.Sprintf("%s#%d", point, x.counts[point])
	return key, simrand.Decide(x.seed, key) < rate && x.allowed(key)
}

// allowed reports whether the decision of key may fire.
func (x *exploring) allowed(key string) bool { return x.only == nil || x.only[key] }

// fire notes a fault that fired, by its decision's key. rt.mu is held.
func (x *exploring) fire(key, format string, args ...any) {
	x.keys = append(x.keys, key)
	x.fired = append(x.fired, fmt.Sprintf(format, args...)+fmt.Sprintf(" at +%v", time.Since(epoch)))
}

// injected is the answer an exploration injects into a hook call, if any.
func (rt *runtime) injected(call simnode.Call) (string, bool) {
	x := rt.explore
	if x == nil {
		return "", false
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.w.health[call.Hook] && time.Now().Before(x.flapUntil) {
		return "DENIED FLAP injected health flap", true
	}
	point := fmt.Sprintf("hook/%s/%s/for %s/attempt %d", call.Hook, call.Node, call.Target, call.Attempt)
	for _, f := range []struct {
		name, answer string
		rate         float64
	}{
		{"retry", "RETRY 5s injected", x.rates.HookRetry},
		{"denied", "DENIED INJECTED injected", x.rates.HookDenied},
		{"failed", "FAILED injected", x.rates.HookFailed},
		{"hang", "HANG", x.rates.HookHang},
	} {
		if key, ok := x.decide(point+"/"+f.name, f.rate); ok {
			x.fire(key, "hook %s on %s: %s", call.Hook, call.Node, f.answer)
			return f.answer, true
		}
	}
	return "", false
}

// sideEffects are the changes of a node that an executor makes.
var sideEffects = []simnode.Kind{simnode.KindStage, simnode.KindActivate, simnode.KindDeactivate, simnode.KindReboot, simnode.KindApply, simnode.KindConfirm, simnode.KindRollbackConfig}

// inject draws the faults of an event of cluster, whose lock is held: a reboot's boot faults,
// and a side effect's lost answer and crash.
func (rt *runtime) inject(cluster string, e simnode.Event) {
	x := rt.explore
	if x == nil || e.Node == "" {
		return
	}
	n := rt.clusters[cluster].Nodes[e.Node]
	rt.mu.Lock()
	if e.Kind == simnode.KindReboot {
		// The boot of the reboot comes after its event: the faults set now hold for it alone.
		for _, f := range []struct {
			name string
			rate float64
			flag *bool
		}{{"bootFails", x.rates.BootFails, &n.Unhealthy}, {"fallsBack", x.rates.FallsBack, &n.FallsBack}, {"bootHangs", x.rates.BootHangs, &n.BootHangs}} {
			key, ok := x.decide("reboot/"+e.Node+"/"+f.name, f.rate)
			*f.flag = ok
			if ok {
				x.fire(key, "%s of %s", f.name, e.Node)
			}
		}
	}
	isSide := slices.Contains(sideEffects, e.Kind) || e.Kind == simnode.KindHook && e.Fence > 0
	var crash *Run
	if isSide && e.Executor != "" {
		point := fmt.Sprintf("%s/%s", e.Kind, e.Node)
		if key, ok := x.decide(point+"/loseAnswers", x.rates.LoseAnswers); ok {
			n.LoseAnswers++
			x.fire(key, "lose the answer of %s", e)
		}
		if key, ok := x.decide(point+"/crash", x.rates.Crash.Rate); ok && x.crashes < 3 {
			if r, running := rt.runOf[[2]string{cluster, e.Executor}]; running {
				x.crashes++
				x.fire(key, "crash %s after %q", e.Executor, e)
				crash = &r
			}
		}
	}
	rt.mu.Unlock()
	if crash != nil {
		r := *crash
		rt.crash(r)
		rt.mu.Lock()
		wait := span(x.rates.Crash.ResumeAfter).Draw(x.seed, fmt.Sprintf("crash/%s#%d/resumeAfter", r.Name, x.crashes))
		resume := r
		resume.Name, resume.Resume, resume.At, resume.Executor = r.Name+"~resume", r.Name, Trigger{}, r.executor()
		resume.Stop, resume.Crash, resume.LeaseLapses = Trigger{}, Trigger{}, Trigger{}
		for rt.ctls[resume.Name] != nil {
			resume.Name += "~resume"
		}
		rt.ctls[resume.Name] = &runCtl{stopper: engine.NewStopper(), lease: &lease{}}
		rt.total++
		rt.mu.Unlock()
		rt.after(wait, action{do: func() { rt.start(resume) }})
	}
}

// tick draws, each virtual minute until the simulation ends, the faults of the minute: a node
// down, and a flap of cluster health.
func (rt *runtime) tick() *sync.WaitGroup {
	var wg sync.WaitGroup
	x := rt.explore
	if x == nil || x.rates.Down.Rate == 0 && x.rates.HealthFlap.Rate == 0 {
		return &wg
	}
	wg.Go(func() {
		for minute := 1; ; minute++ {
			select {
			case <-rt.done:
				return
			case <-time.After(time.Minute):
			}
			for _, c := range rt.sc.Clusters {
				cl := rt.clusters[c.Name]
				for _, name := range slices.Sorted(maps.Keys(cl.Nodes)) {
					key := fmt.Sprintf("minute/%d/%s/down", minute, name)
					if simrand.Decide(x.seed, key) >= x.rates.Down.Rate || !x.allowed(key) {
						continue
					}
					lasting := span(x.rates.Down.Lasting).Draw(x.seed, key+"/lasting")
					rt.mu.Lock()
					x.fire(key, "down %s for %v", name, lasting)
					rt.mu.Unlock()
					f := Fault{Node: name, Do: Down, Lasting: max(lasting, time.Second)}
					rt.do(action{cluster: c.Name, do: func() {
						if ms := rt.models[c.Name]; ms != nil {
							ms.faulted[name] = true
						}
						revert := fault(cl, f)
						rt.after(f.Lasting, action{cluster: c.Name, do: func() {
							if ms := rt.models[c.Name]; ms != nil {
								ms.faulted[name] = false
							}
							revert()
						}})
					}})
				}
			}
			key := fmt.Sprintf("minute/%d/healthFlap", minute)
			if simrand.Decide(x.seed, key) < x.rates.HealthFlap.Rate && x.allowed(key) {
				lasting := span(x.rates.HealthFlap.Lasting).Draw(x.seed, key+"/lasting")
				rt.mu.Lock()
				x.flapUntil = time.Now().Add(lasting)
				x.fire(key, "health flap for %v", lasting)
				rt.mu.Unlock()
			}
		}
	})
	return &wg
}

// outcome is what an exploration compares between schedules of a seed: the runs' end states
// and the problems.
func outcome(sc Scenario, r *Result, problems []string) string {
	var b strings.Builder
	for _, run := range r.runs {
		state := "never started"
		if rec := r.records[run]; rec != nil {
			state = string(rec.State)
		}
		fmt.Fprintf(&b, "run %s: %s\n", run, state)
	}
	for _, p := range problems {
		b.WriteString(p + "\n")
	}
	return b.String()
}

// history is the history the schedules of a seed compare: every event but requests, with its
// time.
func history(r *Result) string {
	var b strings.Builder
	for _, c := range r.clusters {
		for _, e := range r.history[c] {
			if e.Kind != simnode.KindRequest {
				fmt.Fprintf(&b, "+%v %s\n", e.At.Sub(epoch), e)
			}
		}
	}
	return b.String()
}

// Explore runs the exploration of the scenario: a parallel subtest "seed-N" for each seed, its
// Explore spec's when none are given. Each subtest fails with the invariants that broke and the
// faults that fired. With Schedules, each seed runs that many times: different histories of one
// outcome are logged as schedule-sensitive, different outcomes fail. Once every seed ran, a
// sometimes invariant of the model that held in no seed fails t. The scenario's expectations and
// golden are not checked.
func Explore(t *testing.T, sc Scenario, seeds ...uint64) {
	t.Helper()
	spec := sc.Explore
	if spec == nil {
		spec = &ExploreSpec{}
	}
	if len(seeds) == 0 {
		var err error
		if seeds, err = ParseSeeds(cmpOr(spec.Seeds, "1-64")); err != nil {
			t.Fatal(err)
		}
	}
	if spec.Horizon > 0 {
		sc.Horizon = spec.Horizon
	}
	sc.Expect, sc.Golden = nil, ""
	var mu sync.Mutex
	held := map[string]bool{}
	var names []string
	t.Run("seeds", func(t *testing.T) {
		for _, seed := range seeds {
			t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
				t.Parallel()
				var first, firstHistory string
				for schedule := range max(spec.Schedules, 1) {
					r, problems := simulateWith(t, sc, simOptions{seed: seed, explore: spec})
					mu.Lock()
					for name, ok := range r.Sometimes() {
						if !slices.Contains(names, name) {
							names = append(names, name)
						}
						held[name] = held[name] || ok
					}
					mu.Unlock()
					out, hist := outcome(sc, r, problems), history(r)
					if schedule == 0 {
						first, firstHistory = out, hist
						if len(problems) > 0 {
							t.Errorf("seed %d: %s\n  faults that fired: %s\n%s", seed, strings.Join(problems, "\n  "), strings.Join(r.faults, "; "), shrinkReport(t, sc, seed))
						}
						continue
					}
					switch {
					case out != first:
						t.Errorf("seed %d: schedule %d ends otherwise than schedule 1: the outcome depends on goroutine order:\n%s", seed, schedule+1, golden2(first, out))
					case hist != firstHistory:
						t.Logf("seed %d is schedule-sensitive: schedule %d has another history of the same outcome", seed, schedule+1)
					}
				}
			})
		}
	})
	for _, name := range names {
		if !held[name] {
			t.Errorf("sometimes %q: never in %d seeds", name, len(seeds))
		}
	}
	if spec.CrashAt == "every" {
		t.Run("crash-sweep", func(t *testing.T) { CrashSweep(t, sc, spec.ResumeAfter, nil) })
	}
}

// shrinkReport shrinks a failing seed and writes the shrunk scenario to
// testdata/failures/<name>-<seed>.yaml, and says what it kept and where it is.
func shrinkReport(t *testing.T, sc Scenario, seed uint64) string {
	shrunk, problems, ok := Shrink(t, sc, seed)
	if !ok {
		return "  shrinking: the seed did not fail again"
	}
	path := filepath.Join("testdata", "failures", fmt.Sprintf("%s-%d.yaml", cmpOr(sc.Name, "scenario"), seed))
	where := "minimal scenario: " + path
	if err := WriteScenario(path, shrunk); err != nil {
		where = "the minimal scenario was not written: " + err.Error()
	}
	return fmt.Sprintf("  shrunk to %d faults: %s\n  its problems: %s\n  %s", len(shrunk.Explore.Only), strings.Join(shrunk.Explore.Only, ", "), strings.Join(problems, "; "), where)
}

// golden2 is a diff of two outcomes.
func golden2(a, b string) string {
	return "-" + strings.ReplaceAll(strings.TrimSpace(a), "\n", "\n-") + "\n+" + strings.ReplaceAll(strings.TrimSpace(b), "\n", "\n+")
}
