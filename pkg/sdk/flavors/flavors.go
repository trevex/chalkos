// Package flavors names chalkos's flavors' parts in the SDK, for a program that knows them all,
// such as a Cluster API provider of any image. A program passes them, with its own appended,
// wherever the SDK takes a flavor.Set; no SDK function calls Builtin itself.
package flavors

import (
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/sdk/flavors/router"
)

// Builtin are chalkos's flavors, in the order of their names.
func Builtin() sdkflavor.Set { return sdkflavor.Set{kubernetes.Flavor{}, router.Flavor{}} }
