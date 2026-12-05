package rotation_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// tokenDeclarations declare a random clusterToken every node holds with its key.
func tokenDeclarations() *materials.Declarations {
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Materials:  map[string]materials.Material{"clusterToken": {Type: materials.Random, Bytes: 32}},
		Shares:     []materials.Share{{To: "true", Key: []string{"clusterToken"}}},
	}
}

// newTokenCluster serves the nodes of cluster db-a, whose images declare tokenDeclarations, beside
// the Kubernetes cluster lab.
func newTokenCluster(t *testing.T, names ...string) (*rotationtest.Cluster, *rotationtest.Store, *rotation.Driver, []rotation.Node) {
	t.Helper()
	s := secretstest.Kubernetes(t, "lab", time.Now())
	if _, err := s.Sync([]clustersecrets.ClusterDeclarations{{Name: "db-a", Declarations: tokenDeclarations()}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var specs []rotationtest.Spec
	for _, name := range names {
		specs = append(specs, rotationtest.Spec{Name: name, Cluster: "db-a"})
	}
	c := rotationtest.New(t, s, specs)
	nodes := c.RotationNodes(names...)
	for i := range nodes {
		nodes[i].Declarations = tokenDeclarations()
	}
	return c, rotationtest.NewStore(t, s), &rotation.Driver{Client: "rotation-test"}, nodes
}

// delivered is the clusterToken the node holds: its current value and how many it accepts.
func delivered(t *testing.T, n *rotationtest.Node) ([]byte, int) {
	t.Helper()
	n.Mu.Lock()
	defer n.Mu.Unlock()
	if n.Materials == nil {
		return nil, 0
	}
	for _, m := range n.Materials.Materials {
		if m.Name == "clusterToken" {
			return m.Current, len(m.Accepted)
		}
	}
	return nil, 0
}

// A material no flavor rotates is rotated generically: accept delivers every holder its materials
// with the new value accepted, switch makes it current, refresh delivers again, and finish drops
// the old one, with no pause.
func TestStepRotatesAMaterialGenerically(t *testing.T) {
	c, store, d, nodes := newTokenCluster(t, "v1", "v2")
	old := store.Secrets().Clusters["db-a"].Materials["clusterToken"].Current.Value
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "db-a", Name: "clusterToken"}, Declarations: tokenDeclarations(), Begin: true}
	var next []byte
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		if p.WaitingFor.Proceed != nil || p.WaitingFor.Guard != nil {
			t.Fatalf("the generic rotation waits at %+v", p.WaitingFor)
		}
		s := store.Secrets()
		if r := s.Clusters["db-a"].Rotation; r != nil && r.Phase == clustersecrets.PhaseAccept && r.Applied {
			next = s.Clusters["db-a"].Materials["clusterToken"].Next.Value
			for _, n := range c.Nodes {
				if current, accepted := delivered(t, n); !bytes.Equal(current, old) || accepted != 1 {
					t.Errorf("%s holds the old value %v and %d accepted after the accept", n.Name, bytes.Equal(current, old), accepted)
				}
			}
		}
		return p.Finished != nil
	})
	if f := p.Finished; f.Target.Name != "clusterToken" || f.State != "every holder has the new value only" {
		t.Errorf("finished %+v", f)
	}
	s := store.Secrets()
	if s.Clusters["db-a"].Rotation != nil || !bytes.Equal(s.Clusters["db-a"].Materials["clusterToken"].Current.Value, next) || next == nil {
		t.Fatal("the rotation did not make the next value current")
	}
	for _, n := range c.Nodes {
		if current, accepted := delivered(t, n); !bytes.Equal(current, next) || accepted != 0 {
			t.Errorf("%s holds the new value %v and %d accepted after the finish", n.Name, bytes.Equal(current, next), accepted)
		}
	}
}

// holdingFlavor names its holders of the node CA.
type holdingFlavor struct {
	pruningFlavor
	holders []string
}

func (f holdingFlavor) NodeCAHolders(flavor.Cluster) []string { return f.holders }

// The node CA holders are checked on every Step: a holder whose image cannot be delivered the
// node CA, as one that joined the rotation's nodes after its begin, stops the phase.
func TestHoldersCheckedEveryStep(t *testing.T) {
	c, store, d := newLab(t, "cp1", "cp2", "cp3")
	holders := &holdingFlavor{pruningFlavor: pruningFlavor{name: "holding", pruned: new([]clustersecrets.Target), ended: new(bool), store: store}}
	d.Flavors = flavor.Set{holders}
	// Every node of the image gets the node CA with its key.
	holding := &materials.Declarations{APIVersion: materials.APIVersion, Shares: []materials.Share{{To: "true", Key: []string{materials.NodeCA}}}}
	nodes := c.RotationNodes("cp1", "cp2")
	for i := range nodes {
		nodes[i].Declarations = holding
	}
	holders.holders = []string{"cp1", "cp2"}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true}
	if _, err := d.Step(t.Context(), store, nodes, req); err != nil {
		t.Fatal(err)
	}
	// cp3 runs an image whose declarations give it no node CA.
	d.Flavors = flavor.Set{holdingFlavor{pruningFlavor: holders.pruningFlavor, holders: []string{"cp1", "cp2", "cp3"}}}
	withoutNodeCA := &materials.Declarations{APIVersion: materials.APIVersion}
	more := append(nodes, rotation.Node{Name: "cp3", Address: c.Addrs["cp3"], Cluster: "lab", Declarations: withoutNodeCA})
	_, err := d.Step(t.Context(), store, more, req)
	if err == nil || !strings.Contains(err.Error(), "cp3 holds the node CA, but the materials its image declares give it no nodeCA") {
		t.Errorf("a Step with a holder that cannot hold the node CA: %v", err)
	}
}

// The OS CA's rotation runs on the nodes of every cluster: each trusts its own cluster's node CA,
// and gets a certificate of it.
func TestOSCARotationOverEveryCluster(t *testing.T) {
	s := secretstest.Kubernetes(t, "lab", time.Now())
	if err := s.AddCluster("edge", "router", time.Now()); err != nil {
		t.Fatal(err)
	}
	c := rotationtest.New(t, s, []rotationtest.Spec{{Name: "cp1"}, {Name: "r1", Cluster: "edge"}})
	store := rotationtest.NewStore(t, s)
	d := &rotation.Driver{Client: "rotation-test"}
	nodes := c.RotationNodes("cp1", "r1")
	req := rotation.Request{Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Begin: true, Proceed: rotation.ProceedFinish}
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
	if !p.Finished.Target.IsOSCA() {
		t.Errorf("finished %+v", p.Finished)
	}
	after := store.Secrets()
	for name, cluster := range map[string]string{"cp1": "lab", "r1": "edge"} {
		ca, err := after.NodeCAOf(cluster)
		if err != nil {
			t.Fatal(err)
		}
		n := c.Nodes[name]
		if !n.ServesNodeCA(rotationtest.Fingerprint(t, ca.Certificate)) {
			t.Errorf("%s does not serve a certificate of the node CA of %s", name, cluster)
		}
		if got := n.Cert.NodeCAs(); len(got) != 1 {
			t.Errorf("%s trusts %d node CAs", name, len(got))
		}
		if osCAs(n) != 1 {
			t.Errorf("%s trusts %d OS CAs after the finish", name, osCAs(n))
		}
	}
}

// A rotation whose material the cluster's images stopped declaring since its begin continues as
// the generic rotation of the materials its record names.
func TestStepContinuesARotationOfADroppedMaterial(t *testing.T) {
	_, store, d, nodes := newTokenCluster(t, "v1")
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "db-a", Name: "clusterToken"}, Declarations: tokenDeclarations(), Begin: true}
	if _, err := d.Step(t.Context(), store, nodes, req); err != nil {
		t.Fatal(err)
	}
	req.Begin, req.Declarations = false, &materials.Declarations{APIVersion: materials.APIVersion}
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
	if p.Finished.Target.Name != "clusterToken" || store.Secrets().Clusters["db-a"].Rotation != nil {
		t.Errorf("finished %+v", p.Finished)
	}
}

// pend makes the node report units as pending, and stuck those a delivery leaves pending.
func pend(n *rotationtest.Node, pending, stuck []string) {
	n.Mu.Lock()
	defer n.Mu.Unlock()
	n.Pending, n.Stuck = pending, stuck
}

// A phase delivered to a node whose granted units do not run with their materials is not applied:
// the driver delivers again, which restarts them, and waits while they stay pending, naming them.
// It moves on once they run with the materials, though the node held them all along.
func TestStepWaitsForPendingUnits(t *testing.T) {
	c, store, d, nodes := newTokenCluster(t, "v1", "v2")
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "db-a", Name: "clusterToken"}, Declarations: tokenDeclarations(), Begin: true}
	pend(c.Nodes["v1"], nil, []string{"db.service"})
	for range 5 {
		p, err := d.Step(t.Context(), store, nodes, req)
		if err != nil {
			t.Fatal(err)
		}
		req.Begin = false
		if r := p.Rotation; r == nil || r.Phase != clustersecrets.PhaseAccept || r.Applied {
			t.Fatalf("the rotation moved on to %+v while db.service on v1 is pending", r)
		}
	}
	p, err := d.Step(t.Context(), store, nodes, req)
	if err != nil {
		t.Fatal(err)
	}
	if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "v1" || w[0].Failed || !strings.Contains(w[0].Err.Error(), "db.service") || !strings.Contains(w[0].Err.Error(), "chalkctl logs v1 --unit=db.service, see chalkctl status v1") || strings.Contains(w[0].Err.Error(), "systemctl") {
		t.Fatalf("waiting for %+v, want v1 with db.service named", w)
	}
	// db.service starts once restarted again; a new Driver, as of a resumed run, delivers again
	// although v1 holds its materials.
	pend(c.Nodes["v1"], []string{"db.service"}, nil)
	d = &rotation.Driver{Client: "rotation-test"}
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Rotation != nil && p.Rotation.Phase == clustersecrets.PhaseSwitch
	})
	if n := c.Nodes["v1"]; len(n.Pending) != 0 {
		t.Errorf("v1 reports %v pending, want them restarted by another delivery", n.Pending)
	}
}

// A node that could not read its granted units' states confirms nothing: its materials section
// carries an error in place of the pending units.
func TestUnitsRestartedRefusesAnUnreadMaterialsSection(t *testing.T) {
	st := &nodev1.StatusResponse{Errors: []*nodev1.SectionError{{Section: "materials", Message: "read which granted units run with their files: systemctl did not answer"}}}
	err := rotation.UnitsRestarted("v1", st)
	if err == nil || !strings.Contains(err.Error(), "systemctl did not answer") {
		t.Errorf("err = %v, want the materials section's error", err)
	}
	if err := rotation.UnitsRestarted("v1", &nodev1.StatusResponse{}); err != nil {
		t.Errorf("a node without materials: %v", err)
	}
}
