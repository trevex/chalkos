package fleet_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/fleet"
)

const rolloutFleet = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: lab}
spec:
  images:
    img: {source: {directory: images/img}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec:
  rollout: {maxUnavailable: 3, trial: 10m, allowDisruption: true}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: cp}
spec:
  clusterRef: {name: lab}
  imageName: img
  rollout: {maxUnavailable: 1, trial: 5m}
  machines:
    cp1: {address: 10.0.0.1}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: w}
spec:
  clusterRef: {name: lab}
  imageName: img
  rollout: {maxUnavailable: 2, allowDisruption: true}
  machines:
    w1: {address: 10.0.0.2}
`

// RolloutOf narrows the rollouts of the nodes: the smallest maxUnavailable, the shortest trial
// when every node has one, disruption only where every node allows it.
func TestRolloutOf(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "chalkos.yaml"), []byte(rolloutFleet), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := fleet.Load(t.Context(), filepath.Join(dir, "chalkos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := set.Cluster("lab")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		nodes []string
		want  fleet.NodesRollout
	}{
		// cp's pool narrows the cluster to 1 and 5m and allows no disruption.
		{[]string{"cp1"}, fleet.NodesRollout{MaxUnavailable: 1, Trial: 5 * time.Minute}},
		// w's pool sets no trial, so it has the cluster's.
		{[]string{"w1"}, fleet.NodesRollout{MaxUnavailable: 2, Trial: 10 * time.Minute, AllowDisruption: true}},
		{[]string{"cp1", "w1"}, fleet.NodesRollout{MaxUnavailable: 1, Trial: 5 * time.Minute}},
		// A node of no pool sets no maxUnavailable but takes the trial and disruption away.
		{[]string{"w1", "gone"}, fleet.NodesRollout{MaxUnavailable: 2}},
		// No node: one at a time, no trial, no disruption.
		{nil, fleet.NodesRollout{MaxUnavailable: 1}},
	} {
		if got := c.RolloutOf(tc.nodes); got != tc.want {
			t.Errorf("RolloutOf(%q) = %+v, want %+v", tc.nodes, got, tc.want)
		}
	}
}
