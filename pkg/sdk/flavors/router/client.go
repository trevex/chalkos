package router

import (
	"github.com/trevex/chalkos/pkg/api/router/v1/routerv1connect"
	"github.com/trevex/chalkos/pkg/client"
)

// Client is the router's service on the node conn reaches.
func Client(conn *client.Conn) routerv1connect.RouterServiceClient {
	return routerv1connect.NewRouterServiceClient(conn.RPC())
}
