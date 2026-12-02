package router

import (
	"context"
	"io"

	routerv1 "github.com/trevex/chalkos/pkg/api/router/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	routerview "github.com/trevex/chalkos/pkg/statusview/flavors/router"
)

// ReadStatus reads the router's BGP sessions, its NAT64 instances, its resolvers, its DHCP
// servers and its DHCP relays.
func (p *Plugin) ReadStatus(ctx context.Context, conn *client.Conn) (flavor.StatusSection, error) {
	resp, err := Client(conn).Status(ctx, &routerv1.StatusRequest{})
	if err != nil {
		return flavor.StatusSection{}, err
	}
	return flavor.StatusSection{
		Message:  resp,
		Write:    func(w io.Writer) error { return routerview.Write(w, resp) },
		Problems: routerview.Problems(resp),
	}, nil
}
