package bringup_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	imagecontract "github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/sdk/bringup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// descriptor is a chalktest descriptor that bootstraps the cluster on the first coordinator and
// has the coordinators join one at a time, then the other nodes; join takes extra join fields.
const descriptor = `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest",
	"facts": {"hook": "facts"},
	"roles": {"coordinator": "node.name.startsWith('cp')"},
	"bootstrap": {"select": "role.coordinator", "actions": [{"hook": "bootstrap", "on": "target"}],
		"clusterId": "string(steps.bootstrap.facts.id)", "clusterIdOf": "node.status.chalktest.id"},
	"join": {"order": [{"select": "role.coordinator", "maxParallel": 1}, {"select": "!role.coordinator"}],
		"joined": "node.status.chalktest.joined", "timeout": "1ns"%s}}`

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
	path := delivertest.Lab(t, "cp1", "cp2", "w1")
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
	set, fc := delivertest.Load(t, path)
	var nodes []*simnode.Node
	for _, n := range []string{"cp1", "cp2", "w1"} {
		nodes = append(nodes, &simnode.Node{Name: n, HookFacts: map[string]map[string]any{"facts": {"id": "c1", "joined": true}, "bootstrap": {"id": "c1"}}})
	}
	sec := secretstest.Cluster(t, "lab", time.Now())
	l := &lab{sim: simnode.New("lab", []byte(orch), table, nodes...), secrets: &sec}
	l.Cluster = bringup.Cluster{
		Setup: &runsetup.Setup{Nodes: l.sim, Cluster: deliver.NewCluster(set, fc, nil, nil), Secrets: l.secrets, Executor: "test"},
		Poll:  time.Second,
		Say:   func(format string, args ...any) { l.lines = append(l.lines, fmt.Sprintf(format, args...)) },
		Record: func(_ context.Context, id string) error {
			return l.secrets.SetInitialized("lab", id, time.Now())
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
	if i := l.secrets.InitializedOf("lab"); i == nil || i.ID != "c1" {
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

// A cluster without secrets, or without fleet documents, is not brought up and takes no token.
func TestClusterWithoutSecretsOrFleet(t *testing.T) {
	l := newLab(t, "")
	l.Setup.Secrets = nil
	store := &engine.MemoryStore{}
	if err := l.Run(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	l.Setup.Secrets, l.Setup.Cluster = l.secrets, deliver.NewCluster(nil, nil, nil, nil)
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
	l := newLab(t, "")
	l.sim.Nodes["cp2"].HookFacts["facts"] = map[string]any{"id": "c1", "joined": false}
	if err := l.Run(t.Context(), &engine.MemoryStore{}); err == nil || !strings.Contains(err.Error(), `cp2 did not join within 1ns: joined "node.status.chalktest.joined" does not hold`) {
		t.Errorf("a node that does not join: %v", err)
	}
	l = newLab(t, `, "endpoints": "['nope']"`)
	if err := l.Run(t.Context(), &engine.MemoryStore{}); err == nil || err.Error() != "join.endpoints names nope, which no Endpoint document of cluster lab is" {
		t.Errorf("an unknown endpoint: %v", err)
	}
	if l.sim.Nodes["cp2"].Materials != nil {
		t.Error("cp2 got its materials before the endpoints answered")
	}
}

// Say is optional.
func TestClusterSaysNothingWithoutSay(t *testing.T) {
	l := newLab(t, "")
	l.Say = nil
	if err := l.Run(t.Context(), &engine.MemoryStore{}); err != nil {
		t.Fatal(err)
	}
}
