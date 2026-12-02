package router

import (
	"context"

	routerv1 "github.com/trevex/chalkos/pkg/api/router/v1"
	"github.com/trevex/chalkos/pkg/client"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	routerview "github.com/trevex/chalkos/pkg/statusview/flavors/router"
)

var _ sdkflavor.Status = Flavor{}

// ReadStatus reads the router's BGP sessions, its NAT64 instances, its resolvers, its DHCP
// servers and its DHCP relays.
func (Flavor) ReadStatus(ctx context.Context, conn *client.Conn) (sdkflavor.Section, error) {
	resp, err := Client(conn).Status(ctx, &routerv1.StatusRequest{})
	if err != nil {
		return sdkflavor.Section{}, err
	}
	return sdkflavor.Section{Message: resp, Problems: routerview.Problems(resp)}, nil
}
