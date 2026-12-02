package router

import (
	"io"

	routerv1 "github.com/trevex/chalkos/pkg/api/router/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	routerview "github.com/trevex/chalkos/pkg/statusview/flavors/router"
)

var _ flavor.StatusWriter = (*Plugin)(nil)

// WriteStatus writes the router's BGP sessions, its NAT64 instances, its resolvers, its DHCP
// servers and its DHCP relays.
func (*Plugin) WriteStatus(w io.Writer, s sdkflavor.Section) error {
	return routerview.Write(w, s.Message.(*routerv1.StatusResponse))
}
