package rotation

import (
	"context"
	"testing"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// claimingFlavor claims every target.
type claimingFlavor struct{ materialRotations }

func (claimingFlavor) Name() string                                                { return "claiming" }
func (claimingFlavor) Rotates(clustersecrets.Target, *materials.Declarations) bool { return true }
func (claimingFlavor) CheckStart(context.Context, *Run) error                      { return nil }

// A recorded rotation whose materials the images regrouped since its begin continues
// generically, though a flavor claims its target; one whose materials are unchanged stays with
// the flavor.
func TestRotatorOfARegroupedRotation(t *testing.T) {
	flavors := flavor.Set{claimingFlavor{}}
	target := clustersecrets.Target{Cluster: "db", Name: "keys"}
	rot := &clustersecrets.Rotation{Target: "keys", Materials: []string{"a", "b"}}
	same := &materials.Declarations{Materials: map[string]materials.Material{"a": {Group: "keys"}, "b": {Group: "keys"}}}
	if _, ok := rotatorOf(flavors, target, same, rot).(claimingFlavor); !ok {
		t.Error("an unchanged group is not the flavor's")
	}
	regrouped := &materials.Declarations{Materials: map[string]materials.Material{"a": {Group: "keys"}, "b": {Group: "other"}}}
	if _, ok := rotatorOf(flavors, target, regrouped, rot).(materialRotations); !ok {
		t.Error("a regrouped rotation does not continue generically")
	}
}
