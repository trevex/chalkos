package flavors

import (
	"slices"
	"testing"

	"github.com/trevex/chalkos/pkg/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Builtin holds every flavor of chalkos once, in the order of the names their images carry.
func TestBuiltinNamesEveryFlavor(t *testing.T) {
	var names []string
	for _, f := range Builtin() {
		names = append(names, f.Name())
	}
	if want := []string{flavor.Kubernetes, flavor.Router}; !slices.Equal(names, want) {
		t.Errorf("Builtin = %v, want %v", names, want)
	}
	s := Builtin()
	if len(sdkflavor.Hooks[sdkflavor.ImageFacts](s)) != 1 {
		t.Error("one flavor of chalkos carries image facts")
	}
}
