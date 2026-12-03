package flavors

import (
	"slices"
	"testing"

	"github.com/trevex/chalkos/pkg/flavor"
)

// All names each flavor of chalkos once, in the order of their names.
func TestAllNamesEveryFlavor(t *testing.T) {
	var names []string
	for _, f := range All() {
		names = append(names, f.Name())
	}
	if want := []string{flavor.Kubernetes, flavor.Router}; !slices.Equal(names, want) {
		t.Errorf("All names %v, want %v", names, want)
	}
}
