package rotation_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// pruningFlavor records its prunes; err, when set, fails them.
type pruningFlavor struct {
	name   string
	pruned *[]clustersecrets.Target
	// ended is set when the store recorded no rotation at the prune.
	ended *bool
	store *rotationtest.Store
	err   error
}

func (f pruningFlavor) Name() string { return f.name }
func (pruningFlavor) Revoked(context.Context, flavor.Nodes, []string, bool) ([]flavor.Revoked, error) {
	return nil, nil
}
func (pruningFlavor) Refresh(context.Context, flavor.Nodes, []flavor.Revoked) ([]flavor.Refreshed, []flavor.Revoked, error) {
	return nil, nil, nil
}
func (pruningFlavor) Admit(context.Context, flavor.Nodes, string, string, bool) error { return nil }
func (pruningFlavor) NodeCAHolders(flavor.Cluster) []string                           { return nil }
func (f pruningFlavor) Prune(_ context.Context, _ flavor.Nodes, kind clustersecrets.Target) (string, error) {
	*f.pruned = append(*f.pruned, kind)
	*f.ended = !f.store.Secrets().Rotating()
	if f.err != nil {
		return "", f.err
	}
	return "dropped 1 node from the revoked nodes", nil
}

// stepTo steps a rotation past every pause until done says so of its progress.
func stepTo(t *testing.T, d *rotation.Driver, store rotation.Store, nodes []rotation.Node, req rotation.Request, done func(rotation.Progress) bool) rotation.Progress {
	t.Helper()
	req.Begin, req.Proceed = true, rotation.ProceedFinish
	for range 20 {
		p, err := d.Step(t.Context(), store, nodes, req)
		if err != nil {
			t.Fatal(err)
		}
		if done(p) {
			return p
		}
	}
	t.Fatal("the rotation did not get there")
	return rotation.Progress{}
}

// runToEnd steps a rotation past every pause until it ends.
func runToEnd(t *testing.T, d *rotation.Driver, store rotation.Store, nodes []rotation.Node, req rotation.Request) rotation.Progress {
	t.Helper()
	return stepTo(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
}

// recordUnrefreshed has the store record u as the revocations of the cluster not refreshed,
// adding the cluster when the secrets lack it.
func recordUnrefreshed(t *testing.T, store *rotationtest.Store, cluster string, u ...clustersecrets.Unrefreshed) {
	t.Helper()
	s, version, err := store.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Clusters[cluster]; !ok {
		if err := s.AddCluster(cluster, "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	s.Clusters[cluster].PendingRevocations = u
	if err := store.Save(t.Context(), s, version, rotation.TransitionNone); err != nil {
		t.Fatal(err)
	}
}

// The Step that ends a rotation has the flavors prune once the store records its end, and says
// what they dropped.
func TestStepPrunesWhenARotationEnds(t *testing.T) {
	c, store, d := newLab(t, "a")
	var pruned []clustersecrets.Target
	var ended bool
	d.Flavors = flavor.Set{pruningFlavor{name: "pruning", pruned: &pruned, ended: &ended, store: store}}
	p := runToEnd(t, d, store, c.RotationNodes("a"), rotation.Request{Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}})
	if len(pruned) != 1 || !pruned[0].IsOSCA() || !ended {
		t.Errorf("pruned %v, after the end %v; want one prune of the OS CA's rotation once it ended", pruned, ended)
	}
	if len(p.Finished.Pruned) != 1 || p.Finished.Pruned[0] != "dropped 1 node from the revoked nodes" {
		t.Errorf("Finished.Pruned = %q", p.Finished.Pruned)
	}
}

// A Step whose end save conflicts prunes nothing; the Step that then ends the rotation prunes
// once, and no later Step again.
func TestStepPrunesOnceAfterAConflictingEnd(t *testing.T) {
	c, store, d := newLab(t, "a")
	var pruned []clustersecrets.Target
	var ended bool
	d.Flavors = flavor.Set{pruningFlavor{name: "pruning", pruned: &pruned, ended: &ended, store: store}}
	nodes := c.RotationNodes("a")
	req := rotation.Request{Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}}
	stepTo(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Rotation != nil && p.Rotation.Phase == clustersecrets.PhaseFinish && p.Rotation.Applied
	})
	store.Conflict = true
	req.Proceed = rotation.ProceedFinish
	if _, err := d.Step(t.Context(), store, nodes, req); !errors.Is(err, rotation.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if len(pruned) != 0 {
		t.Fatalf("a Step whose end did not save pruned %v", pruned)
	}
	p, err := d.Step(t.Context(), store, nodes, req)
	if err != nil || p.Finished == nil {
		t.Fatalf("the Step after the conflict: %+v, %v; want the end", p, err)
	}
	if _, err := d.Step(t.Context(), store, nodes, req); !errors.Is(err, rotation.ErrNoRotation) {
		t.Fatalf("a Step after the end: %v, want ErrNoRotation", err)
	}
	if len(pruned) != 1 {
		t.Errorf("pruned %v, want one prune", pruned)
	}
}

// A prune that fails is reported apart from the warnings: the rotation ended all the same.
func TestStepReportsAFailedPrune(t *testing.T) {
	c, store, d := newLab(t, "a")
	var pruned []clustersecrets.Target
	var ended bool
	d.Flavors = flavor.Set{pruningFlavor{name: "pruning", pruned: &pruned, ended: &ended, store: store, err: errors.New("the API server does not answer")}}
	p := runToEnd(t, d, store, c.RotationNodes("a"), rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}})
	if f := p.Finished.PruneFailed; len(f) != 1 || f[0] != "the revoked nodes were not pruned: the API server does not answer" || len(p.Warnings) != 0 {
		t.Errorf("PruneFailed %q, warnings %q", f, p.Warnings)
	}
	if len(p.Finished.Pruned) != 0 {
		t.Errorf("Finished.Pruned = %q, want none", p.Finished.Pruned)
	}
	if store.Secrets().Rotating() {
		t.Error("the rotation did not end")
	}
}

// KeepRevoked prunes nothing and says why; a flavor whose revocations the secrets record as not
// refreshed is not asked to prune, though it does not check that itself, while another is.
func TestStepKeepsRevokedNodes(t *testing.T) {
	c, store, d := newLab(t, "a")
	var pruned []clustersecrets.Target
	var ended bool
	d.Flavors = flavor.Set{pruningFlavor{name: "forgetful", pruned: &pruned, ended: &ended, store: store}}
	p := runToEnd(t, d, store, c.RotationNodes("a"), rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, KeepRevoked: true})
	if len(pruned) != 0 || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "the revoked nodes were not pruned: their revocations were not refreshed") {
		t.Errorf("KeepRevoked: pruned %v, warnings %q", pruned, p.Warnings)
	}

	recordUnrefreshed(t, store, "lab", clustersecrets.Unrefreshed{Node: "w1", Listed: true})
	p = runToEnd(t, d, store, c.RotationNodes("a"), rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}})
	if len(pruned) != 0 || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "the forgetful flavor was not asked to prune its revoked nodes: the secrets record the revocations of w1 as not refreshed") {
		t.Errorf("a recorded flavor: pruned %v, warnings %q", pruned, p.Warnings)
	}

	recordUnrefreshed(t, store, "lab")
	recordUnrefreshed(t, store, "edge", clustersecrets.Unrefreshed{Node: "e1"})
	runToEnd(t, d, store, c.RotationNodes("a"), rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}})
	if len(pruned) != 1 {
		t.Error("the flavor was not asked to prune though the secrets record none of the cluster's revocations")
	}
}
