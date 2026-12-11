package sim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simrand"
)

// runtime is a scenario under simulation: its clusters, the triggers that wait to fire, the
// windows of its scripted answers, and its runs.
//
// Lock order: a cluster's lock, then mu. An action a trigger fires runs with the lock of the
// cluster it changes held, and without mu: it sets the nodes' fields directly and records with
// RecordLocked, never with what takes the cluster's lock again, such as Record or View.Crash.
type runtime struct {
	sc Scenario
	w  *world
	// t is the test of the simulation's bubble, which a rotation's nodes need.
	t        *testing.T
	res      *Result
	ctx      context.Context
	clusters map[string]*simnode.Cluster
	// wake hears that something happened: an event, a run that ended, an action that was due.
	wake chan struct{}
	// starts are the actions due at the start, before any run; timed those due at a time.
	starts []action
	timed  []timed
	// models are each cluster's model state, without a model nil; imageNames the images' names
	// by root hash; runKinds the runs' kinds by name.
	models     map[string]*modelState
	imageNames map[string]string
	runKinds   map[string]string

	mu      sync.Mutex
	watches []*watch
	// hooks and health are the windows of the scenario's Hooks and Health, by index.
	hooks, health []*window
	// counts count the calls an Answer or Health answered, by entry, node and hook, which pick
	// its next answer.
	counts map[countKey]int
	views  map[[2]string]*simnode.View
	// problems are the simulation's problems so far, as the model's; sometimes the model's
	// sometimes invariants that held.
	problems  []string
	sometimes map[string]bool
	// pending counts the actions due later; active the runs under way, ended those that ended.
	pending, active, ended int
	// crashed are the executors that crashed, by cluster; running the watches of the runs under
	// way, by cluster and executor.
	crashed map[[2]string]bool
	running map[[2]string]*runWatch
	// stores are the executors' stores, by cluster and executor; ctls the runs' controls.
	stores map[[2]string]*engine.MemoryStore
	ctls   map[string]*runCtl
	// runLocks are the clusters' run locks of their shared stores; fences the generation of the
	// last side effect each node accepted, by cluster and node.
	runLocks map[string]chan struct{}
	fences   map[[2]string]uint64
	// explore is the simulation's exploration, nil without one; runOf the run under way of each
	// executor, by cluster; total the runs the simulation waits for, which a crash's resume adds
	// to; done is closed once the simulation ended.
	explore *exploring
	runOf   map[[2]string]Run
	total   int
	done    chan struct{}
	// interruptions are those the disruptions started.
	interruptions *interruptions
}

// timed is an action due at a virtual time since the start.
type timed struct {
	at  time.Duration
	act action
}

// action is what a trigger does, with the lock of cluster held, or no lock without a cluster.
type action struct {
	cluster string
	do      func()
}

// watch is a trigger that waits for an event: the nth event sel matches fires it, after delay.
type watch struct {
	path   string
	sel    Selector
	seen   int
	fired  bool
	delay  time.Duration
	action action
}

// window is whether a scripted answer holds: from its open until its close.
type window struct{ open, closed bool }

func (w *window) holds() bool { return w.open && !w.closed }

// countKey is an Answer's or a Health's calls on a node, of a hook.
type countKey struct {
	health     bool
	entry      int
	node, hook string
}

// newRuntime builds the scenario's clusters and registers its triggers.
func newRuntime(sc Scenario, w *world, res *Result, opts simOptions) (*runtime, error) {
	rt := &runtime{sc: sc, w: w, res: res, clusters: map[string]*simnode.Cluster{}, wake: make(chan struct{}, 1),
		counts: map[countKey]int{}, views: map[[2]string]*simnode.View{}, sometimes: map[string]bool{},
		crashed: map[[2]string]bool{}, running: map[[2]string]*runWatch{},
		stores: map[[2]string]*engine.MemoryStore{}, ctls: map[string]*runCtl{},
		runLocks: map[string]chan struct{}{}, fences: map[[2]string]uint64{},
		interruptions: &interruptions{ends: map[string]time.Time{}},
		runOf:         map[[2]string]Run{}, done: make(chan struct{}),
		models: map[string]*modelState{}, imageNames: map[string]string{string(unnamed): ""}, runKinds: map[string]string{}}
	for _, img := range sc.Images {
		rt.imageNames[string(img.root())] = img.Name
	}
	for _, r := range sc.Runs {
		rt.runKinds[r.Name] = string(r.Kind)
	}
	for _, c := range sc.Clusters {
		cl, err := sc.cluster(w, c)
		if err != nil {
			return nil, fmt.Errorf("cluster %s: %w", c.Name, err)
		}
		cl.OnEvent = rt.onEvent(c.Name)
		cl.Answer = rt.answer
		cl.Seed = opts.seed
		cl.Boot, cl.Latency = span(sc.Boot), span(sc.Latency)
		if opts.explore != nil {
			// An exploration draws latencies and boot times, so concurrent calls finish at
			// instants the seed orders.
			if len(sc.Latency) == 0 {
				cl.Latency = simrand.Range{Min: time.Millisecond, Max: 40 * time.Millisecond}
			}
			if len(sc.Boot) == 0 {
				cl.Boot = simrand.Range{Min: 30 * time.Second, Max: 90 * time.Second}
			}
		}
		if w.model != nil {
			rt.models[c.Name] = newModelState(w.model.m, c)
		}
		if rec := w.records[c.Name]; rec != nil {
			// The record's executor's store keeps it, for a resume of the cluster's name.
			store := &engine.MemoryStore{}
			if _, err := store.Save(context.Background(), rec, ""); err != nil {
				return nil, fmt.Errorf("cluster %s: %w", c.Name, err)
			}
			rt.stores[[2]string{c.Name, rec.Executor}] = store
		}
		rt.clusters[c.Name] = cl
	}
	if opts.explore != nil {
		rt.explore = &exploring{seed: opts.seed, rates: opts.explore.Faults, counts: map[string]int{}}
		if opts.explore.Only != nil {
			rt.explore.only = map[string]bool{}
			for _, k := range opts.explore.Only {
				rt.explore.only[k] = true
			}
		}
	}
	rt.total = len(sc.Runs)
	for i, r := range sc.runs() {
		ctl := &runCtl{stopper: engine.NewStopper(), lease: &lease{}, interruptions: rt.interruptions}
		rt.ctls[r.Name] = ctl
		rt.at(fmt.Sprintf("runs[%d].at", i), r.At, action{do: func() { rt.start(r) }})
		if !r.Stop.IsZero() {
			rt.at(fmt.Sprintf("runs[%d].stop", i), r.Stop, action{do: func() { ctl.stopper.Stop() }})
		}
		if !r.Crash.IsZero() {
			rt.at(fmt.Sprintf("runs[%d].crash", i), r.Crash, action{cluster: r.Cluster, do: func() { rt.crash(r) }})
		}
		if !r.LeaseLapses.IsZero() {
			rt.at(fmt.Sprintf("runs[%d].leaseLapses", i), r.LeaseLapses, action{do: func() { ctl.lease.lapsed.Store(true) }})
		}
	}
	for i, a := range sc.Hooks {
		rt.hooks = append(rt.hooks, rt.window(fmt.Sprintf("hooks[%d]", i), a.Window))
	}
	for i, h := range sc.Health {
		rt.health = append(rt.health, rt.window(fmt.Sprintf("health[%d]", i), h.Window))
	}
	for i, f := range sc.Faults {
		cluster := w.clusterOf[f.Node]
		cl := rt.clusters[cluster]
		rt.at(fmt.Sprintf("faults[%d].at", i), f.At, action{cluster: cluster, do: func() {
			// A model sees the node faulted while the fault holds; the events of the fault are
			// recorded after.
			faulted := func(on bool) {
				if ms := rt.models[cluster]; ms != nil && f.Do == Down {
					ms.faulted[f.Node] = on
				}
			}
			faulted(true)
			revert := fault(cl, f)
			if revert != nil && f.Lasting > 0 {
				rt.after(f.Lasting, action{cluster: cluster, do: func() {
					faulted(false)
					revert()
				}})
			}
		}})
	}
	return rt, nil
}

// at registers act to happen at t: at the start, after a time, or after the event it selects.
func (rt *runtime) at(path string, t Trigger, act action) {
	switch {
	case t.Event != nil:
		rt.watches = append(rt.watches, &watch{path: path, sel: *t.Event, delay: t.Delay, action: act})
	case t.At == 0:
		rt.starts = append(rt.starts, act)
	default:
		// simulate arms it, once every trigger is registered.
		rt.timed = append(rt.timed, timed{t.At, act})
	}
}

// after does act once d passed.
func (rt *runtime) after(d time.Duration, act action) {
	rt.mu.Lock()
	rt.pending++
	rt.mu.Unlock()
	go func() {
		time.Sleep(d)
		rt.do(act)
		rt.mu.Lock()
		rt.pending--
		rt.mu.Unlock()
		rt.signal()
	}()
}

// do does act with its cluster's lock held.
func (rt *runtime) do(act action) {
	if act.cluster != "" {
		defer rt.clusters[act.cluster].Lock()()
	}
	act.do()
}

// signal wakes simulate, which then looks whether the simulation ended.
func (rt *runtime) signal() {
	select {
	case rt.wake <- struct{}{}:
	default:
	}
}

// window is the window of an answer, opened and closed by its triggers.
func (rt *runtime) window(path string, win Window) *window {
	w := &window{}
	end := action{do: func() {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		w.closed = true
	}}
	rt.at(path+".from", win.From, action{do: func() {
		rt.mu.Lock()
		w.open = true
		rt.mu.Unlock()
		if win.Lasting > 0 {
			rt.after(win.Lasting, end)
		}
	}})
	if !win.Until.IsZero() {
		rt.at(path+".until", win.Until, end)
	}
	return w
}

// onEvent is the OnEvent of cluster: it fires the triggers waiting for the event, with the
// cluster's lock held.
func (rt *runtime) onEvent(cluster string) func(simnode.Event) {
	return func(e simnode.Event) {
		rt.signal()
		rt.dead(cluster, e)
		rt.fenced(cluster, e)
		rt.inject(cluster, e)
		if e.Executor != "" && e.Kind != simnode.KindRequest && e.Kind != simnode.KindHook && e.Kind != KindRun {
			rt.mu.Lock()
			w := rt.running[[2]string{cluster, e.Executor}]
			rt.mu.Unlock()
			if w != nil {
				w.touch()
			}
		}
		if rt.models[cluster] != nil {
			rt.react(cluster, e)
		}
		var fire []*watch
		rt.mu.Lock()
		for _, w := range rt.watches {
			if w.fired || !w.sel.Matches(e) {
				continue
			}
			w.seen++
			if w.seen >= max(w.sel.Nth, 1) {
				w.fired = true
				fire = append(fire, w)
			}
		}
		rt.mu.Unlock()
		for _, w := range fire {
			if w.delay == 0 && (w.action.cluster == "" || w.action.cluster == cluster) {
				w.action.do()
				continue
			}
			// Another cluster's lock is not taken under this one's: its action runs at the same
			// instant, from a goroutine of its own.
			rt.after(w.delay, w.action)
		}
	}
}

// answer is the clusters' Answer: the latest Answer that matches the call and holds, else for a
// cluster health hook the latest Health that holds, each by its calls on the node of the hook,
// the last answer repeating; else the model's answer. It runs with the lock of the call's
// cluster held.
func (rt *runtime) answer(call simnode.Call) (string, bool) {
	if a, ok := rt.scripted(call); ok {
		return a, true
	}
	if a, ok := rt.injected(call); ok {
		return a, true
	}
	if rt.w.model != nil {
		return rt.modelAnswer(rt.w.clusterOf[call.Node], call)
	}
	return "", false
}

// scripted is the answer of the scenario's Hooks and Health to call, if any.
func (rt *runtime) scripted(call simnode.Call) (string, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	pick := func(k countKey, answers []string) string {
		a := answers[min(rt.counts[k], len(answers)-1)]
		rt.counts[k]++
		return a
	}
	for i := len(rt.sc.Hooks) - 1; i >= 0; i-- {
		a := rt.sc.Hooks[i]
		if a.Hook == call.Hook && (a.On == "" || a.On == call.Node) && (a.Target == "" || a.Target == call.Target) && rt.hooks[i].holds() {
			return pick(countKey{entry: i, node: call.Node, hook: call.Hook}, a.Answers), true
		}
	}
	if !rt.w.health[call.Hook] {
		return "", false
	}
	for i := len(rt.sc.Health) - 1; i >= 0; i-- {
		h := rt.sc.Health[i]
		if !rt.health[i].holds() {
			continue
		}
		answers := h.Answers
		if h.Answer != "" {
			answers = []string{h.Answer}
		}
		return pick(countKey{health: true, entry: i, node: call.Node, hook: call.Hook}, answers), true
	}
	return "", false
}

// fault makes f take effect on its node of cl, whose lock is held, and returns what ends it, nil
// for a fault that does not end: a count of calls, or a slow pull, which is how long pulls take.
func fault(cl *simnode.Cluster, f Fault) (revert func()) {
	n := cl.Nodes[f.Node]
	flag := func(p *bool) func() {
		*p = true
		return func() { *p = false }
	}
	switch f.Do {
	case Down:
		if f.From != "" {
			if n.DownFrom == nil {
				n.DownFrom = map[string]bool{}
			}
			n.DownFrom[f.From] = true
		} else {
			n.Down = true
		}
		cl.RecordLocked(simnode.Event{Kind: KindDown, Node: n.Name, Executor: f.From})
		return func() {
			if f.From != "" {
				delete(n.DownFrom, f.From)
			} else {
				n.Down = false
			}
			cl.RecordLocked(simnode.Event{Kind: KindUp, Node: n.Name, Executor: f.From})
		}
	case BootFails:
		return flag(&n.Unhealthy)
	case FallsBack:
		return flag(&n.FallsBack)
	case BootHangs:
		return flag(&n.BootHangs)
	case DeactivateFails:
		return flag(&n.DeactivateFails)
	case LoseAnswers:
		n.LoseAnswers += f.Count
	case Unreached:
		n.Unreached += f.Count
	case SlowPull:
		n.Pull = f.Lasting
	}
	return nil
}

// start starts r on its cluster, through its executor's view, with a store that records the
// run's changes as events; the store is the executor's, which a resume of its run reads. A
// crashed executor's next run gets a new view, as a new process does.
func (rt *runtime) start(r Run) {
	cl := rt.clusters[r.Cluster]
	ctl := rt.ctls[r.Name]
	rt.mu.Lock()
	rt.active++
	key := [2]string{r.Cluster, r.executor()}
	view, ok := rt.views[key]
	if !ok {
		view = cl.View(r.executor())
		rt.views[key] = view
	}
	// A shared store is the cluster's, as one machine's run directory: its runs take the
	// cluster's run lock in turn.
	skey := key
	if r.Store == StoreShared {
		skey = [2]string{r.Cluster, ""}
	}
	store, ok := rt.stores[skey]
	if !ok {
		store = &engine.MemoryStore{}
		rt.stores[skey] = store
	}
	lock := rt.runLocks[r.Cluster]
	if lock == nil {
		lock = make(chan struct{}, 1)
		rt.runLocks[r.Cluster] = lock
	}
	w := &runWatch{last: time.Now(), kinds: map[string]bool{}}
	rt.running[key] = w
	rt.runOf[key] = r
	// A crashed executor's next run is a new process, whose requests are no dead executor's.
	delete(rt.crashed, key)
	ctx, cancel := context.WithCancel(rt.ctx)
	ctl.view, ctl.cancel, ctl.out = view, cancel, &lines{said: w.said}
	ctl.rec = &recorder{store: store, c: cl, rt: rt, watch: w, run: r.Name, executor: r.executor()}
	rt.mu.Unlock()
	ctx = engine.WithStopper(ctx, ctl.stopper)
	done := make(chan struct{})
	go func() {
		defer cancel()
		if r.Kind == KindRotate || r.Kind == KindBringUp {
			for _, c := range rt.sc.Clusters {
				if c.Name == r.Cluster {
					var trail string
					var err error
					if r.Kind == KindRotate {
						trail, err = rt.sc.rotate(rt.t, rt.w, c, r)
					} else {
						trail, err = rt.sc.bringUp(rt.t, rt.w, c)
					}
					if err != nil {
						trail += string(r.Kind) + " refused: " + err.Error() + "\n"
					}
					ctl.out.lines = strings.Split(strings.TrimSuffix(trail, "\n"), "\n")
				}
			}
			close(done)
			rt.mu.Lock()
			rt.res.trails[r.Name] = ctl.out.trail(nil)
			ctl.ended = true
			delete(rt.running, key)
			delete(rt.runOf, key)
			rt.active--
			rt.ended++
			rt.mu.Unlock()
			rt.signal()
			return
		}
		if r.Store == StoreShared {
			// As OpenFileStoreWait, the run waits for the run lock; a crash ends the wait.
			select {
			case lock <- struct{}{}:
				defer func() { <-lock }()
			case <-ctx.Done():
			}
		}
		go rt.watchRun(r, w, time.Now(), cancel, done)
		// start runs in OnEvent too, under the cluster's lock: the run's goroutine records.
		if r.Resume != "" {
			cl.Record(simnode.Event{Kind: KindResume, Run: r.Resume, Executor: r.executor()})
		}
		trail, rec := run(ctx, cl, view, ctl, r)
		close(done)
		if ctl.rec.killed() {
			// A crashed run's record is what its store kept.
			rec, _, _ = store.Load(context.Background())
		}
		rt.mu.Lock()
		rt.res.trails[r.Name], rt.res.records[r.Name] = trail, rec
		ctl.ended = true
		delete(rt.running, key)
		delete(rt.runOf, key)
		rt.active--
		rt.ended++
		rt.mu.Unlock()
		rt.signal()
	}()
}

// CrashDrain is how long a crashed run's goroutines may take to return once its context ended.
const CrashDrain = 5 * time.Minute

// runCtl is what a run's stop, crash and lease lapse act on, which start sets, under mu.
type runCtl struct {
	stopper *engine.Stopper
	lease   *lease
	view    *simnode.View
	cancel  context.CancelFunc
	out     *lines
	rec     *recorder
	ended   bool
	// interruptions are the scenario's, which every run shares.
	interruptions *interruptions
}

// lease is a run's lease, which a trigger lets lapse.
type lease struct{ lapsed atomic.Bool }

func (l *lease) Check(time.Time) error {
	if l.lapsed.Load() {
		return errors.New("the executor's lease lapsed")
	}
	return nil
}

// crash kills run r's executor, with the lock of r's cluster held: its view refuses every call,
// its store keeps nothing more, its trail ends and its context is cancelled. Its goroutines must
// return within CrashDrain.
func (rt *runtime) crash(r Run) {
	rt.mu.Lock()
	ctl := rt.ctls[r.Name]
	started := ctl.cancel != nil && !ctl.ended
	if started {
		// The executor's next run is a new process, with a view of its own.
		delete(rt.views, [2]string{r.Cluster, r.executor()})
	}
	rt.mu.Unlock()
	if !started {
		rt.problem("run %s: its crash came while it did not run", r.Name)
		return
	}
	ctl.view.CrashLocked()
	ctl.rec.kill()
	ctl.out.kill()
	ctl.cancel()
	rt.after(CrashDrain, action{do: func() {
		rt.mu.Lock()
		ended := ctl.ended
		rt.mu.Unlock()
		if !ended {
			rt.problem("run %s: the engine did not return within %v of its executor's crash: it ignores cancellation", r.Name, CrashDrain)
		}
	}})
}

// simulate does what is due at the start and waits until every run ended, or none can start
// any more: no run is under way, no action is due and no node's boot is. It gives the problems
// of the simulation: the triggers that never fired.
func (rt *runtime) simulate(ctx context.Context) []string {
	rt.ctx = ctx
	for _, t := range rt.timed {
		rt.after(t.at, t.act)
	}
	ticking := rt.tick()
	defer func() {
		close(rt.done)
		ticking.Wait()
	}()
	for _, act := range rt.starts {
		rt.do(act)
	}
	for {
		// Every other goroutine waits now, on a timer or for good.
		synctest.Wait()
		rt.mu.Lock()
		done := rt.ended == rt.total
		idle := rt.active == 0 && rt.pending == 0
		pending := rt.pending
		rt.mu.Unlock()
		// The simulation ends once every run ended, or none can start any more; then once the
		// actions still due happened, as the end of a fault, for a bubble ends without
		// goroutines that wait.
		if (done || idle && !rt.booting()) && pending == 0 {
			break
		}
		<-rt.wake
	}
	rt.orphans()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	problems := slices.Clone(rt.problems)
	for _, w := range rt.watches {
		if !w.fired {
			problems = append(problems, fmt.Sprintf("%s: the trigger %q never fired", w.path, w.sel))
		}
	}
	return problems
}

// booting reports whether a node of any cluster has a boot due.
func (rt *runtime) booting() bool {
	for _, c := range rt.clusters {
		if c.Booting() {
			return true
		}
	}
	return false
}

// recorder is a run's store, in memory, which records the run's changes in its cluster's history
// as events of the run: "run R started", "paused", "resumed", the final state, "stage S" once a
// stage runs, and "wave K" once a node of a stage's Kth wave left Pending.
type recorder struct {
	store         *engine.MemoryStore
	c             *simnode.Cluster
	rt            *runtime
	watch         *runWatch
	run, executor string

	mu sync.Mutex
	// dead is set once the run's executor crashed: it saves nothing more.
	dead bool
	// last is the record saved last.
	last   *engine.Record
	state  engine.RunState
	stages map[string]bool
	waves  map[string]map[int]bool
}

// Save saves rec and records what changed since the record saved before.
func (r *recorder) Save(ctx context.Context, rec *engine.Record, version string) (string, error) {
	if r.killed() {
		return version, nil
	}
	v, err := r.store.Save(ctx, rec, version)
	if err != nil || rec.ID == "" {
		return v, err
	}
	r.mu.Lock()
	changes := r.changes(rec)
	changed := !same(r.last, rec)
	r.last = cloneRecord(rec)
	r.mu.Unlock()
	r.watch.mu.Lock()
	r.watch.state = rec.State
	if changed {
		r.watch.last = time.Now()
	}
	r.watch.mu.Unlock()
	r.rt.taken(r.run, rec)
	for _, detail := range changes {
		r.c.Record(simnode.Event{Kind: KindRun, Run: r.run, Executor: r.executor, Detail: detail})
	}
	return v, nil
}

// Load loads the executor's record.
func (r *recorder) Load(ctx context.Context) (*engine.Record, string, error) {
	return r.store.Load(ctx)
}

// Trail appends to the run's trail, unless its executor crashed.
func (r *recorder) Trail(ctx context.Context, e engine.TrailEntry) error {
	if r.killed() {
		return nil
	}
	return r.store.Trail(ctx, e)
}

func (r *recorder) kill() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dead = true
}

func (r *recorder) killed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dead
}

// runStates are the words of the events of a run that reaches a state.
var runStates = map[engine.RunState]string{
	engine.Paused: "paused", engine.Stopped: "stopped", engine.Failed: "failed",
	engine.FencedOut: "fenced", engine.Succeeded: "succeeded", engine.RolledBack: "rolled-back",
}

// changes are the events of rec since the record saved before. r.mu is held.
func (r *recorder) changes(rec *engine.Record) []string {
	var out []string
	if r.stages == nil {
		r.stages, r.waves = map[string]bool{}, map[string]map[int]bool{}
		out = append(out, "started")
	}
	if rec.State != r.state {
		switch {
		case rec.State == engine.Running && r.state == engine.Paused:
			out = append(out, "resumed")
		case runStates[rec.State] != "":
			out = append(out, runStates[rec.State])
		}
		r.state = rec.State
	}
	for _, st := range rec.Plan {
		if st.State == engine.Running && !r.stages[st.Stage] {
			r.stages[st.Stage] = true
			out = append(out, "stage "+st.Stage)
		}
		if r.waves[st.Stage] == nil {
			r.waves[st.Stage] = map[int]bool{}
		}
		for k, wave := range st.Waves {
			if r.waves[st.Stage][k+1] {
				continue
			}
			for _, name := range wave {
				if n := st.Nodes[name]; n != nil && n.State != engine.Pending && n.State != "" {
					r.waves[st.Stage][k+1] = true
					out = append(out, fmt.Sprintf("wave %d", k+1))
					break
				}
			}
		}
	}
	return out
}

// cloneRecord is a deep copy of rec, through JSON.
func cloneRecord(rec *engine.Record) *engine.Record {
	data, err := json.Marshal(rec)
	if err != nil {
		return nil
	}
	var c engine.Record
	if json.Unmarshal(data, &c) != nil {
		return nil
	}
	return &c
}
