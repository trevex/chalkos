// Package flavors names every flavor's part in the SDK, for a client that knows them all, such as a
// Cluster API provider of any image. A client that knows some flavors alone passes those.
package flavors

import (
	"github.com/trevex/chalkos/pkg/sdk"
	"github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/sdk/flavors/router"
)

// All are the SDK's flavors, in the order of their names.
func All() []sdk.Flavor { return []sdk.Flavor{kubernetes.Flavor{}, router.Flavor{}} }
