package engine

import (
	"fmt"
	"strings"
	"testing"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// An upgrade follows its images' descriptor, one per flavor: images of one flavor whose bundles
// differ are refused before anything is sent.
func TestUpgradeImagesCarryOneDescriptor(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		other := acmeDescriptor(t, `"holdNote": "fenced"`)
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		req := acmeUpgrade(c, acmeImage(t, d))
		gpu := acmeImage(t, other)
		gpu.ImageName, gpu.Root = "acme-gpu", root(3)
		req.Images["db-3"] = gpu
		_, err := e.Plan(t.Context(), req)
		if err == nil || !strings.Contains(err.Error(), "the images of the acmedb flavor carry different orchestration descriptors: ") ||
			!strings.Contains(err.Error(), "acme-2 sha256:") || !strings.Contains(err.Error(), "(db-1, db-2)") ||
			!strings.Contains(err.Error(), "acme-gpu sha256:") || !strings.Contains(err.Error(), "(db-3); build them from the same flavor version") {
			t.Errorf("err = %v", err)
		}
		for _, ev := range c.Events() {
			if !strings.HasPrefix(ev, "hook facts ") {
				t.Errorf("the refused plan changed the nodes: %q", ev)
			}
		}
	})
}

// A reboot follows the descriptor the flavor's nodes run, which must be one across the cluster.
func TestRebootRefusesTwoRunningDescriptors(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		nodes := acmeNodes(3, "")
		nodes[2].Orchestration, nodes[2].Hooks = acmeDescriptor(t, `"holdNote": "fenced"`), acmeHooks(t)
		c, e, _ := acmeLab(t, d, nodes...)
		_, err := e.Plan(t.Context(), Request{Kind: KindReboot, Nodes: []string{"db-1"}, All: c.Cluster().NodeNames()})
		if err == nil || !strings.Contains(err.Error(), "the nodes of the acmedb flavor run different orchestration descriptors: ") ||
			!strings.Contains(err.Error(), "(db-1, db-2)") || !strings.HasSuffix(err.Error(), "(db-3); finish the upgrade first: chalkctl upgrade") {
			t.Errorf("err = %v", err)
		}
	})
}

// A recovering upgrade follows no descriptor: it calls no hook, not even the facts hook.
func TestRecoverCallsNoHook(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`]}}`)
		c, e, out := acmeLab(t, d, acmeNodes(3, "")...)
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.Recover = true
		rec, err := runAll(t, e, req)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := c.Calls(); len(got) != 0 {
			t.Errorf("hook calls %q", got)
		}
		if !rec.Inputs.Recover || rec.State != Succeeded {
			t.Errorf("record %+v", rec)
		}
	})
}

// A rollback follows the descriptor of the image it boots: the one a node of the cluster runs
// that runs that image already, else the one staged in an inactive slot, which nodes whose slot
// serves none follow too, else the one the nodes run.
func TestRollbackFollowsItsImage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T, nodes []*simnode.Node, other []byte)
		target bool
	}{
		{"run by another node", func(t *testing.T, nodes []*simnode.Node, other []byte) {
			nodes[2].Running, nodes[2].Orchestration, nodes[2].Hooks = root(2), other, acmeHooks(t)
		}, true},
		{"staged on one node", func(t *testing.T, nodes []*simnode.Node, other []byte) {
			nodes[0].Staged, nodes[0].StagedOrchestration, nodes[0].StagedHooks = root(2), other, acmeHooks(t)
		}, true},
		{"no contract of it", func(*testing.T, []*simnode.Node, []byte) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				d := acmeDescriptor(t, "")
				other := acmeDescriptor(t, `"holdNote": "fenced"`)
				nodes := acmeNodes(3, "")
				for _, n := range nodes[:2] {
					n.Previous = root(2)
				}
				tc.setup(t, nodes, other)
				c, e, _ := acmeLab(t, d, nodes...)
				if _, err := e.Plan(t.Context(), Request{Kind: KindRollback, Nodes: []string{"db-1", "db-2"}, All: c.Cluster().NodeNames()}); err != nil {
					t.Fatal(err)
				}
				want := orchestration.Digest(d, acmeHooks(t))
				if tc.target {
					want = orchestration.Digest(other, acmeHooks(t))
				}
				if p := e.descriptors()["acmedb"]; p == nil || p.c.Bundle.Digest != want {
					t.Errorf("the run follows %v, want %s", p, want)
				}
			})
		})
	}
}

// A recovering run reads the core API alone: an image whose orchestration does not load stops
// neither an upgrade nor a delivery.
func TestRecoverReadsNoContract(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		nodes := acmeNodes(3, "")
		for _, n := range nodes {
			n.Orchestration, n.Hooks = []byte("{"), acmeHooks(t)
		}
		c, e, out := acmeLab(t, d, nodes...)
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.Recover = true
		if _, err := runAll(t, e, req); err != nil {
			t.Fatalf("upgrade: %v\n%s", err, out)
		}
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial = c, c.Dial
		if _, err := runAll(t, e2, Request{Kind: KindDeliver, Nodes: []string{"db-2"}, Named: []string{"db-2"}, All: c.Cluster().NodeNames(), Recover: true}); err != nil {
			t.Fatalf("delivery: %v\n%s", err, out)
		}
	})
}

// An upgrade to the first images of a flavor that carry a descriptor reads of the nodes what the
// descriptor reads: their config, and their facts from the facts hook the images they run have.
func TestUpgradeIntroducesADescriptor(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [`+quorumGate+`]}},
			"constraints": [{"name": "same-documents", "rule": "cluster.nodes.all(n, n.after.change.documents.size() == 0)", "message": "'the documents change'"}]`)
		nodes := acmeNodes(3, "")
		for _, n := range nodes {
			n.Config = databaseDoc(3)
		}
		c := simnode.New("lab", nil, acmeHooks(t), nodes...)
		_, e, out := acmeLab(t, d)
		e.Nodes, e.Dial = c, c.Dial
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "quorum"); len(got) != 1 || !strings.HasPrefix(got[0], "quorum on db-2 ") {
			t.Errorf("quorum calls %q", got)
		}
	})
}

// Images of one flavor whose hook tables differ, and that carry no descriptor, orchestrate
// nothing apart: an upgrade to them goes ahead.
func TestHookTablesAloneAreNoDescriptors(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := simnode.New("lab", nil, acmeHooks(t), acmeNodes(2, "")...)
		_, e, out := acmeLab(t, nil)
		e.Nodes, e.Dial = c, c.Dial
		req := acmeUpgrade(c, simnode.Image{ImageName: "acme-2", Root: root(2), Hooks: acmeHooks(t)})
		req.Images["db-2"] = simnode.Image{ImageName: "acme-3", Root: root(3), Hooks: simnode.Table(t, "acmedb", readHook[none, acmeFacts]("facts"))}
		if _, err := e.Plan(t.Context(), req); err != nil {
			t.Errorf("%v\n%s", err, out)
		}
	})
}

// databaseDoc is a Database document of the size.
func databaseDoc(size int) string {
	return fmt.Sprintf("apiVersion: acme.dev/v1\nkind: Database\nname: main\nspec:\n  size: %d\n", size)
}

// node.desired.image of a node an upgrade gives an image without facts has none, not the facts of
// the image the node runs.
func TestDesiredImageWithoutFacts(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		if _, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatal(err)
		}
		p := e.descriptors()["acmedb"]
		o, _ := e.seenAs("db-1")
		o.Image = map[string]any{"edition": "old"}
		e.see("db-1", o)
		desired := p.nodeVars("db-1")["desired"].(map[string]any)["image"].(map[string]any)
		if len(desired) != 0 {
			t.Errorf("desired image %v, want no facts", desired)
		}
		if running := p.nodeVars("db-2")["desired"].(map[string]any)["image"]; running == nil {
			t.Error("db-2, which the run leaves alone, has no desired image")
		}
	})
}

// An image's flavor-facts.json is node.image, numbers kept exact; facts that are no object are
// none.
func TestImageFacts(t *testing.T) {
	got := imageFacts([]byte(`{"kubelet": "1.36", "minors": 2}`))
	if got["kubelet"] != "1.36" || fmt.Sprint(got["minors"]) != "2" || len(got) != 2 {
		t.Errorf("the facts are %v", got)
	}
	if got := imageFacts([]byte(`[1]`)); got != nil {
		t.Errorf("facts of a list are %v", got)
	}
}

// node.materials is what the node's status reports of its materials, and a node that holds none
// has none.
func TestNodeMaterials(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		nodes := acmeNodes(2, "")
		nodes[0].Materials = &nodev1.MaterialsStatus{Cluster: "lab", StoreVersion: 4, Materials: []*nodev1.MaterialDigest{{Name: "ca", Type: "x509-ca", Digest: "sha256:aa"}}}
		c, e, _ := acmeLab(t, d, nodes...)
		if _, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatal(err)
		}
		p := e.descriptors()["acmedb"]
		m := p.nodeVars("db-1")["materials"].(map[string]any)
		if m["storeVersion"] != int64(4) || m["materials"].(map[string]any)["ca"].(map[string]any)["type"] != "x509-ca" {
			t.Errorf("db-1's materials %v", m)
		}
		if m := p.nodeVars("db-2")["materials"].(map[string]any); len(m["materials"].(map[string]any)) != 0 {
			t.Errorf("db-2's materials %v", m)
		}
	})
}
