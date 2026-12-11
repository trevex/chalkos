package sim

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// Result is what a simulation gave: each run's trail and final record, and each cluster's
// history of events.
type Result struct {
	// clusters and runs are the scenario's, in order.
	clusters, runs []string
	trails         map[string]string
	records        map[string]*engine.Record
	history        map[string][]simnode.Event
	// faults are the faults an exploration injected, faultKeys their decisions' keys.
	faults, faultKeys []string
	// model is the scenario's model, compiled, states each cluster's model state after each
	// change, and sometimes the model's sometimes invariants that held.
	model     *compiled
	states    map[string][]snapshot
	sometimes map[string]bool
}

// Sometimes reports, for each sometimes invariant of the model, whether it held at some point.
func (r *Result) Sometimes() map[string]bool { return r.sometimes }

// Trail is the run's trail: the waves of its stages as it planned them, "wave <n>: <nodes>",
// each preceded by "stage <name>" when it has several stages, then each line the run said, then
// "run <state>", with the reason of a run that did not succeed. A plan the engine refused ends
// the trail with "plan refused: <error>". The lines of the nodes of a wave that change at once
// are grouped by node in the wave's order, so the trail does not depend on how their goroutines
// interleaved.
func (r *Result) Trail(run string) string { return r.trails[run] }

// Record is the run's final record, nil when the engine refused its plan.
func (r *Result) Record(run string) *engine.Record { return r.records[run] }

// Events are the history of the cluster's nodes, as simnode records it.
func (r *Result) Events(cluster string) []simnode.Event { return r.history[cluster] }

// Simulate runs the scenario in a synctest bubble of t, whose clock starts at
// 2000-01-01T00:00:00Z, so its waits take no real time and its times are the same on every run.
// The caller must not be in a bubble. Simulate fails t when the scenario is not valid, as
// Validate checks it, and reports each trigger that never fired, and each run that never
// started, as an error of t.
//
// Each run starts at its trigger, on its cluster, through its executor's view. Scripted answers
// and health answer the calls they match while their windows are open; faults take effect at
// their triggers and end after Lasting. The simulation ends once every run ended and nothing is
// due any more that could start one: no trigger's delay, no fault's end and no node's boot.
//
// Simulate then checks the scenario's expectations, as Result.Expect does, and compares the
// trails with its golden file, as Result.Golden does.
func Simulate(t *testing.T, sc Scenario) *Result {
	t.Helper()
	res, problems := simulate(t, sc)
	for _, p := range problems {
		t.Errorf("scenario %s: %s", sc.Name, p)
	}
	res.Expect(t, sc.Expect...)
	if sc.Golden != "" {
		res.Golden(t, sc.Golden)
	}
	return res
}

func runNames(sc Scenario) []string {
	var names []string
	for _, r := range sc.Runs {
		names = append(names, r.Name)
	}
	return names
}

func clusterNames(sc Scenario) []string {
	var names []string
	for _, c := range sc.Clusters {
		names = append(names, c.Name)
	}
	return names
}

// simulate is Simulate, which gives the simulation's problems rather than reporting them.
func simulate(t *testing.T, sc Scenario) (*Result, []string) {
	t.Helper()
	return simulateWith(t, sc, simOptions{})
}

// simOptions are a simulation's seed and, for an exploration, its spec.
type simOptions struct {
	seed    uint64
	explore *ExploreSpec
}

// simulateWith is simulate with options.
func simulateWith(t *testing.T, sc Scenario, opts simOptions) (*Result, []string) {
	t.Helper()
	sc, w, err := sc.expanded()
	if err != nil {
		t.Fatalf("scenario %s: %v", sc.Name, err)
	}
	res := &Result{clusters: clusterNames(sc), runs: runNames(sc), trails: map[string]string{}, records: map[string]*engine.Record{}, history: map[string][]simnode.Event{}}
	var problems []string
	err = bubble(t, func(t *testing.T) {
		rt, err := newRuntime(sc, w, res, opts)
		if err != nil {
			t.Fatalf("scenario %s: %v", sc.Name, err)
		}
		rt.t = t
		problems = rt.simulate(t.Context())
		res.model, res.states, res.sometimes = w.model, map[string][]snapshot{}, map[string]bool{}
		for name, c := range rt.clusters {
			res.history[name] = c.History()
			unlock := c.Lock()
			if ms := rt.models[name]; ms != nil {
				res.states[name] = slices.Clone(ms.snapshots)
			}
			unlock()
		}
		rt.mu.Lock()
		if rt.explore != nil {
			res.faults, res.faultKeys = slices.Clone(rt.explore.fired), slices.Clone(rt.explore.keys)
		}
		maps.Copy(res.sometimes, rt.sometimes)
		if w.model != nil {
			for _, inv := range w.model.m.Invariants {
				if inv.Sometimes != "" {
					res.sometimes[inv.Name] = rt.sometimes[inv.Name]
				}
			}
		}
		rt.mu.Unlock()
	})
	if _, off := sc.Disable[Deadlock]; err != nil && !off {
		problems = append(problems, fmt.Sprintf("invariant %s: %v", Deadlock, err))
	}
	return res, problems
}

// unnamed is the root hash of the image the nodes run without a named one, which a reboot's trail
// names 010101010101.
var unnamed = bytes.Repeat([]byte{1}, sha256.Size)

// root is the image's root hash: its Root, else the SHA-256 of its name. Validate checked Root.
func (img Image) root() []byte {
	if b, err := hex.DecodeString(img.Root); err == nil && len(b) > 0 {
		return b
	}
	sum := sha256.Sum256([]byte("image/" + img.Name))
	return sum[:]
}

// cluster builds the simulated cluster of c, with its nodes' scripted answers and faults.
func (sc Scenario) cluster(w *world, c Cluster) (*simnode.Cluster, error) {
	images := map[string]Image{}
	for _, img := range sc.Images {
		images[img.Name] = img
	}
	var nodes []*simnode.Node
	for _, n := range c.Nodes {
		names := []string{n.Name}
		if n.Group != nil {
			names = names[:0]
			for k := range n.Group.Count {
				names = append(names, fmt.Sprintf(n.Group.Name, k+1))
			}
		}
		desired, err := read(cmp.Or(n.Config, c.Config))
		if err != nil {
			return nil, err
		}
		docs := desired
		if n.Running != "" {
			if docs, err = read(n.Running); err != nil {
				return nil, err
			}
		}
		image := cmp.Or(n.Image, c.Image)
		running := unnamed
		if image != "" {
			running = images[image].root()
		}
		facts, err := structFacts(images[image].Facts)
		if err != nil {
			return nil, fmt.Errorf("image %s: facts: %w", image, err)
		}
		for _, name := range names {
			sn := &simnode.Node{
				Name: name, Running: running, Desired: desired, Config: docs, Version: Version(docs),
				Facts: n.Facts, HookFacts: n.HookFacts, FlavorFacts: facts, Script: map[string][]string{},
				Materials: n.Materials.status(c.Name),
			}
			if b := w.images[image]; image != "" && b != w.under {
				sn.Orchestration, sn.Hooks = b.orch, b.hooks
			}
			nodes = append(nodes, sn)
		}
	}
	if rec := w.records[c.Name]; rec != nil {
		fromRecord(nodes, rec, images)
	}
	cl := simnode.New(c.Name, w.under.orch, w.under.hooks, nodes...)
	for _, img := range sc.Images {
		b := w.images[img.Name]
		facts, err := structFacts(img.Facts)
		if err != nil {
			return nil, fmt.Errorf("image %s: facts: %w", img.Name, err)
		}
		cl.Images = append(cl.Images, simnode.Image{ImageName: img.Name, Root: img.root(), Orchestration: b.orch, Hooks: b.hooks, FlavorFacts: facts})
	}
	return cl, nil
}

// run plans, starts and runs r on the cluster, through view, its executor's, with the record in
// store, and gives its trail and final record.
func run(ctx context.Context, c *simnode.Cluster, view *simnode.View, ctl *runCtl, r Run) (string, *engine.Record) {
	out := ctl.out
	e := &engine.Engine{Nodes: view, Executor: r.executor(), Say: out.say, Warn: out.say, Dial: view.Dial, FrontEnd: frontEnd{c}, Store: ctl.rec, Lease: ctl.lease}
	all := c.Cluster().NodeNames()
	nodes := r.Nodes
	if len(nodes) == 0 {
		nodes = all
	}
	req := engine.Request{
		Kind: r.Kind, All: all, Nodes: nodes, MaxUnavailable: r.Flags.MaxUnavailable,
		AllowDisruption: r.Flags.AllowDisruption, AllowDegraded: r.Flags.AllowDegraded, MaxPause: r.Flags.MaxPause,
		Timeout: r.Flags.Timeout, Until: r.Flags.Until, Set: options(r.Flags.Set),
	}
	if r.Kind == engine.KindUpgrade {
		req.Images = map[string]engine.Image{}
		for _, img := range c.Images {
			if img.ImageName == r.Image {
				for _, name := range req.Nodes {
					req.Images[name] = img
				}
			}
		}
	}
	if r.HandOver != nil {
		req.HandOver = func(ctx context.Context, node string) error {
			return ctl.interruptions.handOver(ctx, c, r, e.Record().ID, node)
		}
	}
	if r.Resume != "" {
		old, _, err := ctl.rec.Load(ctx)
		if err != nil || !old.Unfinished() {
			out.say("nothing to resume: the store of executor %s keeps no unfinished run (%v)", r.executor(), err)
			return out.trail(nil), old
		}
		req.Resume = old
	}
	rec, err := e.Plan(ctx, req)
	if err != nil {
		out.say("plan refused: %v", err)
		return out.trail(nil), nil
	}
	if r.Resume != "" {
		ctx, _, err = e.Resume(ctx, rec)
	} else {
		ctx, _, err = e.Start(ctx, rec)
	}
	if err == nil {
		err = e.Run(ctx)
	}
	rec = e.Record()
	end := "run " + string(rec.State)
	if rec.Reason != "" {
		end += " (" + rec.Reason + ")"
	}
	if err != nil {
		end += ": " + err.Error()
	}
	out.say("%s", end)
	return out.trail(rec), rec
}

// interruptions are when the interruptions the scenario's disruptions started end, by run ID and
// node, so a resumed disruption's HandOver waits for the interruption its run started.
type interruptions struct {
	mu   sync.Mutex
	ends map[string]time.Time
}

// handOver is the HandOver of run r, whose ID is id, on cluster c: it records the attempt, then,
// unless r withdraws, has the node interrupted as r's handOver says, once per run, and waits until
// that interruption's end.
func (in *interruptions) handOver(ctx context.Context, c *simnode.Cluster, r Run, id, node string) error {
	c.Record(simnode.Event{Kind: KindRun, Run: r.Name, Executor: r.executor(), Detail: "handed over " + node})
	if r.HandOver.Do == HandOverWithdraw {
		return engine.ErrNotHandedOver
	}
	in.mu.Lock()
	key := id + "/" + node
	end, started := in.ends[key]
	if !started {
		end = time.Now().Add(r.HandOver.For)
		in.ends[key] = end
	}
	in.mu.Unlock()
	if !started && r.HandOver.Do == HandOverReboot {
		if err := c.Interrupt(node); err != nil {
			return err
		}
	}
	select {
	case <-time.After(time.Until(end)):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// lines are what a run said.
type lines struct {
	mu    sync.Mutex
	lines []string
	// said, when set, hears each line; dead, once set by a crash, drops them.
	said func(string)
	dead bool
}

func (l *lines) say(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dead {
		return
	}
	if l.said != nil {
		l.said(line)
	}
	l.lines = append(l.lines, line)
}

// kill ends the trail at a crash, after which the executor says nothing.
func (l *lines) kill() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dead = true
}

// trail is the waves of rec's stages and the lines the run said, each line ending in a newline.
func (l *lines) trail(rec *engine.Record) string {
	var b strings.Builder
	var waves [][]string
	if rec != nil {
		for _, st := range rec.Plan {
			if len(rec.Plan) > 1 {
				fmt.Fprintf(&b, "stage %s\n", st.Stage)
			}
			for i, w := range st.Waves {
				fmt.Fprintf(&b, "wave %d: %s\n", i+1, strings.Join(w, ", "))
			}
			waves = append(waves, st.Waves...)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range grouped(l.lines, waves) {
		b.WriteString(line + "\n")
	}
	return b.String()
}

// grouped are the lines with those of the nodes of a wave that change at once grouped by node, in
// the wave's order: each run of lines that start with names of nodes of one wave keeps each
// node's lines in their order.
func grouped(lines []string, waves [][]string) []string {
	// wave and at are a node's wave of more than one node and its place in it.
	wave, at := map[string]int{}, map[string]int{}
	for i, w := range waves {
		for j, name := range w {
			if len(w) > 1 {
				wave[name], at[name] = i+1, j
			}
		}
	}
	nodeOf := func(line string) string {
		word, _, _ := strings.Cut(line, " ")
		return strings.TrimSuffix(word, ":")
	}
	out := slices.Clone(lines)
	for start := 0; start < len(out); {
		w := wave[nodeOf(out[start])]
		end := start + 1
		for w != 0 && end < len(out) && wave[nodeOf(out[end])] == w {
			end++
		}
		slices.SortStableFunc(out[start:end], func(a, b string) int { return at[nodeOf(a)] - at[nodeOf(b)] })
		start = end
	}
	return out
}

// frontEnd delivers each node the version of its desired documents.
type frontEnd struct{ c *simnode.Cluster }

func (frontEnd) BeforeStage(context.Context, *client.Conn, string) error { return nil }
func (frontEnd) Progress(string, uint64) func(uint64)                    { return nil }
func (f frontEnd) Version(_ context.Context, _ *client.Conn, node string) (string, error) {
	defer f.c.Lock()()
	return Version(f.c.Nodes[node].Desired), nil
}
func (f frontEnd) Delivery(_ context.Context, _ *client.Conn, node string, _ time.Duration) (*nodev1.ApplyConfigRequest, engine.DeliveredConfig, error) {
	defer f.c.Lock()()
	n := f.c.Nodes[node]
	v := Version(n.Desired)
	return &nodev1.ApplyConfigRequest{Config: v}, engine.DeliveredConfig{Version: v, Running: n.Version}, nil
}
func (frontEnd) Applied(string, *nodev1.ApplyConfigResponse)         {}
func (frontEnd) Finish(_ context.Context, _ string, err error) error { return err }

// Version is the version of the documents docs as the simulated nodes run and are given them: the
// first eight hex digits of their SHA-256.
func Version(docs string) string {
	sum := sha256.Sum256([]byte(docs))
	return hex.EncodeToString(sum[:4])
}

// read is the text of the file at path.
func read(path string) (string, error) {
	data, err := os.ReadFile(path)
	return string(data), err
}

// structFacts are facts as an image's flavor-facts.json, whose fields a descriptor reads as
// node.image; nil without facts.
func structFacts(facts map[string]any) ([]byte, error) {
	if facts == nil {
		return nil, nil
	}
	return json.Marshal(facts)
}

// options are --set values as strings, as the command line gives them.
func options(set map[string]map[string]any) engine.Options {
	if len(set) == 0 {
		return nil
	}
	o := engine.Options{}
	for fl, flags := range set {
		o[fl] = map[string]string{}
		for name, v := range flags {
			o[fl][name] = fmt.Sprint(v)
		}
	}
	return o
}
