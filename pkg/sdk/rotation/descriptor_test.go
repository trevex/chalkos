package rotation_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation/rotationtest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// tokenRotation is a descriptor of the flavor db whose rotation of clusterToken is rotations, and
// its hooks: ready, current and drained read, restart and reencrypt write.
func tokenRotation(t *testing.T, rot string) *orchestration.Bundle {
	t.Helper()
	read := func(name string) hook.Handler {
		return hook.Read(name, func(context.Context, hook.Call, hook.None) hook.Result[hook.None] { return hook.OK(hook.None{}, "") })
	}
	write := func(name string) hook.Handler {
		return hook.Write(name, func(context.Context, hook.Call, hook.None) hook.Result[hook.None] { return hook.OK(hook.None{}, "") })
	}
	table := simnode.Table(t, "db", read("ready"), read("current"), read("drained"), write("restart"), write("reencrypt"))
	desc := `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "db", "roles": {"coordinator": "node.name != 'c'"},
		"rotations": {"clusterToken": ` + rot + `}}`
	b, err := orchestration.Load([]byte(desc), table)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newDeclared is newTokenCluster's lab with the bundle's hooks, restart and reencrypt writing,
// and the request of a rotation of clusterToken with the bundle.
func newDeclared(t *testing.T, b *orchestration.Bundle, names ...string) (*rotationtest.Cluster, *rotationtest.Store, *rotation.Driver, []rotation.Node, rotation.Request) {
	t.Helper()
	c, store, d, nodes := newTokenCluster(t, names...)
	c.Flavor, c.Writes = "db", map[string]bool{"restart": true, "reencrypt": true}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "db-a", Name: "clusterToken"}, Declarations: tokenDeclarations(), Bundle: b, Begin: true}
	return c, store, d, nodes, req
}

// script sets the node's answers of the hook.
func script(n *rotationtest.Node, hook string, answers ...string) {
	n.Mu.Lock()
	defer n.Mu.Unlock()
	if n.Script == nil {
		n.Script = map[string][]string{}
	}
	n.Script[hook] = answers
}

// The nodes each selects take a phase one at a time: before passes on a node before it gets its
// materials, the hooks run on it after them, and the next node's turn comes once gate passes on
// it. The other holders get their materials after them. A phase in which a node already holds
// its materials, as the refresh, runs no hook on it.
func TestDeclaredRotationInTurn(t *testing.T) {
	b := tokenRotation(t, `{"each": "role.coordinator", "before": {"hook": "ready"}, "gate": {"hook": "current"}, "hooks": [{"hook": "restart", "on": "target"}]}`)
	c, store, d, nodes, req := newDeclared(t, b, "a", "b", "c")
	var said []string
	sayInto(d, &said)
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionBegin })
	c.TakeEvents()
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionApplied })
	if p.Rotation.Phase != clustersecrets.PhaseAccept {
		t.Fatalf("applied %+v, want the accept", p.Rotation)
	}
	events := c.TakeEvents()
	at := func(event string) int {
		i := slices.Index(events, event)
		if i < 0 {
			t.Fatalf("no event %q in %q", event, events)
		}
		return i
	}
	order := []string{
		"hook ready on a for a: OK", "a materials", "hook restart on a for a: OK", "hook current on a for a: OK",
		"hook ready on b for b: OK", "b materials", "hook restart on b for b: OK", "hook current on b for b: OK",
		"c materials",
	}
	for i := 1; i < len(order); i++ {
		if at(order[i-1]) > at(order[i]) {
			t.Errorf("%q before %q: %q", order[i], order[i-1], events)
		}
	}
	for _, e := range events {
		if strings.HasPrefix(e, "hook") && strings.Contains(e, " on c") {
			t.Errorf("a hook ran on c, which each does not select: %q", e)
		}
	}
	if !slices.Contains(said, "  a applied the accept phase") || !slices.Contains(said, "  c holds its materials as the secrets have them") {
		t.Errorf("said %q", said)
	}
	// The switch delivers again, the refresh nothing.
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Rotation.Phase == clustersecrets.PhaseRefresh && p.Rotation.Applied
	})
	c.TakeEvents()
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
	if events := c.TakeEvents(); !slices.Contains(events, "hook restart on b for b: OK") {
		t.Errorf("the finish ran no hook on b: %q", events)
	}
}

// A node counts once gate answers OK on it: a RETRY or a DENIED keeps the phase waiting for it,
// with the hook's answer, and before holds back its turn alike.
func TestDeclaredRotationGate(t *testing.T) {
	b := tokenRotation(t, `{"before": {"hook": "ready"}, "gate": {"hook": "current"}}`)
	c, store, d, nodes, req := newDeclared(t, b, "a", "b")
	script(c.Nodes["a"], "current", "RETRY 5s components restart", "DENIED STALE old files", "OK")
	script(c.Nodes["b"], "ready", "DENIED LAGGING b is behind", "OK")
	// The begin, then a's delivery.
	for range 2 {
		if _, err := d.Step(t.Context(), store, nodes, req); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []string{
		"current answered RETRY in 5s: components restart",
		"current denied it: db/STALE: old files",
		"ready denied it: db/LAGGING: b is behind",
	} {
		p, err := d.Step(t.Context(), store, nodes, req)
		if err != nil {
			t.Fatal(err)
		}
		if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Err == nil || !strings.Contains(w[0].Err.Error(), want) {
			t.Fatalf("step %d: waiting for %+v, want %s", i, w, want)
		}
	}
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionApplied })
	if p.Rotation.Phase != clustersecrets.PhaseAccept {
		t.Errorf("applied %+v", p.Rotation)
	}
}

// A DENIED answer whose reason is among a step's done counts as OK.
func TestDeclaredRotationDone(t *testing.T) {
	b := tokenRotation(t, `{"gate": {"hook": "current", "done": ["UNUSED"]}}`)
	c, store, d, nodes, req := newDeclared(t, b, "a")
	script(c.Nodes["a"], "current", "DENIED UNUSED nothing to restart")
	if p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionApplied }); p.Rotation.Phase != clustersecrets.PhaseAccept {
		t.Errorf("applied %+v", p.Rotation)
	}
}

// Refresh runs once every node applied the refresh and holds the phase while it answers RETRY.
// The finish waits for finishAfter after the switch and for each of finishGuards, asked together
// and reported together: a RETRY with refreshOnRetry runs refresh again under a step of its own,
// a DENIED holds, a hook that does not answer holds as UNANSWERED and fails nothing, and a guard
// past its expectWithin is overdue. finishNow passes finishAfter and the overridable guards
// without asking them; the one that is not overridable is asked and holds until it answers OK.
func TestDeclaredRotationFinishGuards(t *testing.T) {
	b := tokenRotation(t, `{"each": "role.coordinator", "refresh": {"hook": "reencrypt", "on": {"anyOf": "role.coordinator"}},
		"finishAfter": "duration(string(cluster.nodes.size()) + 'h')",
		"finishGuards": {
			"current": {"hook": "current", "on": {"each": "role.coordinator"}, "expectWithin": "1ns"},
			"drained": {"hook": "drained", "on": {"anyOf": "role.coordinator"}, "refreshOnRetry": true, "overridable": false},
			"ready": {"hook": "ready", "on": {"anyOf": "role.coordinator"}, "when": "rotation.refreshed > rotation.switched"}}}`)
	c, store, d, nodes, req := newDeclared(t, b, "a", "b", "c")
	script(c.Nodes["a"], "reencrypt", "RETRY 1s 3 of 5 objects", "OK")
	script(c.Nodes["a"], "current", "OK", "DENIED recreate 1 Secret holds a token of the old key", "OK")
	script(c.Nodes["b"], "current", "OK")
	script(c.Nodes["a"], "drained", "RETRY 1m 2 objects under the old key", "RETRY 1m 1 object under the old key", "OK")
	script(c.Nodes["a"], "ready", "FAILED disk full", "OK")
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return len(p.WaitingFor.Nodes) == 1 && p.WaitingFor.Nodes[0].What == "reencrypt to finish on a"
	})
	if p.Rotation.Phase != clustersecrets.PhaseRefresh || p.Rotation.Applied {
		t.Fatalf("waiting for reencrypt in %+v", p.Rotation)
	}
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Saved == rotation.TransitionApplied && p.Rotation.Phase == clustersecrets.PhaseRefresh
	})
	c.TakeEvents()
	names := func(gs []rotation.Guard) []string {
		var out []string
		for _, g := range gs {
			out = append(out, g.Name)
		}
		return out
	}
	p, err := d.Step(t.Context(), store, nodes, req)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(p.WaitingFor.Guards); !slices.Equal(got, []string{"finishAfter", "drained", "ready"}) {
		t.Fatalf("guards %q", got)
	}
	g := p.WaitingFor.Guards
	until := store.Secrets().Rotation.Switched.Add(3 * time.Hour)
	if g[0].Kind != rotation.GuardTime || !g[0].Overridable || !g[0].Until.Equal(until) || p.Saved != rotation.TransitionNone {
		t.Fatalf("finishAfter %+v, saved %q; want it until %s", g[0], p.Saved, until)
	}
	if g[1].Kind != rotation.GuardHook || g[1].Overridable || g[1].Hook.Answer != "RETRY" || g[1].Hook.Node != "a" || g[1].Hook.After != time.Minute ||
		g[2].Hook.Answer != "UNANSWERED" || !strings.Contains(g[2].Hook.Message, "disk full") || !g[2].Overridable {
		t.Fatalf("answers %+v, %+v", g[1].Hook, g[2].Hook)
	}
	if p.RequeueAfter != time.Minute {
		t.Errorf("requeue %s, want drained's RETRY delay", p.RequeueAfter)
	}
	if events := c.TakeEvents(); !slices.Contains(events, "hook reencrypt on a: OK") {
		t.Errorf("drained's RETRY did not run refresh again: %q", events)
	}

	// Asked again on the next Step: current denies now, past its expectWithin.
	if p, err = d.Step(t.Context(), store, nodes, req); err != nil {
		t.Fatal(err)
	}
	if got := names(p.WaitingFor.Guards); !slices.Equal(got, []string{"finishAfter", "current", "drained"}) {
		t.Fatalf("guards %q", got)
	}
	if cur := p.WaitingFor.Guards[1]; cur.Hook.Answer != "DENIED db/recreate" || cur.Reason != "1 Secret holds a token of the old key" || !cur.Overdue {
		t.Fatalf("current %+v, %+v", cur, cur.Hook)
	}
	if p.WaitingFor.Guards[2].Overdue {
		t.Errorf("drained is overdue without expectWithin")
	}
	if events := c.TakeEvents(); slices.Contains(events, "hook reencrypt on a: OK") {
		t.Errorf("refresh ran again within the driver's timeout: %q", events)
	}

	// finishNow passes finishAfter, current and ready unasked; drained answers OK and the finish
	// runs.
	req.Begin, req.FinishNow = false, true
	if p, err = d.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionFinish {
		t.Fatalf("finishNow: %+v, %v", p, err)
	}
	if got := names(p.Passed); !slices.Equal(got, []string{"finishAfter", "current", "ready"}) {
		t.Fatalf("passed %q", got)
	}
	if p.Passed[1].Hook != nil || p.Passed[1].Reason != "not asked" {
		t.Errorf("current was asked under finishNow: %+v", p.Passed[1])
	}
	if events := c.TakeEvents(); slices.ContainsFunc(events, func(e string) bool { return strings.HasPrefix(e, "hook current") || strings.HasPrefix(e, "hook ready") }) {
		t.Errorf("finishNow asked an overridable guard: %q", events)
	}
	if p = stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil }); p.Finished.State != "every holder has the new value only" {
		t.Errorf("finished %+v", p.Finished)
	}
}

// A rotation whose each selects no node of the cluster does not begin.
func TestDeclaredRotationWithoutNodes(t *testing.T) {
	b := tokenRotation(t, `{"each": "false"}`)
	_, store, d, nodes, req := newDeclared(t, b, "a")
	if _, err := d.Step(t.Context(), store, nodes, req); err == nil || err.Error() != `the rotation of db-a/clusterToken runs on the nodes its each "false" selects, and it selects none of the nodes of cluster db-a` {
		t.Errorf("Step: %v", err)
	}
}

// A material the descriptor declares no rotation of rotates generically, calling no hook.
func TestUndeclaredRotationIsGeneric(t *testing.T) {
	b := tokenRotation(t, `{}`)
	b.Descriptor.Rotations = map[string]orchestration.Rotation{"otherToken": {Gate: &orchestration.Step{Hook: "current"}}}
	c, store, d, nodes, req := newDeclared(t, b, "a", "b")
	if p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil }); p.Finished.State != "every holder has the new value only" {
		t.Errorf("finished %+v", p.Finished)
	}
	for _, e := range c.TakeEvents() {
		if strings.HasPrefix(e, "hook ") {
			t.Errorf("the generic rotation called %q", e)
		}
	}
}

// A hook of hooks that answers RETRY is asked again after its delay, within the node's delivery;
// a DENIED one fails the delivery.
func TestDeclaredRotationHookRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := tokenSecrets(t)
		c := rotationtest.NewInProcess(t, s, []rotationtest.Spec{{Name: "a"}, {Name: "b"}})
		c.Flavor, c.Writes = "db", map[string]bool{"restart": true}
		script(c.Nodes["a"], "restart", "RETRY 30s restarting", "OK restarted")
		script(c.Nodes["b"], "restart", "DENIED BUSY b is busy")
		nodes := c.RotationNodes("a", "b")
		for i := range nodes {
			nodes[i].Declarations = tokenDeclarations()
		}
		d, store := &rotation.Driver{Call: c.Call}, rotationtest.NewStore(t, s)
		req := rotation.Request{Target: clustersecrets.Target{Cluster: "db-a", Name: "clusterToken"}, Declarations: tokenDeclarations(), Begin: true,
			Bundle: tokenRotation(t, `{"hooks": [{"hook": "restart"}]}`)}
		start := time.Now()
		var p rotation.Progress
		for p.WaitingFor.Nodes == nil || p.WaitingFor.Nodes[0].Node != "b" {
			var err error
			if p, err = d.Step(t.Context(), store, nodes, req); err != nil {
				t.Fatal(err)
			}
		}
		if w := p.WaitingFor.Nodes[0]; !w.Failed || !strings.Contains(w.Err.Error(), "restart denied it: db/BUSY: b is busy") {
			t.Errorf("waiting for %+v, want b's delivery failed", w)
		}
		if events := c.TakeEvents(); !slices.Contains(events, "hook restart on a for a: RETRY 30s restarting") || !slices.Contains(events, "hook restart on a for a: OK restarted") {
			t.Errorf("events %q", events)
		}
		if waited := time.Since(start); waited != 30*time.Second {
			t.Errorf("waited %s, want the RETRY's 30s", waited)
		}
	})
}
