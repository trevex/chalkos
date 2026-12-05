package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk/engine/enginetest"
)

// The acmedb flavor's hooks, as the spec's examples write them.
type (
	acmeFacts struct {
		Member bool `json:"member"`
		Leader bool `json:"leader"`
	}
	excludingArgs struct {
		Excluding string `json:"excluding"`
	}
	awayArgs struct {
		Away string `json:"away"`
	}
	nodeArgs struct {
		Node string `json:"node"`
	}
	healthFacts struct {
		Healthy bool     `json:"healthy"`
		Down    []string `json:"down"`
	}
	none = hook.None
)

func readHook[A, F any](name string, opts ...hook.Option) hook.Handler {
	return hook.Read(name, func(context.Context, hook.Call, A) hook.Result[F] {
		var f F
		return hook.OK(f, "")
	}, opts...)
}

func writeHook[A any](name string, opts ...hook.Option) hook.Handler {
	return hook.Write(name, func(context.Context, hook.Call, A) hook.Result[none] { return hook.OK(none{}, "") }, opts...)
}

// acmeHooks is acmedb's hook table.
func acmeHooks(t *testing.T) []byte {
	return enginetest.Table(t, "acmedb",
		readHook[none, acmeFacts]("facts"),
		readHook[none, healthFacts]("health", hook.Reasons("LAGGING")),
		readHook[excludingArgs, none]("quorum", hook.Reasons("LAGGING")),
		readHook[none, none]("gate", hook.Reasons("LAGGING")),
		readHook[none, none]("caught-up", hook.Reasons("LAGGING")),
		writeHook[awayArgs]("leader-transfer", hook.Reasons("NOT_NOW")),
		writeHook[nodeArgs]("member-remove", hook.Reasons("NOT_A_MEMBER")),
		writeHook[none]("drain"),
		writeHook[none]("uncordon"),
	)
}

// acmeDescriptor is the descriptor of the JSON fields given, of the acmedb flavor, with its facts
// hook and the roles voter and leader, and member for every node.
func acmeDescriptor(t *testing.T, fields string) []byte {
	t.Helper()
	d := `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "facts": {"hook": "facts"},
		"roles": {"voter": "node.status.acmedb.member", "leader": "node.status.acmedb.leader", "member": "true"}`
	if fields != "" {
		d += ", " + fields
	}
	d += "}"
	var v any
	if err := json.Unmarshal([]byte(d), &v); err != nil {
		t.Fatalf("descriptor: %v\n%s", err, d)
	}
	b, err := orchestration.Load([]byte(d), acmeHooks(t))
	if err != nil {
		t.Fatal(err)
	}
	if problems := orchestration.Check(b, nil); len(problems) > 0 {
		t.Fatalf("the descriptor does not check: %q", problems)
	}
	return []byte(d)
}

// acmeNodes are db-1… of acmedb, running the root hash 1…, voters, with db-2 the leader unless
// leader names another.
func acmeNodes(n int, leader string) []*enginetest.Node {
	if leader == "" {
		leader = "db-2"
	}
	var nodes []*enginetest.Node
	for i := range n {
		name := "db-" + string(rune('1'+i))
		nodes = append(nodes, &enginetest.Node{
			Name: name, Running: root(1), Version: "v1",
			Facts: map[string]any{"member": true, "leader": name == leader},
		})
	}
	return nodes
}

// acmeLab is a cluster of the nodes whose images carry the descriptor, with an engine of it.
func acmeLab(t *testing.T, descriptor []byte, nodes ...*enginetest.Node) (*enginetest.Cluster, *Engine, *lines) {
	t.Helper()
	c := enginetest.New("lab", descriptor, acmeHooks(t), nodes...)
	var out lines
	e := &Engine{
		Nodes: c, Executor: "test", Say: out.say, Warn: out.say, Dial: c.Dial, FrontEnd: testFrontEnd{},
		Poll: time.Second, Grace: time.Minute, GateWait: time.Minute, TrialEnd: time.Minute,
	}
	return c, e, &out
}

// acmeImage is the image of root hash 2… whose bundle is the descriptor's.
func acmeImage(t *testing.T, descriptor []byte) enginetest.Image {
	return enginetest.Image{ImageName: "acme-2", Root: root(2), Orchestration: descriptor, Hooks: acmeHooks(t)}
}

// acmeUpgrade is the request that upgrades the names, else every node, to the image.
func acmeUpgrade(c *enginetest.Cluster, img Image, names ...string) Request {
	all := c.Cluster().NodeNames()
	if len(names) == 0 {
		names = all
	}
	images := map[string]Image{}
	for _, name := range names {
		images[name] = img
	}
	return Request{Kind: KindUpgrade, Nodes: names, All: all, Images: images}
}

// runAll plans, starts and runs the request; the record is nil when the plan refused it.
func runAll(t *testing.T, e *Engine, req Request) (*Record, error) {
	t.Helper()
	return runIn(t.Context(), e, req)
}

// runIn is runAll in ctx.
func runIn(ctx context.Context, e *Engine, req Request) (*Record, error) {
	rec, err := e.Plan(ctx, req)
	if err != nil {
		return nil, err
	}
	ctx, _, err = e.Start(ctx, rec)
	if err != nil {
		return rec, err
	}
	err = e.Run(ctx)
	return e.Record(), err
}

// resumeIn plans req, whose Resume names the run, resumes it and runs it in ctx.
func resumeIn(ctx context.Context, e *Engine, req Request) (*Record, error) {
	planned, err := e.Plan(ctx, req)
	if err != nil {
		return nil, err
	}
	ctx, _, err = e.Resume(ctx, planned)
	if err == nil {
		err = e.Run(ctx)
	}
	return e.Record(), err
}

// callsOf are the cluster's hook calls of the hook, as "quorum on db-2 for db-1 …".
func callsOf(c *enginetest.Cluster, hookName string) []string {
	var out []string
	for _, call := range c.Calls() {
		if strings.HasPrefix(call, hookName+" on ") {
			out = append(out, call)
		}
	}
	return out
}

// reboots are the nodes rebooted, in order.
func reboots(c *enginetest.Cluster) []string {
	var out []string
	for _, ev := range c.Events() {
		if name, ok := strings.CutPrefix(ev, "reboot "); ok {
			out = append(out, name)
		}
	}
	return out
}
