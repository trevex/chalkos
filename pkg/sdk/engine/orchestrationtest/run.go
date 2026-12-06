package orchestrationtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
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
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	"github.com/trevex/chalkos/pkg/sdk/engine/enginetest"
)

// Run runs the script against a fake cluster of its nodes, whose images carry dir's
// orchestration.json and hooks.json, and gives the run's trail. The run goes in a synctest
// bubble, whose clock starts at 2000-01-01T00:00:00Z, so its waits take no real time and the
// times it says are the same on every run.
//
// The trail is the waves of the run's stages as it planned them, "wave <n>: <nodes>", then each
// line the run says, then "run <state>", with the reason of a run that did not succeed. A plan
// the engine refuses ends the trail with "plan refused: <error>".
func Run(t *testing.T, dir string, s Script) string {
	t.Helper()
	orch, err := os.ReadFile(filepath.Join(dir, orchestration.File))
	if err != nil {
		t.Fatal(err)
	}
	hooks, err := os.ReadFile(filepath.Join(dir, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var trail string
	synctest.Test(t, func(t *testing.T) {
		r, err := newRun(orch, hooks, s)
		if err != nil {
			t.Fatal(err)
		}
		trail = r.run(t.Context())
	})
	if t.Failed() {
		// A refused script has no trail.
		t.FailNow()
	}
	return trail
}

// run is a script's run: its cluster, engine and request, and the lines the run says.
type run struct {
	c   *enginetest.Cluster
	e   *engine.Engine
	req engine.Request

	mu    sync.Mutex
	lines []string
}

func newRun(orch, hooks []byte, s Script) (*run, error) {
	table, err := hook.ParseTable(hooks)
	if err != nil {
		return nil, err
	}
	b, err := orchestration.Load(orch, hooks)
	if err != nil {
		return nil, err
	}
	health := map[string]bool{}
	if b.Descriptor != nil && b.Descriptor.Health != nil {
		for _, step := range b.Descriptor.Health.Cluster {
			health[step.Hook] = true
		}
	}
	if len(s.Nodes) == 0 {
		return nil, fmt.Errorf("the script has no nodes")
	}
	if len(s.Health) > 0 && len(health) == 0 {
		return nil, fmt.Errorf("health: the descriptor has no cluster health hook")
	}
	for h := range s.Hooks {
		if _, _, ok := table.Hook(h); !ok {
			return nil, fmt.Errorf("hooks.%s: the image has no hook %s", h, h)
		}
	}
	running := root(1)
	var nodes []*enginetest.Node
	for _, name := range slices.Sorted(maps.Keys(s.Nodes)) {
		sn := s.Nodes[name]
		for fl := range maps.All(sn.StatusAfter) {
			if fl != table.Flavor {
				return nil, fmt.Errorf("nodes.%s.statusAfter.%s: the image is of flavor %s", name, fl, table.Flavor)
			}
		}
		for fl := range sn.Status {
			if fl != table.Flavor {
				return nil, fmt.Errorf("nodes.%s.status.%s: the image is of flavor %s", name, fl, table.Flavor)
			}
		}
		for h := range sn.HookFacts {
			if _, _, ok := table.Hook(h); !ok {
				return nil, fmt.Errorf("nodes.%s.hookFacts.%s: the image has no hook %s", name, h, h)
			}
		}
		n := &enginetest.Node{
			Name: name, Running: running, Desired: sn.Config, Config: sn.Config,
			Facts: sn.Status[table.Flavor], FactsAfter: sn.StatusAfter[table.Flavor], HookFacts: sn.HookFacts, Script: map[string][]string{},
		}
		if sn.Running != "" {
			n.Config = sn.Running
		}
		n.Version = version(n.Config)
		if n.FlavorFacts, err = structFacts(sn.Image); err != nil {
			return nil, fmt.Errorf("node %s: image: %w", name, err)
		}
		for h := range health {
			if len(s.Health) > 0 {
				n.Script[h] = s.Health
			}
		}
		nodes = append(nodes, n)
	}
	c := enginetest.New("lab", orch, hooks, nodes...)
	for h, byNode := range s.Hooks {
		for name, answers := range byNode {
			n, ok := c.Nodes[name]
			if !ok {
				return nil, fmt.Errorf("hooks.%s: no node %s", h, name)
			}
			n.Script[h] = answers
		}
	}
	r := &run{c: c}
	r.e = &engine.Engine{
		Nodes: c, Executor: "orchestration-test", Say: r.say, Warn: r.say, Dial: c.Dial,
		FrontEnd: frontEnd{c},
	}
	all := c.Cluster().NodeNames()
	r.req = engine.Request{
		All: all, Nodes: all, MaxUnavailable: s.MaxUnavailable, AllowDisruption: s.AllowDisruption,
		AllowDegraded: s.AllowDegraded, Set: options(s.Set),
	}
	switch s.Run {
	case "upgrade":
		if s.Image == nil {
			return nil, fmt.Errorf("an upgrade needs an image")
		}
		img := enginetest.Image{ImageName: s.Image.Name, Root: root(2), Orchestration: orch, Hooks: hooks}
		if img.FlavorFacts, err = structFacts(s.Image.Facts); err != nil {
			return nil, fmt.Errorf("image: %w", err)
		}
		c.Images = []enginetest.Image{img}
		r.req.Kind, r.req.Images = engine.KindUpgrade, map[string]engine.Image{}
		for _, name := range all {
			r.req.Images[name] = img
		}
	case "reboot":
		if _, ok := s.Nodes[s.Node]; !ok {
			return nil, fmt.Errorf("a reboot needs the node it reboots, not %q", s.Node)
		}
		r.req.Kind, r.req.Nodes = engine.KindReboot, []string{s.Node}
	case "deliver":
		r.req.Kind = engine.KindDeliver
	default:
		return nil, fmt.Errorf("run %q is not upgrade, reboot or deliver", s.Run)
	}
	return r, nil
}

func (r *run) say(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, fmt.Sprintf(format, args...))
}

// run plans, starts and runs the request and gives the trail.
func (r *run) run(ctx context.Context) string {
	rec, err := r.e.Plan(ctx, r.req)
	if err != nil {
		r.say("plan refused: %v", err)
		return r.trail(nil)
	}
	if ctx, _, err = r.e.Start(ctx, rec); err == nil {
		err = r.e.Run(ctx)
	}
	rec = r.e.Record()
	end := "run " + string(rec.State)
	if rec.Reason != "" {
		end += " (" + rec.Reason + ")"
	}
	if err != nil {
		end += ": " + err.Error()
	}
	r.say("%s", end)
	return r.trail(rec)
}

// trail is the waves of rec's stages and the lines the run said, each line ending in a newline.
func (r *run) trail(rec *engine.Record) string {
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
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, line := range grouped(r.lines, waves) {
		b.WriteString(line + "\n")
	}
	return b.String()
}

// grouped are the lines with those of the nodes of a wave that change at once grouped by node, in
// the wave's order, so the trail does not depend on how their goroutines interleaved: each run of
// lines that start with names of nodes of one wave keeps each node's lines in their order.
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
type frontEnd struct{ c *enginetest.Cluster }

func (frontEnd) BeforeStage(context.Context, *client.Conn, string) error { return nil }
func (frontEnd) Progress(string, uint64) func(uint64)                    { return nil }
func (f frontEnd) Version(_ context.Context, _ *client.Conn, node string) (string, error) {
	defer f.c.Lock()()
	return version(f.c.Nodes[node].Desired), nil
}
func (f frontEnd) Delivery(_ context.Context, _ *client.Conn, node string, _ time.Duration) (*nodev1.ApplyConfigRequest, engine.DeliveredConfig, error) {
	defer f.c.Lock()()
	n := f.c.Nodes[node]
	v := version(n.Desired)
	return &nodev1.ApplyConfigRequest{Config: v}, engine.DeliveredConfig{Version: v, Running: n.Version}, nil
}
func (frontEnd) Applied(string, *nodev1.ApplyConfigResponse)         {}
func (frontEnd) Finish(_ context.Context, _ string, err error) error { return err }

// version names documents by the first eight hex digits of their SHA-256.
func version(docs string) string {
	sum := sha256.Sum256([]byte(docs))
	return hex.EncodeToString(sum[:4])
}

// root is the root hash of the image the nodes run, 1, or of an upgrade's image, 2.
func root(b byte) []byte { return slices.Repeat([]byte{b}, 32) }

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
