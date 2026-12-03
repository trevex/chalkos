package flavor_test

import (
	"slices"
	"testing"

	chalkctlflavors "github.com/trevex/chalkos/pkg/chalkctl/flavors"
	"github.com/trevex/chalkos/pkg/chalkd"
	chalkdflavors "github.com/trevex/chalkos/pkg/chalkd/flavors"
	sdkflavors "github.com/trevex/chalkos/pkg/sdk/flavors"
)

// chalkd, chalkctl and the SDK name the same built-in flavors, in the same order. A flavor added
// to one program's Builtin and not to another's fails here.
func TestBuiltinsNameTheSameFlavors(t *testing.T) {
	var sdk, chalkctl, chalkdNames []string
	for _, f := range sdkflavors.Builtin() {
		sdk = append(sdk, f.Name())
	}
	for _, p := range chalkctlflavors.Builtin() {
		chalkctl = append(chalkctl, p.Flavor().Name())
	}
	node := chalkd.Offline(chalkd.Paths{})
	for _, f := range chalkdflavors.Builtin() {
		chalkdNames = append(chalkdNames, f(node).Flavor().Name())
	}
	if !slices.Equal(chalkctl, sdk) || !slices.Equal(chalkdNames, sdk) {
		t.Errorf("Builtin names chalkd %v, chalkctl %v, SDK %v", chalkdNames, chalkctl, sdk)
	}
}
