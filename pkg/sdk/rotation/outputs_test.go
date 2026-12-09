package rotation_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/operation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
)

// tracked are outputs as a caller keeps them; Derived lists those of the materials named.
type tracked []rotation.TrackedOutput

func (t tracked) Derived(_ context.Context, materials []string) ([]rotation.TrackedOutput, error) {
	var out []rotation.TrackedOutput
	for _, o := range t {
		if slices.ContainsFunc(o.Materials, func(v operation.MaterialVersion) bool { return slices.Contains(materials, v.Name) }) {
			out = append(out, o)
		}
	}
	return out, nil
}

// The finish waits for the outputs of the rotated materials whose versions differ from the
// secrets': one issued before the rotation is stale, one refreshed after the accept phase was
// applied is not, an expired one and one of another material do not count. finishNow passes
// the guard.
func TestStepWaitsForStaleOutputs(t *testing.T) {
	c, store, d := newLab(t, "a")
	nodes := c.RotationNodes("a")
	for i := range nodes {
		nodes[i].Declarations = secretstest.Declarations()
	}
	versions := func(names ...string) []operation.MaterialVersion {
		v, err := operation.Versions(store.Secrets(), names)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := versions("ca")
	outputs := tracked{
		{ID: "/home/op/admin.kubeconfig", Operation: "chalktest/kubeconfig", Materials: before, Refresh: "chalkctl run chalktest kubeconfig --user admin"},
		{ID: "/home/op/old.kubeconfig", Operation: "chalktest/kubeconfig", Materials: before, Expires: time.Now().Add(-time.Hour)},
		{ID: "/home/op/token", Operation: "chalktest/token", Materials: versions("tokenKey")},
	}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: "cas"}, Declarations: secretstest.Declarations(), Begin: true, Outputs: outputs}
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return len(p.WaitingFor.Guards) > 0 })
	g := p.WaitingFor.Guards
	if len(g) != 1 || g[0].Kind != rotation.GuardOutputs || g[0].Name != "outputs" || !g[0].Overridable || p.RequeueAfter != rotation.GuardRequeue {
		t.Fatalf("guards %+v", g)
	}
	if len(g[0].Outputs) != 1 || g[0].Outputs[0].ID != "/home/op/admin.kubeconfig" || !slices.Equal(g[0].Outputs[0].Changed, []string{"ca"}) {
		t.Fatalf("stale %+v", g[0].Outputs)
	}
	if !strings.HasPrefix(g[0].Reason, "1 output derived from ca was issued by the old value") {
		t.Errorf("reason %q", g[0].Reason)
	}

	// Refreshed now, the output records the versions of the refresh phase, and the finish runs.
	outputs[0].Materials = versions("ca")
	p = stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Saved == rotation.TransitionFinish || len(p.WaitingFor.Guards) > 0
	})
	if p.Saved != rotation.TransitionFinish {
		t.Fatalf("guards %+v after the refresh", p.WaitingFor.Guards)
	}
}

// finishNow passes the Outputs guard and reports it as passed.
func TestFinishNowPassesStaleOutputs(t *testing.T) {
	c, store, d := newLab(t, "a")
	nodes := c.RotationNodes("a")
	for i := range nodes {
		nodes[i].Declarations = secretstest.Declarations()
	}
	v, err := operation.Versions(store.Secrets(), []string{"ca"})
	if err != nil {
		t.Fatal(err)
	}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: "cas"}, Declarations: secretstest.Declarations(), Begin: true, FinishNow: true,
		Outputs: tracked{{ID: "/home/op/admin.kubeconfig", Operation: "chalktest/kubeconfig", Materials: v}}}
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Saved == rotation.TransitionFinish || len(p.WaitingFor.Guards) > 0
	})
	if p.Saved != rotation.TransitionFinish || len(p.Passed) != 1 || p.Passed[0].Kind != rotation.GuardOutputs || len(p.Passed[0].Outputs) != 1 {
		t.Fatalf("saved %v, waiting for %+v, passed %+v", p.Saved, p.WaitingFor.Guards, p.Passed)
	}
}

// Without Outputs, or for the cluster CA, which changes no material, the guard never holds.
func TestNoOutputsNoGuard(t *testing.T) {
	c, store, d := newLab(t, "a")
	nodes := c.RotationNodes("a")
	for i := range nodes {
		nodes[i].Declarations = secretstest.Declarations()
	}
	cas := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: "cas"}, Declarations: secretstest.Declarations(), Begin: true}
	if p := stepUntil(t, d, store, nodes, cas, func(p rotation.Progress) bool { return p.Finished != nil || len(p.WaitingFor.Guards) > 0 }); p.Finished == nil {
		t.Fatalf("the rotation without outputs waits for %+v", p.WaitingFor.Guards)
	}
	req := beginCA
	req.FinishNow = true
	req.Outputs = tracked{{ID: "x", Materials: []operation.MaterialVersion{{Name: "ca", Issuer: "sha256:000000000000"}}}}
	p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Saved == rotation.TransitionFinish || len(p.WaitingFor.Guards) > 0
	})
	if p.Saved != rotation.TransitionFinish || slices.ContainsFunc(p.Passed, func(g rotation.Guard) bool { return g.Kind == rotation.GuardOutputs }) {
		t.Fatalf("the cluster CA's rotation waits for %+v, passed %+v", p.WaitingFor.Guards, p.Passed)
	}
}

// A rotation of a material no output derives from, as a symmetric key, asks for no versions.
func TestOutputsOfOtherMaterials(t *testing.T) {
	c, store, d := newLab(t, "a")
	nodes := c.RotationNodes("a")
	for i := range nodes {
		nodes[i].Declarations = secretstest.Declarations()
	}
	v, err := operation.Versions(store.Secrets(), []string{"ca"})
	if err != nil {
		t.Fatal(err)
	}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Declarations: secretstest.Declarations(), Begin: true,
		Outputs: tracked{{ID: "/home/op/admin.kubeconfig", Materials: v}}}
	if p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil || len(p.WaitingFor.Guards) > 0 }); p.Finished == nil {
		t.Fatalf("the rotation waits for %+v", p.WaitingFor.Guards)
	}
}
