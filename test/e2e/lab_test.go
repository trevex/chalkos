package e2e

import (
	"path/filepath"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/lab"
	"github.com/chalkos-dev/chalkos/pkg/lab/labtest"
)

// startLab creates the lab of the fixture's lab file chalklab/<file>, whose metadata.name is name,
// as labtest.StartLab does. It returns the nodes at their forwarded ports, the lab, what chalklab
// create printed and the lab's state directory.
func startLab(t *testing.T, dir, name, file string, args ...string) (map[string]*node, *lab.Lab, string, string) {
	t.Helper()
	l := labtest.StartLab(t, dir, name, filepath.Join(fixtures, "chalklab", file), args...)
	return l.Nodes, l.Lab, l.Out, l.State
}
