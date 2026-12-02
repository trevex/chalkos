// Package flavors names every flavor's part in the SDK, for a client that knows them all, such as a
// Cluster API provider of any image. A client that knows some flavors alone passes those.
package flavors

import (
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/sdk/flavors/router"
)

// All are the SDK's flavors, in the order of their names.
func All() sdkflavor.Set { return sdkflavor.Set{kubernetes.Flavor{}, router.Flavor{}} }
