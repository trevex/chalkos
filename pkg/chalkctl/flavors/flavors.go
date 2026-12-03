// Package flavors names chalkctl's built-in flavors, which cmd/chalkctl passes to chalkctl.New.
// A program with a flavor of its own appends its plugin.
package flavors

import (
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/chalkctl/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/chalkctl/flavors/router"
)

// Builtin are chalkos's flavors, in the order of their names.
func Builtin() []flavor.Plugin { return []flavor.Plugin{&kubernetes.Plugin{}, &router.Plugin{}} }
