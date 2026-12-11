package bringup_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	imagecontract "github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/sdk/bringup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// descriptor is a chalktest descriptor that bootstraps the cluster on the first coordinator and
// has the coordinators join one at a time, then the other nodes; join takes extra join fields.
const descriptor = `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest",
	"facts": {"hook": "facts"},
	"roles": {"coordinator": "node.name.startsWith('cp')"},
	"bootstrap": {"select": "role.coordinator", "actions": [{"hook": "bootstrap", "on": "target"}],
		"clusterId": "string(steps.bootstrap.facts.id)", "clusterIdOf": "node.status.chalktest.id"},
	"join": {"order": [{"select": "role.coordinator", "maxParallel": 1}, {"select": "!role.coordinator"}],
		"joined": "node.status.chalktest.joined", "timeout": "10s"%s}}`

type facts struct {
	ID     string `json:"id"`
	Joined bool   `json:"joined"`
}

// lab is the bring-up of the cluster lab of cp1, cp2 and w1, whose image carries descriptor
// with the extra join fields and declares secretstest's materials, and whose simulated nodes
// answer facts of the cluster c1, joined. Record records the bootstrap in the secrets.
type lab struct {
	bringup.Cluster
	sim     *simnode.Cluster
	secrets *clustersecrets.Secrets
	lines   []string
}

func newLab(t *testing.T, join string) *lab {
	t.Helper()
	return newLabWith(t, join, "")
}

// newLabWith is newLab whose cluster.yaml is endpoints, when given, in place of delivertest's.
func newLabWith(t *testing.T, join, endpoints string) *lab {
	t.Helper()
	path := delivertest.Lab(t, "cp1", "cp2", "w1")
	if endpoints != "" {
		delivertest.WriteFile(t, filepath.Join(filepath.Dir(path), "cluster.yaml"), endpoints)
	}
	image := filepath.Join(filepath.Dir(path), "images", "test-metal")
	orch := fmt.Sprintf(descriptor, join)
	table := simnode.Table(t, secretstest.Flavor,
		hook.Read("facts", func(context.Context, hook.Call, hook.None) hook.Result[facts] { return hook.OK(facts{}, "") }),
		hook.Write("bootstrap", func(context.Context, hook.Call, hook.None) hook.Result[facts] { return hook.OK(facts{}, "") },
			hook.Reasons("BOOTSTRAPPED")))
	declared, err := json.Marshal(secretstest.Declarations())
	if err != nil {
		t.Fatal(err)
	}
	delivertest.WriteFile(t, filepath.Join(image, "orchestration.json"), orch)
	delivertest.WriteFile(t, filepath.Join(image, "hooks.json"), string(table))
	delivertest.WriteFile(t, filepath.Join(image, imagecontract.SecretsFile), string(declared))
	fc := delivertest.Load(t, path)
	var nodes []*simnode.Node
	for _, n := range []string{"cp1", "cp2", "w1"} {
		nodes = append(nodes, &simnode.Node{Name: n, HookFacts: map[string]map[string]any{"facts": {"id": "c1", "joined": true}, "bootstrap": {"id": "c1"}}})
	}
	sec := secretstest.Cluster(t, "lab", time.Now())
	l := &lab{sim: simnode.New("lab", []byte(orch), table, nodes...), secrets: &sec}
	l.Cluster = bringup.Cluster{
		Setup: &runsetup.Setup{Nodes: l.sim, Cluster: deliver.NewCluster(fc, nil, nil), Secrets: l.secrets, Executor: "test"},
		Poll:  time.Second,
		Say:   func(format string, args ...any) { l.lines = append(l.lines, fmt.Sprintf(format, args...)) },
		Record: func(_ context.Context, id string) error {
			return l.secrets.SetInitialized(id, time.Now())
		},
	}
	return l
}

func (l *lab) said() string { return strings.Join(l.lines, "\n") + "\n" }

// An uninitialized cluster bootstraps on the first coordinator, which gets its materials first,
// records the cluster's ID, and has the nodes without materials join wave by wave, under a token
// the store holds; an initialized cluster whose nodes report its ID does nothing again.
func TestClusterBootstrapsAndJoins(t *testing.T) {
	l := newLab(t, "")
	store := &engine.MemoryStore{}
	if err := l.Run(t.Context(), store); err != nil {
		t.Fatalf("%v\n%s", err, l.said())
	}
	out := l.said()
	for _, want := range []string{"bootstrap lab on cp1\n  materials cp1\n  bootstrap on cp1: OK", "  store     lab initialized, cluster ID c1\n",
		"  materials cp2\njoin cp2: joined\n  materials w1\njoin w1: joined\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("said lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "join cp1") {
		t.Errorf("cp1, which bootstrapped, joined too:\n%s", out)
	}
	if i := l.secrets.Initialized; i == nil || i.ID != "c1" {
		t.Fatalf("initialized %+v", i)
	}
	for name, n := range l.sim.Nodes {
		if n.Materials == nil {
			t.Errorf("%s holds no materials", name)
		}
	}
	if rec, _, err := store.Load(t.Context()); err != nil || rec == nil || rec.Fence.Generation == 0 {
		t.Errorf("the store holds %+v, %v; want a token", rec, err)
	}

	l.lines = nil
	if err := l.Run(t.Context(), store); err != nil || len(l.lines) != 0 {
		t.Errorf("a second bring-up: %v\n%s", err, l.said())
	}
	for _, n := range l.sim.Nodes {
		n.HookFacts["facts"] = map[string]any{"id": "c2", "joined": true}
	}
	if err := l.Run(t.Context(), store); err == nil || !strings.Contains(err.Error(), "cp1 reports the cluster ID c2, but the secrets file records c1") {
		t.Errorf("another cluster ID: %v", err)
	}
}

// OnJoined hears the node that bootstrapped once its bootstrap answered, and each node once joined
// holds for it, in that order.
func TestClusterReportsJoinedNodes(t *testing.T) {
	l := newLab(t, "")
	var joined []string
	l.OnJoined = func(_ context.Context, node string) { joined = append(joined, node) }
	if err := l.Run(t.Context(), &engine.MemoryStore{}); err != nil {
		t.Fatalf("%v\n%s", err, l.said())
	}
	if want := []string{"cp1", "cp2", "w1"}; !slices.Equal(joined, want) {
		t.Errorf("joined %v, want %v", joined, want)
	}
}

// A node that holds materials already but is in Await is waited for and reported once joined
// holds; one that is not in Await is left alone.
func TestClusterAwaitsNodesWithMaterials(t *testing.T) {
	l := newLab(t, "")
	store := &engine.MemoryStore{}
	if err := l.Run(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	var joined []string
	l.OnJoined = func(_ context.Context, node string) { joined = append(joined, node) }
	l.Await = []string{"w1"}
	l.lines = nil
	if err := l.Run(t.Context(), store); err != nil {
		t.Fatalf("%v\n%s", err, l.said())
	}
	if !slices.Equal(joined, []string{"w1"}) || !strings.Contains(l.said(), "join w1: joined\n") {
		t.Errorf("joined %v\n%s", joined, l.said())
	}
	testwait.Bubble(t, func(t *testing.T) {
		l.sim.Nodes["w1"].HookFacts["facts"] = map[string]any{"id": "c1", "joined": false}
		if err := l.Run(t.Context(), store); err == nil || !strings.Contains(err.Error(), "w1 did not join within") {
			t.Errorf("an awaited node that never joins: %v", err)
		}
	})
}

// A cluster without secrets, or without cluster files, is not brought up and takes no token.
func TestClusterWithoutSecretsOrFleet(t *testing.T) {
	l := newLab(t, "")
	l.Setup.Secrets = nil
	store := &engine.MemoryStore{}
	if err := l.Run(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	l.Setup.Secrets, l.Setup.Cluster = l.secrets, deliver.NewCluster(nil, nil, nil)
	if err := l.Run(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	if rec, _, _ := store.Load(t.Context()); rec != nil || len(l.sim.History()) != 0 || len(l.lines) != 0 {
		t.Errorf("record %+v, history %v, said %q", rec, l.sim.History(), l.lines)
	}
}

// A node that does not join within join.timeout stops the bring-up; an endpoint join.endpoints
// names that no Endpoint document is stops it before any node joins.
func TestClusterJoinFails(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		l := newLab(t, "")
		l.sim.Nodes["cp2"].HookFacts["facts"] = map[string]any{"id": "c1", "joined": false}
		if err := l.Run(t.Context(), &engine.MemoryStore{}); err == nil || !strings.Contains(err.Error(), `cp2 did not join within 10s: joined "node.status.chalktest.joined" does not hold`) {
			t.Errorf("a node that does not join: %v", err)
		}
	})
	l := newLab(t, `, "endpoints": "['nope']"`)
	if err := l.Run(t.Context(), &engine.MemoryStore{}); err == nil || err.Error() != "join.endpoints names nope, which no Endpoint document of cluster lab is" {
		t.Errorf("an unknown endpoint: %v", err)
	}
	if l.sim.Nodes["cp2"].Materials != nil {
		t.Error("cp2 got its materials before the endpoints answered")
	}
}

// The endpoints join.endpoints names must answer TCP and TLS before a node joins: a TLS listener
// lets the nodes join, a closed port stops the bring-up before any does. Neither Say nor
// Setup.Output.Say is needed.
func TestClusterJoinsBehindEndpoints(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	endpoint := func(port int) string {
		return fmt.Sprintf("apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: api}\nspec: {addresses: [127.0.0.1], ports: [{name: apiserver, port: %d}]}\n", port)
	}
	l := newLabWith(t, `, "endpoints": "['api']"`, endpoint(srv.Listener.Addr().(*net.TCPAddr).Port))
	l.Say = nil
	if err := l.Run(t.Context(), &engine.MemoryStore{}); err != nil {
		t.Fatal(err)
	}
	for name, n := range l.sim.Nodes {
		if n.Materials == nil {
			t.Errorf("%s holds no materials", name)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	l = newLabWith(t, `, "endpoints": "['api']"`, endpoint(closed))
	l.Say = nil
	want := fmt.Sprintf("cluster lab: an endpoint does not answer, so no node joins yet: api 127.0.0.1:%d (apiserver): TCP refused, TLS -", closed)
	if err := l.Run(t.Context(), &engine.MemoryStore{}); err == nil || err.Error() != want {
		t.Errorf("a closed endpoint: %v, want %s", err, want)
	}
	if l.sim.Nodes["cp2"].Materials != nil {
		t.Error("cp2 got its materials though the endpoint did not answer")
	}
}

// Without Say the bring-up says its lines through Setup.Output.Say.
func TestClusterSaysThroughSetupOutput(t *testing.T) {
	l := newLab(t, "")
	var lines []string
	l.Say = nil
	l.Setup.Output.Say = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	if err := l.Run(t.Context(), &engine.MemoryStore{}); err != nil {
		t.Fatal(err)
	}
	if len(lines) == 0 || lines[0] != "bootstrap lab on cp1" || len(l.lines) != 0 {
		t.Errorf("Output.Say heard %q, Say %q", lines, l.lines)
	}
}

// A Cluster without Record is refused before it takes a token or calls a node.
func TestClusterRefusesWithoutRecord(t *testing.T) {
	l := newLab(t, "")
	l.Record = nil
	store := &engine.MemoryStore{}
	if err := l.Run(t.Context(), store); err == nil || !strings.Contains(err.Error(), "no Record") {
		t.Errorf("Run without Record: %v", err)
	}
	if rec, _, _ := store.Load(t.Context()); rec != nil || len(l.sim.History()) != 0 {
		t.Errorf("record %+v, history %v", rec, l.sim.History())
	}
}

// A cluster whose images' bundle cannot be read gives ErrNoBundle, without a token or a call.
func TestClusterWithoutBundle(t *testing.T) {
	path := delivertest.Lab(t, "n1")
	delivertest.WriteFile(t, filepath.Join(filepath.Dir(path), "images", "test-metal", "orchestration.json"), "{")
	fc := delivertest.Load(t, path)
	sim := simnode.New("lab", nil, nil, &simnode.Node{Name: "n1"})
	sec := secretstest.Cluster(t, "lab", time.Now())
	store := &engine.MemoryStore{}
	c := bringup.Cluster{
		Setup:  &runsetup.Setup{Nodes: sim, Cluster: deliver.NewCluster(fc, nil, nil), Secrets: &sec},
		Record: func(context.Context, string) error { return nil },
	}
	if err := c.Run(t.Context(), store); !errors.Is(err, bringup.ErrNoBundle) {
		t.Errorf("Run = %v, want ErrNoBundle", err)
	}
	if rec, _, _ := store.Load(t.Context()); rec != nil || len(sim.History()) != 0 {
		t.Errorf("record %+v, history %v", rec, sim.History())
	}
}

// Each node is reported once per bring-up: the node that bootstrapped is not reported again when
// Await names it, and a name Await gives twice is reported once.
func TestClusterReportsEachNodeOnce(t *testing.T) {
	l := newLab(t, "")
	var joined []string
	l.OnJoined = func(_ context.Context, node string) { joined = append(joined, node) }
	l.Await = []string{"cp1", "w1"}
	store := &engine.MemoryStore{}
	if err := l.Run(t.Context(), store); err != nil {
		t.Fatalf("%v\n%s", err, l.said())
	}
	if want := []string{"cp1", "cp2", "w1"}; !slices.Equal(joined, want) {
		t.Errorf("a fresh cluster awaiting cp1: joined %v, want %v\n%s", joined, want, l.said())
	}
	joined, l.lines = nil, nil
	l.Await = []string{"w1", "w1"}
	if err := l.Run(t.Context(), store); err != nil {
		t.Fatalf("%v\n%s", err, l.said())
	}
	if !slices.Equal(joined, []string{"w1"}) || strings.Count(l.said(), "join w1: joined") != 1 {
		t.Errorf("w1 awaited twice: joined %v\n%s", joined, l.said())
	}
}

// slowNodes is the simulated cluster whose calls of a node in slow answer only after the delay,
// whatever their context: a node whose answer reaches the bring-up late.
type slowNodes struct {
	flavor.Nodes
	slow  map[string]bool
	delay time.Duration
}

func (n slowNodes) Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
	err := n.Nodes.Call(ctx, node, fn)
	if n.slow[node] {
		time.Sleep(n.delay)
	}
	return err
}

// join.timeout bounds the wait for an awaited node: a facts hook that never answers stops the
// bring-up once it ran out, as does a joined that holds only in an answer after it.
func TestClusterAwaitWithinTimeout(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		l := newLab(t, "")
		store := &engine.MemoryStore{}
		if err := l.Run(t.Context(), store); err != nil {
			t.Fatal(err)
		}
		l.Await = []string{"w1"}
		l.sim.Nodes["w1"].Script = map[string][]string{"facts": {"HANG"}}
		if err := l.Run(t.Context(), store); err == nil || !strings.Contains(err.Error(), "w1 did not join within 10s") {
			t.Errorf("a facts hook that never answers: %v", err)
		}
		l.sim.Nodes["w1"].Script = nil
		l.Setup.Nodes = slowNodes{Nodes: l.sim, slow: map[string]bool{"w1": true}, delay: 20 * time.Second}
		if err := l.Run(t.Context(), store); err == nil || !strings.Contains(err.Error(), "w1 did not join within 10s") {
			t.Errorf("joined that holds only after join.timeout: %v", err)
		}
	})
}

// An awaited node is waited for after the nodes without materials got theirs: w1, which holds its
// materials, joins only once cp2, which lost them, has them again.
func TestClusterAwaitsAfterDelivering(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		l := newLab(t, "")
		store := &engine.MemoryStore{}
		if err := l.Run(t.Context(), store); err != nil {
			t.Fatal(err)
		}
		cp2, w1 := l.sim.Nodes["cp2"], l.sim.Nodes["w1"]
		cp2.Materials = nil
		l.sim.Answer = func(c simnode.Call) (string, bool) {
			if c.Node == "w1" && c.Hook == "facts" {
				w1.HookFacts["facts"] = map[string]any{"id": "c1", "joined": cp2.Materials != nil}
			}
			return "", false
		}
		var joined []string
		l.OnJoined = func(_ context.Context, node string) { joined = append(joined, node) }
		l.Await = []string{"w1"}
		l.lines = nil
		if err := l.Run(t.Context(), store); err != nil {
			t.Fatalf("%v\n%s", err, l.said())
		}
		if want := []string{"cp2", "w1"}; !slices.Equal(joined, want) {
			t.Errorf("joined %v, want %v\n%s", joined, want, l.said())
		}
	})
}
