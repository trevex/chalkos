package chalkd

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"

	checkv1 "github.com/trevex/chalkos/pkg/api/check/v1"
	"github.com/trevex/chalkos/pkg/api/check/v1/checkv1connect"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/pki"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

type acmeFlavor struct{}

func (acmeFlavor) Name() string { return "acmedb" }

// acme is a flavor from outside chalkos whose API, for the test, is the facts service, which
// chalkd's server does not serve itself; it takes the operator role in normal mode.
type acme struct {
	checkv1connect.UnimplementedFactsServiceHandler
}

var _ flavor.Plugin = acme{}

func (acme) Flavor() sdkflavor.Flavor     { return acmeFlavor{} }
func (a acme) Register(s *connect.Server) { checkv1connect.RegisterFactsServiceHandler(s, a) }
func (acme) Start(context.Context) error  { return nil }
func (acme) Permissions() map[string]rpc.Permission {
	return map[string]rpc.Permission{
		checkv1connect.FactsServiceFactProcedure: {Modes: rpc.NormalOnly, Role: pki.RoleOperator},
	}
}
func (acme) Fact(context.Context, *checkv1.FactRequest) (*checkv1.FactResponse, error) {
	return &checkv1.FactResponse{}, nil
}

// acmeFact calls the acme flavor's API as the role and returns the error.
func acmeFact(t *testing.T, s *Server, c creds, role pki.Role) error {
	t.Helper()
	conn := dial(t, serve(t, s, c, c.pool), c.clients[role])
	_, err := checkv1connect.NewFactsServiceClient(conn.RPC()).Fact(context.Background(), &checkv1.FactRequest{})
	return err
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
		err = acmeFact(t, s, c, pki.RoleOperator)
		if (err == nil) != (want == 0) || err != nil && connect.CodeOf(err) != want {
			t.Errorf("image %q: %v, want code %v", image, err, want)
		}
	}
}
