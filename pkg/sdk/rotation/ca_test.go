package rotation_test

import (
	"slices"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation/rotationtest"
)

// The node CA's rotation runs in one go: every node trusts the new node CA besides the old one at
// its accept, serves a certificate of it after the refresh, and trusts it alone after the finish;
// the cluster CAs stay.
func TestNodeCARotationRunsInOneGo(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	before := store.Secrets()
	var said []string
	sayInto(d, &said)
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true}
	p := stepUntil(t, d, store, c.RotationNodes("a", "b"), req, func(p rotation.Progress) bool {
		if p.WaitingFor.Proceed != nil {
			t.Fatalf("the node CA's rotation paused: %+v", p.WaitingFor.Proceed)
		}
		return p.Finished != nil
	})
	if f := p.Finished; f.Target.Name != clustersecrets.TargetNodeCA || f.State == "" || f.Advice != "" {
		t.Errorf("finished %+v", f)
	}
	s := store.Secrets()
	if secretstest.NodeCA(t, s) == secretstest.NodeCA(t, before) || s.CA.Current.CertKey() != before.CA.Current.CertKey() {
		t.Fatal("the node CA did not change, or the cluster CA did")
	}
	fp := rotationtest.Fingerprint(t, secretstest.NodeCA(t, s).Certificate)
	for name, n := range c.Nodes {
		if !n.ServesNodeCA(fp) || clusterCAs(n) != 1 || len(n.Cert.NodeCAs()) != 1 {
			t.Errorf("%s: serves the new node CA %v, trusts %d cluster CAs", name, n.ServesNodeCA(fp), clusterCAs(n))
		}
	}
	for _, want := range []string{
		"  a trusts the 1 cluster CA and the 2 node issuers of the secrets",
		"  no node renews node certificates itself; nothing to deliver",
		"  a serves a certificate of the new node CA",
		"  b serves a certificate of the new node CA",
	} {
		if !slices.Contains(said, want) {
			t.Errorf("said %q, want %q", said, want)
		}
	}
}

// A node that serves a certificate of the new node CA before the Driver sends it one, as after a
// restart, is left alone and said to serve one already.
func TestRefreshLeavesARenewedNodeAlone(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	var said []string
	sayInto(d, &said)
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true}
	nodes := c.RotationNodes("a", "b")
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Rotation.Phase == clustersecrets.PhaseRefresh && !p.Rotation.Applied
	})
	// a takes its certificate while b is down; the Driver then restarts.
	setDown(c.Nodes["b"], true)
	if _, err := d.Step(t.Context(), store, nodes, req); err != nil {
		t.Fatal(err)
	}
	setDown(c.Nodes["b"], false)
	c.TakeEvents()
	said = nil
	restarted := &rotation.Driver{Client: "rotation-test"}
	sayInto(restarted, &said)
	if p, err := restarted.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionApplied {
		t.Fatalf("%+v, %v; want the refresh applied", p, err)
	}
	if events := c.TakeEvents(); !slices.Equal(events, []string{"b node certificate"}) {
		t.Errorf("events %v, want b's certificate alone", events)
	}
	if !slices.Contains(said, "  a serves a certificate of the new node CA already") {
		t.Errorf("said %q, want a serving one already", said)
	}
}

// A node added during the node CA's finish still gets a certificate of the new node CA before the
// rotation ends; the nodes that serve one already are sent nothing.
func TestNodeCAFinishRefreshesANodeAddedThen(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c")
	var said []string
	sayInto(d, &said)
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true}
	stepUntil(t, d, store, c.RotationNodes("a", "b"), req, func(p rotation.Progress) bool {
		return p.Rotation.Phase == clustersecrets.PhaseFinish
	})
	c.TakeEvents()
	stepUntil(t, d, store, c.RotationNodes("a", "b", "c"), req, func(p rotation.Progress) bool { return p.Finished != nil })
	// c gets its certificate before the finish has every node trust the new node CA alone.
	if events := c.TakeEvents(); len(events) == 0 || events[0] != "c node certificate" || slices.Contains(events[1:], "a node certificate") || slices.Contains(events[1:], "b node certificate") {
		t.Errorf("events %v, want c's certificate first and no other", events)
	}
	if fp := rotationtest.Fingerprint(t, secretstest.NodeCA(t, store.Secrets()).Certificate); !c.Nodes["c"].ServesNodeCA(fp) {
		t.Error("c does not serve a certificate of the new node CA")
	}
	if !slices.Contains(said, "  c does not serve a certificate of the new node CA yet; sending it one") {
		t.Errorf("said %q, want c's certificate named", said)
	}
}

// A node first passed at the cluster CA's finish that still serves a certificate of the old node CA
// trusts the old cluster CA alone, which the secrets no longer accept: the driver cannot reach it,
// so it keeps the finish from being applied rather than the rotation ending without it.
func TestClusterCAFinishWaitsForANodeAddedThen(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c")
	req := beginCA
	req.Proceed = rotation.ProceedFinish
	stepUntil(t, d, store, c.RotationNodes("a", "b"), req, func(p rotation.Progress) bool {
		return p.Rotation.Phase == clustersecrets.PhaseFinish
	})
	for range 3 {
		p, err := d.Step(t.Context(), store, c.RotationNodes("a", "b", "c"), req)
		if err != nil {
			t.Fatal(err)
		}
		if p.Rotation.Applied || len(p.WaitingFor.Nodes) != 1 || p.WaitingFor.Nodes[0].Node != "c" {
			t.Fatalf("%+v; want the finish waiting for c", p)
		}
	}
}

// A node whose image's declarations give it the node CA holds it without a flavor that names it,
// as with a flavor out of tree: the switch delivers it the new node CA, so it holds that alone
// once the rotation finished.
func TestNodeCAHolderByDeclarations(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	var said []string
	sayInto(d, &said)
	declared := &materials.Declarations{APIVersion: materials.APIVersion, Shares: []materials.Share{{To: "node.name == 'a'", Key: []string{materials.NodeCA}}}}
	nodes := c.RotationNodes("a", "b")
	for i := range nodes {
		nodes[i].Declarations = declared
	}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true}
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
	if !slices.Contains(said, "  a renews node certificates with the new node CA") || slices.Contains(said, "  "+rotation.NoNodeCAHolders) {
		t.Errorf("said %q, want a renewing node certificates with the new node CA", said)
	}
	want := rotationtest.Fingerprint(t, secretstest.NodeCA(t, store.Secrets()).Certificate)
	for name, holds := range map[string]bool{"a": true, "b": false} {
		if got := heldNodeCA(t, c.Nodes[name]); (got == want) != holds || !holds && got != "" {
			t.Errorf("%s holds the node CA %q, want the new one %v", name, got, holds)
		}
	}
}

// heldNodeCA is the fingerprint of the node CA in the node's materials, empty without one.
func heldNodeCA(t *testing.T, n *rotationtest.Node) string {
	t.Helper()
	n.Mu.Lock()
	defer n.Mu.Unlock()
	if n.Materials == nil {
		return ""
	}
	for _, m := range n.Materials.Materials {
		if m.Name == materials.NodeCA {
			return rotationtest.Fingerprint(t, string(m.Current))
		}
	}
	return ""
}
