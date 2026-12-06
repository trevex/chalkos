package engine

// The scale benchmarks run the real engine over simnode's simulated cluster in a synctest bubble:
// testdata/scale is three voters, one of them the leader, and workers in waves of ten, with a
// quorum gate, a leader transfer and a drain before each reboot, an uncordon after it, and
// cluster health that settles for a minute between waves. Each run builds a new cluster.
//
// Results of 2026-12-06 on a shared laptop (Ryzen 7 7840U, 16 threads), through the repo's test
// wrapper (go test -p 4, memory capped at 8G), -count=3, median; expect noise:
//
//	run              wall     virtual  allocs  bytes    rpc/node  hooks/node
//	upgrade,  10     0.30 s    5 m     1.7 M   0.85 GB    193       43
//	upgrade, 100     25.1 s   14 m     360 M   66 GB      497      104
//	upgrade, 300     362 s    34 m     8.5 G   1.2 TB    1177      244
//	deliver, 100     17.2 s   14 m     128 M   36 GB      492      100
//
// One call (BenchmarkCall): Status 32 µs and 120 allocs, Contract 78 µs, a hook call 132 µs and
// 790 allocs, most of them the fake node parsing its hook table.
//
// Where the time goes, from -cpuprofile of one 100-node upgrade (91.5 s CPU in 21.3 s wall),
// each sample put in the first class one of its frames matches: the descriptor's roles and CEL
// variables (descriptorPolicy.rolesOver, schema.MapJSON, Compiled.EvalOp) 49 %, GC background
// 27 %, scheduler and timers 8 %, gzip of the answers 7 %, connect, net/http, protobuf and the
// pipe 4 %, the rest of the engine 3 %, the fake nodes 2 %. Of the bytes allocated, the roles
// and variables are 62 % and gzip 33 %. Two things grow faster than the nodes: each gate's "on"
// evaluates over every node with variables that hold the whole cluster, rebuilt and copied per
// evaluation (N² per gate attempt); and between waves health reads every node again each
// interval (Info, Contract, facts), about 7.6 reads of the cluster per wave.
//
// The connect transport fits: without the fake nodes' gzip (chalkd answers uncompressed) the 100-node
// upgrade takes 18.6 s, and with the roles and cluster variables cached per read of the nodes
// as well 6.0 s (300 nodes: 73 s; delivery of 100: 4.6 s). What is left is the copy of the
// cluster into each evaluation, not the transport. An in-memory transport would save at most
// the transport's ~11 % CPU and its share of GC, about a fifth, and would not reach the 1 s
// budget; the engine's variable building and call volume would.
//
// Since the engine makes roles and cluster variables once per read of the nodes, converts only
// the variables an expression names and asks for a contract only of a new image, the same runs
// take: upgrade of 100 nodes 3.8 s (400 rpc/node, 16 M allocs), of 300 nodes 26.6 s (940
// rpc/node), delivery of 100 nodes 3.5 s. The roles and CEL are 2 % of CPU now; the fake nodes'
// gzip is 33 %, connect 24 %, GC 17 %, the fake nodes 10 %.
//
// Since simnode answers uncompressed, as chalkd does, and parses each image's hook table once
// rather than per hook call: upgrade of 10 nodes 0.07 s (was 0.13 s), of 100 nodes 1.30 s (was
// 3.27 s; 1.1 GB and 9.4 M allocs, was 20 GB and 16 M), of 300 nodes 9.1 s (was 23.7 s),
// delivery of 100 nodes 1.15 s (was 3.09 s). One call: Status 22 µs, Contract 27 µs, a hook call
// 36 µs and 196 allocs (was 116 µs and 792).
//
// A booting upgrade (BenchmarkUpgradeBooting: 30 to 90 s per reboot, 1 to 40 ms per request)
// of 100 nodes takes 1.76 s wall against 1.43 s for the instant one on the same day, 34 virtual
// minutes against 14, 412 rpc/node (Status polls while nodes boot) and 85 hooks/node; of 10
// nodes 0.10 s against 0.08 s. The draws are seeded, so every iteration makes the same calls.

import (
	"context"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simrand"
)

// scaleSizes are the cluster sizes the scale benchmarks run.
var scaleSizes = []int{10, 100, 300}

// scaleNodes are the cluster sizes TestScale runs: 10 by default, which takes a fraction of a
// second; "go test -run TestScale -v -args -scale.nodes=10,100,300" logs the others.
var scaleNodes = flag.String("scale.nodes", "10", "the cluster sizes TestScale runs, comma-separated")

// scaleRun is one run of the scale fixture in a bubble: what it cost in calls and virtual time.
type scaleRun struct {
	// Virtual is the run's virtual time; Requests the requests the nodes served, by procedure;
	// Hooks the hook calls they answered.
	Virtual  time.Duration
	Requests map[string]int
	Hooks    int
}

func (r scaleRun) total() int {
	n := 0
	for _, v := range r.Requests {
		n += v
	}
	return n
}

// scaleFixture is testdata/scale: a descriptor of three voters, one of them the leader, and
// workers in waves of ten, with a quorum gate, a leader transfer and a drain before the reboot,
// an uncordon after it, and cluster health that settles for a minute.
func scaleFixture(tb testing.TB) (orch, hooks []byte) {
	tb.Helper()
	orch, err := os.ReadFile(filepath.Join("testdata", "scale", "orchestration.json"))
	if err != nil {
		tb.Fatal(err)
	}
	if hooks, err = os.ReadFile(filepath.Join("testdata", "scale", "hooks.json")); err != nil {
		tb.Fatal(err)
	}
	return orch, hooks
}

// booting is what the nodes of a booting run take, drawn from seed 1: 30 to 90 s per reboot and
// 1 to 40 ms per request, as section 4 of the simulator's design assumes.
var booting = struct{ boot, latency simrand.Range }{
	boot:    simrand.Range{Min: 30 * time.Second, Max: 90 * time.Second},
	latency: simrand.Range{Min: time.Millisecond, Max: 40 * time.Millisecond},
}

// runScale runs kind over a cluster of n nodes of the fixture, in the bubble t is of, and fails t
// unless the run succeeds. A booting run's reboots and requests take time; otherwise they take
// none.
func runScale(t *testing.T, kind Kind, orch, hooks []byte, n int, boots bool) scaleRun {
	var nodes []*simnode.Node
	for i := range n {
		name := fmt.Sprintf("db-%03d", i+1)
		nodes = append(nodes, &simnode.Node{
			Name: name, Running: root(1), Version: "v1",
			Facts: map[string]any{"member": i < 3, "leader": i == 1},
		})
	}
	c := simnode.New("scale", orch, hooks, nodes...)
	if boots {
		c.Seed, c.Boot, c.Latency = 1, booting.boot, booting.latency
	}
	var out lines
	e := &Engine{Nodes: c, Executor: "scale", Say: out.say, Warn: out.say, Dial: c.Dial, FrontEnd: testFrontEnd{}}
	all := c.Cluster().NodeNames()
	req := Request{Kind: kind, Nodes: all, All: all}
	if kind == KindUpgrade {
		img := simnode.Image{ImageName: "benchdb-2", Root: root(2), Orchestration: orch, Hooks: hooks}
		c.Images = []simnode.Image{img}
		req.Images = map[string]Image{}
		for _, name := range all {
			req.Images[name] = img
		}
	}
	start := time.Now()
	rec, err := runIn(t.Context(), e, req)
	if err != nil || rec.State != Succeeded {
		t.Fatalf("the %s of %d nodes: %v\n%s", kind, n, err, &out)
	}
	r := scaleRun{Virtual: time.Since(start), Requests: map[string]int{}}
	for _, e := range c.History() {
		switch e.Kind {
		case simnode.KindRequest:
			r.Requests[e.Procedure]++
		case simnode.KindHook:
			r.Hooks++
		}
	}
	return r
}

// benchScale benchmarks kind over n nodes, one bubble per iteration, and reports the requests and
// hook calls per node and the virtual seconds of a run.
func benchScale(b *testing.B, kind Kind, n int, boots bool) {
	orch, hooks := scaleFixture(b)
	withT(b, func(t *testing.T) {
		var last scaleRun
		for b.Loop() {
			synctest.Test(t, func(t *testing.T) { last = runScale(t, kind, orch, hooks, n, boots) })
		}
		b.ReportMetric(float64(last.total())/float64(n), "rpc/node")
		b.ReportMetric(float64(last.Hooks)/float64(n), "hooks/node")
		b.ReportMetric(last.Virtual.Seconds(), "virtual-s")
	})
}

// withT calls f with a *testing.T, which synctest.Test needs and a benchmark lacks: f runs as the
// only test of a testing.RunTests, whose pattern matches any name. RunTests runs its tests
// -count times; f runs on the first.
func withT(b *testing.B, f func(t *testing.T)) {
	ran := false
	test := testing.InternalTest{Name: b.Name(), F: func(t *testing.T) {
		if !ran {
			ran = true
			f(t)
		}
	}}
	if !testing.RunTests(func(string, string) (bool, error) { return true, nil }, []testing.InternalTest{test}) {
		b.FailNow()
	}
}

func BenchmarkUpgrade(b *testing.B) {
	for _, n := range scaleSizes {
		b.Run(fmt.Sprintf("nodes=%d", n), func(b *testing.B) { benchScale(b, KindUpgrade, n, false) })
	}
}

// BenchmarkUpgradeBooting is BenchmarkUpgrade with reboots and requests that take time.
func BenchmarkUpgradeBooting(b *testing.B) {
	for _, n := range scaleSizes[:2] {
		b.Run(fmt.Sprintf("nodes=%d", n), func(b *testing.B) { benchScale(b, KindUpgrade, n, true) })
	}
}

func BenchmarkDeliver(b *testing.B) {
	b.Run("nodes=100", func(b *testing.B) { benchScale(b, KindDeliver, 100, false) })
}

// BenchmarkCall is the cost of one call through the connect transport to a node of simnode, in a
// bubble: a small answer (Status), the largest one an upgrade asks for (Contract, which carries
// the descriptor and the hook table) and a hook call (the facts hook).
func BenchmarkCall(b *testing.B) {
	orch, hooks := scaleFixture(b)
	const calls = 1000
	for _, c := range []struct {
		name string
		call func(ctx context.Context, conn *client.Conn) error
	}{
		{"Status", func(ctx context.Context, conn *client.Conn) error {
			_, err := conn.Status(ctx, &nodev1.StatusRequest{})
			return err
		}},
		{"Contract", func(ctx context.Context, conn *client.Conn) error {
			_, err := conn.Contract(ctx, &nodev1.ContractRequest{})
			return err
		}},
		{"Hook", func(ctx context.Context, conn *client.Conn) error {
			_, err := hookv1connect.NewHookServiceClient(conn.RPC()).Run(ctx, &hookv1.RunRequest{Hook: "facts", Attempt: 1})
			return err
		}},
	} {
		b.Run(c.name, func(b *testing.B) {
			withT(b, func(t *testing.T) {
				for b.Loop() {
					synctest.Test(t, func(t *testing.T) {
						cl := simnode.New("call", orch, hooks, &simnode.Node{Name: "db-001", Running: root(1), Facts: map[string]any{"member": true, "leader": true}})
						conn, err := cl.Dial(t.Context(), "db-001")
						if err != nil {
							t.Fatal(err)
						}
						for range calls {
							if err := c.call(t.Context(), conn); err != nil {
								t.Fatal(err)
							}
						}
					})
				}
				b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*calls), "ns/call")
			})
		})
	}
}

// TestScale runs an upgrade, a booting upgrade and a delivery of each size of -scale.nodes once and
// logs its wall time, allocations, requests and virtual time, so a plain test run reports them;
// the benchmarks give steadier numbers.
func TestScale(t *testing.T) {
	orch, hooks := scaleFixture(t)
	type run struct {
		kind  Kind
		n     int
		boots bool
	}
	var runs []run
	for field := range strings.SplitSeq(*scaleNodes, ",") {
		n, err := strconv.Atoi(field)
		if err != nil {
			t.Fatalf("-scale.nodes: %v", err)
		}
		runs = append(runs, run{KindUpgrade, n, false}, run{KindUpgrade, n, true}, run{KindDeliver, n, false})
	}
	for _, c := range runs {
		var r scaleRun
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		synctest.Test(t, func(t *testing.T) { r = runScale(t, c.kind, orch, hooks, c.n, c.boots) })
		wall := time.Since(start)
		runtime.ReadMemStats(&after)
		var procs []string
		for _, p := range slices.Sorted(maps.Keys(r.Requests)) {
			procs = append(procs, fmt.Sprintf("%s %d", p, r.Requests[p]))
		}
		kind := string(c.kind)
		if c.boots {
			kind = "booting " + kind
		}
		t.Logf("%s of %d nodes: %v wall, %v virtual, %d allocs, %d MB, %.1f rpc/node (%s), %.1f hooks/node",
			kind, c.n, wall.Round(time.Millisecond), r.Virtual, after.Mallocs-before.Mallocs,
			(after.TotalAlloc-before.TotalAlloc)>>20, float64(r.total())/float64(c.n), strings.Join(procs, ", "),
			float64(r.Hooks)/float64(c.n))
	}
}
