package chalkd

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"

	routerv1 "github.com/trevex/chalkos/pkg/api/router/v1"
	"github.com/trevex/chalkos/pkg/api/router/v1/routerv1connect"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/pki"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

type acmeFlavor struct{}

func (acmeFlavor) Name() string { return "acmedb" }

// acme is a flavor from outside chalkos whose API, for the test, is the router's service.
type acme struct {
	routerv1connect.UnimplementedRouterServiceHandler
}

var _ flavor.Plugin = acme{}

func (acme) Flavor() sdkflavor.Flavor     { return acmeFlavor{} }
func (a acme) Register(s *connect.Server) { routerv1connect.RegisterRouterServiceHandler(s, a) }
func (acme) Start(context.Context) error  { return nil }
func (acme) Permissions() map[string]rpc.Permission {
	read := rpc.Permission{Modes: rpc.NormalOnly, Role: pki.RoleReader}
	return map[string]rpc.Permission{
		routerv1connect.RouterServiceStatusProcedure: read,
		routerv1connect.RouterServiceRoutesProcedure: read,
	}
}
func (acme) Status(context.Context, *routerv1.StatusRequest) (*routerv1.StatusResponse, error) {
	return &routerv1.StatusResponse{}, nil
}

// chalkd serves a third party's flavor on an image of it, and refuses its API on a plain image.
func TestThirdPartyFlavorServesItsAPI(t *testing.T) {
	c := newCreds(t)
	// Code 0 is success.
	for image, want := range map[string]connect.Code{"acmedb": 0, "": connect.CodeUnimplemented} {
		s, _ := newTestServer(t, normal, vda)
		var err error
		if s.Plugins, err = flavor.NewRegistry(image, false, acme{}); err != nil {
			t.Fatal(err)
		}
		conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleReader])
		_, err = routerv1connect.NewRouterServiceClient(conn.RPC()).Status(context.Background(), &routerv1.StatusRequest{})
		if (err == nil) != (want == 0) || err != nil && connect.CodeOf(err) != want {
			t.Errorf("image %q: %v, want code %v", image, err, want)
		}
	}
}
