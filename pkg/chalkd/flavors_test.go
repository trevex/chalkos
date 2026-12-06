package chalkd

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/pki"
)

// chalktestSystemFacts is the file of the flavor facts in an image's NixOS system.
const chalktestSystemFacts = "etc/chalkos/" + contract.FlavorFactsFile

// withFacts gives s's running image the flavor facts given, as its contract's flavor-facts.json.
func withFacts(t *testing.T, s *Server, facts string) {
	t.Helper()
	writeContract(t, s, contract.FlavorFactsFile, facts)
}

// actionsFlavor is a plugin of the chalktest flavor with the actions given, which effects run as
// chalktest:<action>.
type actionsFlavor struct {
	chalkdtest.Stub
	actions map[string]func(context.Context) error
}

func (f actionsFlavor) Actions() map[string]func(context.Context) error { return f.actions }

// withActions gives s's running image the chalktest flavor with the actions reload and restart,
// which do nothing.
func withActions(t *testing.T, s *Server) {
	t.Helper()
	nothing := func(context.Context) error { return nil }
	s.Plugins = chalkdtest.Plugins(t, "chalktest", actionsFlavor{Stub: chalkdtest.Stub{Name: "chalktest"}, actions: map[string]func(context.Context) error{
		"reload": nothing, "restart": nothing,
	}})
}

// Info and Contract name the image's flavor, none for a plain image.
func TestInfoAndContractNameTheFlavor(t *testing.T) {
	for _, want := range []string{flavor.None, "chalktest"} {
		s, _ := newTestServer(t, normal, vda)
		s.Plugins = chalkdtest.Plugins(t, want, chalkdtest.Stub{Name: "chalktest"})
		info, err := s.Info(context.Background(), &nodev1.InfoRequest{})
		if err != nil {
			t.Fatal(err)
		}
		contract, err := s.Contract(context.Background(), &nodev1.ContractRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if info.Flavor != want || contract.Flavor != want {
			t.Errorf("flavor %q in Info and %q in Contract, want %q", info.Flavor, contract.Flavor, want)
		}
	}
}

// An RPC of a flavor the image lacks is unimplemented in either mode, before the mode and the role
// are checked; on an image with the flavor, the mode and the role decide as before.
func TestFlavorGate(t *testing.T) {
	c := newCreds(t)
	for _, mode := range []nodev1.Mode{normal, maintenance} {
		s, _ := newTestServer(t, mode, vda)
		s.Plugins = chalkdtest.Plugins(t, flavor.None, acme{})
		err := acmeFact(t, s, c, pki.RoleAdmin)
		if want := "the acmedb flavor is not in this image"; connect.CodeOf(err) != connect.CodeUnimplemented || !strings.Contains(err.Error(), want) {
			t.Errorf("the acmedb API in %v without the flavor: %v, want %q", mode, err, want)
		}
	}
	for _, tc := range []struct {
		mode nodev1.Mode
		role pki.Role
		want connect.Code
	}{
		{normal, pki.RoleReader, connect.CodePermissionDenied},
		{maintenance, pki.RoleAdmin, connect.CodeFailedPrecondition},
	} {
		s, _ := newTestServer(t, tc.mode, vda)
		s.Plugins = chalkdtest.Plugins(t, "acmedb", acme{})
		if got := connect.CodeOf(acmeFact(t, s, c, tc.role)); got != tc.want {
			t.Errorf("the acmedb API in %v as %s with the flavor: code %v, want %v", tc.mode, tc.role, got, tc.want)
		}
	}
}
