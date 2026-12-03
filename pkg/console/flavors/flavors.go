// Package flavors names the tabs of the console's built-in flavors, which cmd/chalkos-console
// shows. A program with a flavor of its own appends its tab.
package flavors

import (
	"github.com/trevex/chalkos/pkg/api/kubernetes/v1/kubernetesv1connect"
	"github.com/trevex/chalkos/pkg/api/router/v1/routerv1connect"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/console"
	"github.com/trevex/chalkos/pkg/console/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/console/flavors/router"
)

// Builtin are the tabs of chalkos's flavors, in the order of their names, which reach the
// flavors' APIs over conn. A tab shows on images of its flavor.
func Builtin(conn *client.Conn) []console.Tab {
	return []console.Tab{
		kubernetes.New(kubernetesv1connect.NewKubernetesServiceClient(conn.RPC())),
		router.New(routerv1connect.NewRouterServiceClient(conn.RPC())),
	}
}
