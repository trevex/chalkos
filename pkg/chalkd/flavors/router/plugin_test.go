package router

import (
	"path/filepath"
	"testing"

	routerv1 "github.com/trevex/chalkos/pkg/api/router/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor/flavortest"
	"github.com/trevex/chalkos/pkg/flavor"
)

// TestRouterAPIPermissions holds the router flavor's API to the plugin's permissions as chalkd's
// TestNodeAPIPermissions holds the node API.
func TestRouterAPIPermissions(t *testing.T) {
	p := New(runnerNode{}, Options{})
	service := routerv1.File_chalkos_router_v1_router_proto.Services().ByName("RouterService")
	// The console reads the router's status and takes no action of the flavor.
	flavortest.CheckAPI(t, filepath.Join("..", "..", "..", "..", "api", "chalkos", "router", "v1", "router.proto"), service, p.Permissions(), flavor.Router)
}
