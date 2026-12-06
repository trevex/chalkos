package sim

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	"github.com/trevex/chalkos/pkg/sdk/simnode"
)

// Result is what a simulation gave: each run's trail and final record, and each cluster's
// history of events.
type Result struct {
	trails  map[string]string
	records map[string]*engine.Record
	history map[string][]simnode.Event
}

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
// Validate checks it, or needs what it does not do yet: a run at a trigger, more than one run on
// a cluster, an answer for a target or in a window, or a fault at a trigger, for a time or from
// one executor.
func Simulate(t *testing.T, sc Scenario) *Result {
	t.Helper()
	w, err := sc.world()
	if err == nil {
		err = sc.supported()
	}
	if err != nil {
		t.Fatalf("scenario %s: %v", sc.Name, err)
	}
	res := &Result{trails: map[string]string{}, records: map[string]*engine.Record{}, history: map[string][]simnode.Event{}}
	synctest.Test(t, func(t *testing.T) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, c := range sc.Clusters {
			cl, err := sc.cluster(w, c)
			if err != nil {
				t.Fatalf("cluster %s: %v", c.Name, err)
			}
			for _, r := range sc.Runs {
				if r.Cluster != c.Name {
					continue
				}
				wg.Go(func() {
					trail, rec := run(t.Context(), cl, r)
					mu.Lock()
					defer mu.Unlock()
					res.trails[r.Name], res.records[r.Name] = trail, rec
				})
			}
			defer func() { res.history[c.Name] = cl.History() }()
		}
		wg.Wait()
	})
	return res
}

// supported refuses what Simulate does not do yet.
func (sc Scenario) supported() error {
	var e errs
	runs := map[string]bool{}
	for i, r := range sc.Runs {
		if !r.At.IsZero() {
			e.add(fmt.Sprintf("runs[%d].at", i), "a run at a trigger is not supported yet")
		}
		if runs[r.Cluster] {
			e.add(fmt.Sprintf("runs[%d].cluster", i), "a second run on cluster %s is not supported yet", r.Cluster)
		}
		runs[r.Cluster] = true
	}
	for i, a := range sc.Hooks {
		if a.Target != "" || !a.Window.IsZero() {
			e.add(fmt.Sprintf("hooks[%d]", i), "an answer for a target or in a window is not supported yet")
		}
	}
	for i, h := range sc.Health {
		if !h.Window.IsZero() {
			e.add(fmt.Sprintf("health[%d]", i), "health in a window is not supported yet")
		}
	}
	for i, f := range sc.Faults {
		if !f.At.IsZero() || f.From != "" || f.Lasting != 0 && f.Do != SlowPull {
			e.add(fmt.Sprintf("faults[%d]", i), "a fault at a trigger, for a time or from one executor is not supported yet")
		}
	}
	return errors.Join(e...)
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
			}
			if b := w.images[image]; image != "" && b != w.under {
				sn.Orchestration, sn.Hooks = b.orch, b.hooks
			}
			nodes = append(nodes, sn)
		}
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
	// Health first, then the hooks' answers, so an answer of a health hook on a node replaces
	// health's; a later entry replaces an earlier one.
	for _, h := range sc.Health {
		answers := h.Answers
		if h.Answer != "" {
			answers = []string{h.Answer}
		}
		for _, hk := range w.under.health {
			for _, n := range cl.Nodes {
				n.Script[hk] = answers
			}
		}
	}
	for _, a := range sc.Hooks {
		for name, n := range cl.Nodes {
			if a.On == "" || a.On == name {
				n.Script[a.Hook] = a.Answers
			}
		}
	}
	// Faults that hold for good are set before the run. A fault at a trigger will be set from
	// OnEvent, under the cluster's lock: it then sets the node's fields directly and crashes a
	// view with CrashLocked, never Crash.
	for _, f := range sc.Faults {
		n, ok := cl.Nodes[f.Node]
		if !ok {
			continue
		}
		switch f.Do {
		case Down:
			n.Down = true
		case BootFails:
			n.Unhealthy = true
		case FallsBack:
			n.FallsBack = true
		case BootHangs:
			n.BootHangs = true
		case LoseAnswers:
			n.LoseAnswers = f.Count
		case Unreached:
			n.Unreached = f.Count
		case SlowPull:
			n.Pull = f.Lasting
		case DeactivateFails:
			n.DeactivateFails = true
		}
	}
	return cl, nil
}

// run plans, starts and runs r on the cluster, through its executor's view, and gives its trail
// and final record.
func run(ctx context.Context, c *simnode.Cluster, r Run) (string, *engine.Record) {
	var out lines
	view := c.View(r.executor())
	e := &engine.Engine{Nodes: view, Executor: r.executor(), Say: out.say, Warn: out.say, Dial: view.Dial, FrontEnd: frontEnd{c}}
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
	rec, err := e.Plan(ctx, req)
	if err != nil {
		out.say("plan refused: %v", err)
		return out.trail(nil), nil
	}
	if ctx, _, err = e.Start(ctx, rec); err == nil {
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

// lines are what a run said.
type lines struct {
	mu    sync.Mutex
	lines []string
}

func (l *lines) say(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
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

// structFacts are facts as an image's flavor facts: a google.protobuf.Struct, whose fields a
// descriptor reads as node.image; nil without facts.
func structFacts(facts map[string]any) (*anypb.Any, error) {
	if facts == nil {
		return nil, nil
	}
	s, err := structpb.NewStruct(facts)
	if err != nil {
		return nil, err
	}
	return anypb.New(s)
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
