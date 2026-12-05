package engine

import (
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk/engine/enginetest"
	"github.com/trevex/chalkos/pkg/testwait"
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
		setup  func(t *testing.T, nodes []*enginetest.Node, other []byte)
		target bool
	}{
		{"run by another node", func(t *testing.T, nodes []*enginetest.Node, other []byte) {
			nodes[2].Running, nodes[2].Orchestration, nodes[2].Hooks = root(2), other, acmeHooks(t)
		}, true},
		{"staged on one node", func(t *testing.T, nodes []*enginetest.Node, other []byte) {
			nodes[0].Staged, nodes[0].StagedOrchestration, nodes[0].StagedHooks = root(2), other, acmeHooks(t)
		}, true},
		{"no contract of it", func(*testing.T, []*enginetest.Node, []byte) {}, false},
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
