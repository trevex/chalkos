package rotation_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation/rotationtest"
)

// tokenDeclarations declare a random clusterToken every node holds with its key.
func tokenDeclarations() *materials.Declarations {
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Materials:  map[string]materials.Material{"clusterToken": {Type: materials.Random, Bytes: 32}},
		Shares:     []materials.Share{{To: "true", Key: []string{"clusterToken"}}},
		GrantTo:    map[string][]string{"db.service": {"clusterToken"}},
	}
}

// tokenSecrets are the secrets of cluster db-a, whose images declare tokenDeclarations.
func tokenSecrets(t *testing.T) clustersecrets.Secrets {
	t.Helper()
	s, err := clustersecrets.Generate("db-a", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sync(tokenDeclarations(), time.Now()); err != nil {
		t.Fatal(err)
	}
	return s
}

// newTokenCluster serves the nodes of cluster db-a, whose images declare tokenDeclarations.
func newTokenCluster(t *testing.T, names ...string) (*rotationtest.Cluster, *rotationtest.Store, *rotation.Driver, []rotation.Node) {
	t.Helper()
	s := tokenSecrets(t)
	var specs []rotationtest.Spec
	for _, name := range names {
		specs = append(specs, rotationtest.Spec{Name: name})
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
	old := store.Secrets().Materials["clusterToken"].Current.Value
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "db-a", Name: "clusterToken"}, Declarations: tokenDeclarations(), Begin: true}
	var next []byte
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		if len(p.WaitingFor.Guards) > 0 {
			t.Fatalf("the generic rotation waits at %+v", p.WaitingFor)
		}
		s := store.Secrets()
		if r := s.Rotation; r != nil && r.Phase == clustersecrets.PhaseAccept && r.Applied {
			next = s.Materials["clusterToken"].Next.Value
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
	if s.Rotation != nil || !bytes.Equal(s.Materials["clusterToken"].Current.Value, next) || next == nil {
		t.Fatal("the rotation did not make the next value current")
	}
	for _, n := range c.Nodes {
		if current, accepted := delivered(t, n); !bytes.Equal(current, next) || accepted != 0 {
			t.Errorf("%s holds the new value %v and %d accepted after the finish", n.Name, bytes.Equal(current, next), accepted)
		}
	}
}

// holdingFlavor names its holders of the node issuer.
type holdingFlavor struct {
	holders []string
}

func (holdingFlavor) Name() string                                { return "holding" }
func (f holdingFlavor) NodeIssuerHolders(flavor.Cluster) []string { return f.holders }

// The node issuer holders are checked on every Step: a holder whose image cannot be delivered the
// node issuer, as one that joined the rotation's nodes after its begin, stops the phase.
func TestHoldersCheckedEveryStep(t *testing.T) {
	c, store, d := newLab(t, "cp1", "cp2", "cp3")
	holders := &holdingFlavor{}
	d.Flavors = flavor.Set{holders}
	// Every node of the image gets the node issuer with its key.
	holding := &materials.Declarations{APIVersion: materials.APIVersion, Shares: []materials.Share{{To: "true", Key: []string{materials.NodeIssuer}}}}
	nodes := c.RotationNodes("cp1", "cp2")
	for i := range nodes {
		nodes[i].Declarations = holding
	}
	holders.holders = []string{"cp1", "cp2"}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeIssuer}, Begin: true}
	if _, err := d.Step(t.Context(), store, nodes, req); err != nil {
		t.Fatal(err)
	}
	// cp3 runs an image whose declarations give it no node issuer.
	d.Flavors = flavor.Set{holdingFlavor{holders: []string{"cp1", "cp2", "cp3"}}}
	withoutNodeIssuer := &materials.Declarations{APIVersion: materials.APIVersion}
	more := append(nodes, rotation.Node{Name: "cp3", Address: c.Addrs["cp3"], Declarations: withoutNodeIssuer})
	_, err := d.Step(t.Context(), store, more, req)
	if err == nil || !strings.Contains(err.Error(), "cp3 holds the node issuer, but the materials its image declares give it no nodeIssuer") {
		t.Errorf("a Step with a holder that cannot hold the node issuer: %v", err)
	}
}

// The cluster CA's rotation runs on every node of the cluster: each trusts the new CA alone at
// the end, and serves a certificate of the node issuer the new CA signed anew.
func TestClusterCARotation(t *testing.T) {
	s := secretstest.Cluster(t, "lab", time.Now())
	c := rotationtest.New(t, s, []rotationtest.Spec{{Name: "cp1"}, {Name: "w1"}})
	store := rotationtest.NewStore(t, s)
	d := &rotation.Driver{Client: "rotation-test"}
	nodes := c.RotationNodes("cp1", "w1")
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetCA}, Begin: true, FinishNow: true}
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
	if !p.Finished.Target.IsCA() {
		t.Errorf("finished %+v", p.Finished)
	}
	after := store.Secrets()
	if after.CA.Current.Certificate == s.CA.Current.Certificate || after.NodeIssuer.Current.Key != s.NodeIssuer.Current.Key {
		t.Error("the rotation did not replace the cluster CA, or replaced the node issuer's key")
	}
	for _, name := range []string{"cp1", "w1"} {
		n := c.Nodes[name]
		if !n.ServesNodeIssuer(rotationtest.Fingerprint(t, after.NodeIssuer.Current.Certificate)) {
			t.Errorf("%s does not serve a certificate of the re-signed node issuer", name)
		}
		if got := n.Cert.NodeIssuers(); len(got) != 1 {
			t.Errorf("%s trusts %d node issuers", name, len(got))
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
	if p.Finished.Target.Name != "clusterToken" || store.Secrets().Rotation != nil {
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

// A unit not granted the rotated material, nor a leaf issued from it, holds up no step while it is
// pending.
func TestStepPassesUnitsOfOtherMaterials(t *testing.T) {
	c, store, d, nodes := newTokenCluster(t, "v1", "v2")
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "db-a", Name: "clusterToken"}, Declarations: tokenDeclarations(), Begin: true}
	pend(c.Nodes["v1"], nil, []string{"backup.service"})
	if _, err := d.Step(t.Context(), store, nodes, req); err != nil {
		t.Fatal(err)
	}
	req.Begin = false
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Rotation != nil && p.Rotation.Phase == clustersecrets.PhaseSwitch
	})
}

// UnitsRestarted waits for every pending unit without units to wait for, and for none with an
// empty list.
func TestUnitsRestartedWithoutUnits(t *testing.T) {
	st := &nodev1.StatusResponse{Materials: &nodev1.MaterialsStatus{PendingUnits: []string{"backup.service"}}}
	if err := rotation.UnitsRestarted("v1", st, nil); err == nil || !strings.Contains(err.Error(), "backup.service") {
		t.Errorf("UnitsRestarted without units = %v, want backup.service pending", err)
	}
	if err := rotation.UnitsRestarted("v1", st, []string{}); err != nil {
		t.Errorf("UnitsRestarted with no units = %v, want none pending", err)
	}
}

// UnitsGranted are the units granted one of the materials or a leaf issued from one.
func TestUnitsGranted(t *testing.T) {
	d := &materials.Declarations{
		Leaves:  map[string]materials.LeafSpec{"client": {From: "ca"}},
		GrantTo: map[string][]string{"a.service": {"client"}, "b.service": {"ca"}, "c.service": {"clusterToken", materials.Node}},
	}
	if got := d.UnitsGranted([]string{"ca"}); !slices.Equal(got, []string{"a.service", "b.service"}) {
		t.Errorf("UnitsGranted(ca) = %v", got)
	}
	if got := d.UnitsGranted([]string{"clusterToken"}); !slices.Equal(got, []string{"c.service"}) {
		t.Errorf("UnitsGranted(clusterToken) = %v", got)
	}
}

// A node that could not read its granted units' states confirms nothing: its materials section
// carries an error in place of the pending units.
func TestUnitsRestartedRefusesAnUnreadMaterialsSection(t *testing.T) {
	st := &nodev1.StatusResponse{Errors: []*nodev1.SectionError{{Section: "materials", Message: "read which granted units run with their files: systemctl did not answer"}}}
	err := rotation.UnitsRestarted("v1", st, []string{"db.service"})
	if err == nil || !strings.Contains(err.Error(), "systemctl did not answer") {
		t.Errorf("err = %v, want the materials section's error", err)
	}
	if err := rotation.UnitsRestarted("v1", &nodev1.StatusResponse{}, []string{"db.service"}); err != nil {
		t.Errorf("a node without materials: %v", err)
	}
}

// A begin of a group whose x509-ca asks to be cross-signed, while its CA was made before
// crossSign was set, warns that the rotation goes without a cross certificate; the next rotation
// cross-signs the CA the first made, and warns of nothing.
func TestStepWarnsOfACAItCannotCrossSign(t *testing.T) {
	c, store, d := newLab(t, "a")
	decl := secretstest.Declarations()
	ca := decl.Materials["ca"]
	ca.CrossSign = true
	decl.Materials["ca"] = ca
	nodes := c.RotationNodes("a")
	for i := range nodes {
		nodes[i].Declarations = decl
	}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: "cas"}, Declarations: decl, Begin: true}
	p, err := d.Step(t.Context(), store, nodes, req)
	if err != nil || p.Saved != rotation.TransitionBegin {
		t.Fatalf("begin: %v, saved %v", err, p.Saved)
	}
	want := "materials.ca asks to be cross-signed, and its current CA cannot sign one (made before crossSign was set): clients that trust it alone lose servers of the new CA from the switch until they are refreshed; the next rotation cross-signs"
	if !slices.Contains(p.Warnings, want) || len(p.Warnings) != 1 {
		t.Fatalf("warnings %q", p.Warnings)
	}
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
	p, err = d.Step(t.Context(), store, nodes, req)
	if err != nil || p.Saved != rotation.TransitionBegin {
		t.Fatalf("the next begin: %v, saved %v", err, p.Saved)
	}
	if len(p.Warnings) != 0 || store.Secrets().CrossSignedOf("ca") == "" {
		t.Fatalf("the next rotation: warnings %q, cross-signed %t", p.Warnings, store.Secrets().CrossSignedOf("ca") != "")
	}
}
