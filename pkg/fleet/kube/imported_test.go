package kube

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// read is a Machine as the controller writes it after a read of its node.
func read(name, runs, desired, root, desiredRoot string, trust int64, upToDate metav1.ConditionStatus, reason string) v1.Machine {
	m := v1.Machine{ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 1}}
	m.Spec.ClusterRef.Name = "edge"
	m.Status = v1.MachineStatus{ObservedGeneration: 1, Phase: v1.MachineRunning,
		OS:     &v1.MachineOS{RootHash: root, DesiredRootHash: desiredRoot, TrustGeneration: trust},
		Config: &v1.MachineConfigVersions{Running: runs, Desired: desired},
		Conditions: []metav1.Condition{{Type: v1.ConditionUpToDate, Status: upToDate, Reason: reason},
			{Type: v1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Reachable"}}}
	return m
}

// unreachable is a Machine whose node the controller does not reach.
func unreachable(name, why string) v1.Machine {
	m := v1.Machine{ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 1}}
	m.Spec.ClusterRef.Name = "edge"
	m.Status = v1.MachineStatus{ObservedGeneration: 1, Phase: v1.MachineUnreachable,
		Conditions: []metav1.Condition{{Type: v1.ConditionReady, Status: metav1.ConditionFalse, Reason: "Unreachable", Message: why}}}
	return m
}

// settledCluster is the Cluster edge as the controller writes it once it pinned its image, read
// its store and recorded its bootstrap.
func settledCluster() v1.Cluster {
	c := v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "edge", Generation: 1}, Spec: v1.ClusterSpec{Paused: true,
		Images: map[string]v1.Image{"router-metal": {Source: v1.ImageSource{OCI: "ghcr.io/example/router-metal@sha256:9c0e"}}}}}
	c.Status.ObservedGeneration = 1
	c.Status.Images = map[string]v1.ResolvedImage{"router-metal": {Reference: "ghcr.io/example/router-metal@sha256:9c0e", Digest: "sha256:9c0e"}}
	c.Status.Conditions = []metav1.Condition{{Type: "SecretsReady", Status: metav1.ConditionTrue, Reason: "Paused"},
		{Type: v1.ConditionInitialized, Status: metav1.ConditionTrue, Reason: "Bootstrapped"}}
	return c
}

func TestImported(t *testing.T) {
	ok := read("router", "sha256:51aa", "sha256:51aa", "9c0e2a1f", "9c0e2a1f", 3, metav1.ConditionTrue, "UpToDate")
	for _, c := range []struct {
		name    string
		o       Objects
		trust   uint64
		done    bool
		waiting string
		drift   string
	}{
		{"settled", Objects{Cluster: settledCluster(), Machines: []v1.Machine{ok}}, 3, true, "", ""},
		{"older trust on the node is fine", Objects{Cluster: settledCluster(), Machines: []v1.Machine{ok}}, 4, true, "", ""},
		{"no Machine yet", Objects{Cluster: settledCluster()}, 3, false, "router: no Machine yet", ""},
		{"unreachable", Objects{Cluster: settledCluster(), Machines: []v1.Machine{unreachable("router", "dial tcp: i/o timeout")}}, 3, false, "router: Unreachable: dial tcp: i/o timeout", ""},
		{"config drift", Objects{Cluster: settledCluster(), Machines: []v1.Machine{read("router", "sha256:51aa", "sha256:0be4", "9c0e2a1f", "9c0e2a1f", 3, metav1.ConditionFalse, "ConfigDrift")}}, 3, false, "", "ConfigDrift"},
		{"image drift", Objects{Cluster: settledCluster(), Machines: []v1.Machine{read("router", "sha256:51aa", "sha256:51aa", "9c0e2a1f", "77aa", 3, metav1.ConditionFalse, "ImageDrift")}}, 3, false, "", "ImageDrift"},
		{"newer trust on the node", Objects{Cluster: settledCluster(), Machines: []v1.Machine{ok}}, 2, false, "", "NewerTrust"},
		{"not compared yet", Objects{Cluster: settledCluster(), Machines: []v1.Machine{read("router", "", "sha256:51aa", "9c0e2a1f", "9c0e2a1f", 3, metav1.ConditionUnknown, "NotObserved")}}, 3, false, "router: the node's image and config compared", ""},
		{"image not pinned", func() Objects {
			c := settledCluster()
			c.Status.Images = nil
			return Objects{Cluster: c, Machines: []v1.Machine{ok}}
		}(), 3, false, "router-metal pinned", ""},
		{"store not read", func() Objects {
			c := settledCluster()
			c.Status.Conditions[0].Status, c.Status.Conditions[0].Message = metav1.ConditionFalse, "no Secret edge-secrets"
			return Objects{Cluster: c, Machines: []v1.Machine{ok}}
		}(), 3, false, "the secrets store read", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			rows, waiting := c.o.Imported([]string{"router"}, c.trust)
			done := len(waiting) == 0 && rows[0].Drift == ""
			if done != c.done || (c.waiting != "" && !strings.Contains(strings.Join(waiting, "; "), c.waiting)) || rows[0].Drift != c.drift {
				t.Fatalf("rows %+v, waiting %v", rows, waiting)
			}
		})
	}
}
