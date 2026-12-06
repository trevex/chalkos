package engine

import (
	"reflect"
	"testing"

	"github.com/trevex/chalkos/pkg/testwait"
)

// The roles and the cluster's variables are made once per read of the nodes and are the ones made
// afresh; a constraint's cluster with the nodes' after does not change them, and a read of the
// nodes drops them.
func TestClusterVarsOncePerRead(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"constraints": [{"name": "same-image", "rule": "cluster.nodes.all(n, n.after.image == cluster.nodes[0].after.image)", "message": "'the nodes would run different images'"}]`)
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		rec, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d)))
		if err != nil {
			t.Fatal(err)
		}
		p := e.policies["acmedb"].(*descriptorPolicy)
		cached, err := p.clusterVars()
		if err != nil {
			t.Fatal(err)
		}
		fresh, err := p.newClusterVars()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(cached, fresh) {
			t.Errorf("cached cluster %v, made afresh %v", cached, fresh)
		}
		role, err := p.roleMap("db-2")
		if err != nil {
			t.Fatal(err)
		}
		if fresh, err := p.rolesOver(map[string]any{"node": p.nodeVars("db-2"), "flags": p.flags}, "db-2"); err != nil || !reflect.DeepEqual(role, fresh) {
			t.Errorf("cached roles %v, made afresh %v (%v)", role, fresh, err)
		}

		after, err := p.afterCluster()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := after["nodes"].([]any)[0].(map[string]any)["after"]; !ok {
			t.Errorf("the constraint's cluster has no after: %v", after)
		}
		if again, _ := p.clusterVars(); !reflect.DeepEqual(again, fresh) {
			t.Errorf("afterCluster changed the cached cluster: %v", again)
		}
		if err := p.stageConstraints(&rec.Plan[0]); err != nil {
			t.Fatal(err)
		}
		if again, _ := p.clusterVars(); !reflect.DeepEqual(again, fresh) {
			t.Errorf("stageConstraints changed the cached cluster: %v", again)
		}

		e.refresh(t.Context())
		p.mu.Lock()
		dropped := p.cluster == nil && p.roles == nil
		p.mu.Unlock()
		if !dropped {
			t.Error("a read of the nodes kept the cached roles and cluster")
		}
	})
}
