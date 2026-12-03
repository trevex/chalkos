// Package flavors names chalkd's built-in flavors, which cmd/chalkd passes to daemon.Main. A
// program with a flavor of its own appends its plugin's factory.
package flavors

import (
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/router"
)

// Builtin are chalkos's flavors, in the order of their names.
func Builtin() []flavor.Factory {
	return []flavor.Factory{
		func(n flavor.Node) flavor.Plugin { return kubernetes.New(n, kubernetes.Options{}) },
		func(n flavor.Node) flavor.Plugin { return router.New(n, router.Options{}) },
	}
}
