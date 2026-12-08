package rotation

import (
	"fmt"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// A target the descriptor declares a rotation of runs as declared, one it does not generically. A
// recorded rotation whose materials the images regrouped since its begin continues generically,
// though the descriptor declares its target; one whose materials are unchanged stays declared.
func TestRotatorOf(t *testing.T) {
	b := &orchestration.Bundle{Descriptor: &orchestration.Descriptor{Flavor: "db", Rotations: map[string]orchestration.Rotation{"keys": {}}}}
	keys := clustersecrets.Target{Cluster: "db", Name: "keys"}
	rot := &clustersecrets.Rotation{Target: "keys", Materials: []string{"a", "b"}}
	same := &materials.Declarations{Materials: map[string]materials.Material{"a": {Group: "keys"}, "b": {Group: "keys"}, "c": {}}}
	regrouped := &materials.Declarations{Materials: map[string]materials.Material{"a": {Group: "keys"}, "b": {Group: "other"}}}
	for name, tc := range map[string]struct {
		t    clustersecrets.Target
		d    *materials.Declarations
		rot  *clustersecrets.Rotation
		want string
	}{
		"declared":           {keys, same, nil, "rotation.descriptorRotations"},
		"declared, recorded": {keys, same, rot, "rotation.descriptorRotations"},
		"undeclared":         {clustersecrets.Target{Cluster: "db", Name: "c"}, same, nil, "rotation.materialRotations"},
		"regrouped":          {keys, regrouped, rot, "rotation.materialRotations"},
		"node issuer":        {clustersecrets.Target{Cluster: "db", Name: clustersecrets.TargetNodeIssuer}, nil, nil, "rotation.caRotations"},
	} {
		got, err := rotatorOf(b, tc.t, tc.d, tc.rot)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := fmt.Sprintf("%T", got); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
	if _, err := rotatorOf(b, clustersecrets.Target{Cluster: "db", Name: "d"}, same, nil); err == nil {
		t.Error("an undeclared material rotates")
	}
}
