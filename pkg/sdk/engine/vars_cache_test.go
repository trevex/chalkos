package engine

import (
	"reflect"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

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

		// The leader moves to db-3: a read of the nodes gives the new roles.
		unlock := c.Lock()
		c.Nodes["db-2"].Facts = map[string]any{"member": true, "leader": false}
		c.Nodes["db-3"].Facts = map[string]any{"member": true, "leader": true}
		unlock()
		e.refresh(t.Context())
		p.mu.Lock()
		dropped := p.cluster == nil && p.roles == nil
		p.mu.Unlock()
		if !dropped {
			t.Error("a read of the nodes kept the cached roles and cluster")
		}
		for name, leader := range map[string]bool{"db-2": false, "db-3": true} {
			if r, err := p.roleMap(name); err != nil || r["leader"] != leader {
				t.Errorf("%s's roles after the read: %v %v, want leader %v", name, r, err, leader)
			}
		}
		cluster, err := p.clusterVars()
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range cluster["nodes"].([]any) {
			n := v.(map[string]any)
			if want := n["name"] == "db-3"; n["role"].(map[string]any)["leader"] != want {
				t.Errorf("%s in the cluster after the read: leader %v, want %v", n["name"], n["role"].(map[string]any)["leader"], want)
			}
		}
	})
}

// A read of the nodes asks a node for its image's contract only when it runs another image than
// at the read before, and keeps what the contract gave.
func TestObserveAsksContractOfANewImage(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		var mu sync.Mutex
		contracts := map[string]int{}
		c.OnRequest = func(node, procedure string) {
			if strings.HasSuffix(procedure, "/Contract") {
				mu.Lock()
				defer mu.Unlock()
				contracts[node]++
			}
		}
		if _, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d))); err != nil {
			t.Fatal(err)
		}
		before, _ := e.seenAs("db-1")
		mu.Lock()
		asked := contracts["db-1"]
		mu.Unlock()
		if asked == 0 || before.Bundle == nil {
			t.Fatalf("the plan read db-1's contract %d times, bundle %v", asked, before.Bundle)
		}

		e.refresh(t.Context())
		after, _ := e.seenAs("db-1")
		mu.Lock()
		again := contracts["db-1"]
		mu.Unlock()
		if again != asked {
			t.Errorf("a read of db-1, which runs the same image, asked for its contract again")
		}
		if after.Bundle != before.Bundle || !reflect.DeepEqual(after.Image, before.Image) {
			t.Errorf("a read of db-1 dropped its contract: %v, %v", after.Bundle, after.Image)
		}

		// db-1 runs another image, with its own descriptor and flavor facts.
		other := acmeDescriptor(t, clusterHealth)
		facts, err := structpb.NewStruct(map[string]any{"version": "7"})
		if err != nil {
			t.Fatal(err)
		}
		anyFacts, err := anypb.New(facts)
		if err != nil {
			t.Fatal(err)
		}
		unlock := c.Lock()
		n := c.Nodes["db-1"]
		n.Running, n.Orchestration, n.Hooks, n.FlavorFacts = root(7), other, acmeHooks(t), anyFacts
		unlock()
		e.refresh(t.Context())
		mu.Lock()
		if contracts["db-1"] != asked+1 {
			t.Errorf("db-1 runs another image: asked for its contract %d times, want %d", contracts["db-1"], asked+1)
		}
		mu.Unlock()
		now, _ := e.seenAs("db-1")
		if now.Bundle == nil || now.Bundle.Digest == before.Bundle.Digest {
			t.Errorf("db-1's bundle after it runs another image: %v, the one before %v", now.Bundle, before.Bundle)
		}
		if !reflect.DeepEqual(now.Image, map[string]any{"version": "7"}) {
			t.Errorf("db-1's image facts after it runs another image: %v", now.Image)
		}

		// An observation given without a contract does not stand for the image's.
		e.see("db-2", Observation{Info: now.Info, Status: now.Status})
		if prev, _ := e.seenAs("db-2"); sameImage(prev, now) {
			t.Error("an observation without a contract counts as one of the same image")
		}
	})
}
