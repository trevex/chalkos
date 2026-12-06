package chalkd

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/identity"
	"github.com/trevex/chalkos/pkg/pki"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// chalktestFlavor is the SDK part of the tests' chalktest flavor, whose images carry facts: a
// JSON document, the file chalktest of their contract layer, which the translation of config for
// such an image stores as the flavor's part of the identity.
type chalktestFlavor struct{}

func (chalktestFlavor) Name() string { return "chalktest" }

func (chalktestFlavor) ContractFacts(read func(string) ([]byte, error)) (*anypb.Any, error) {
	data, err := read("chalktest")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return anypb.New(wrapperspb.String(string(data)))
}

func (chalktestFlavor) Target(facts *anypb.Any, t *config.Target) (bool, error) {
	var v wrapperspb.StringValue
	if !facts.MessageIs(&v) {
		return false, nil
	}
	if err := facts.UnmarshalTo(&v); err != nil {
		return true, err
	}
	if !json.Valid([]byte(v.Value)) {
		return true, errors.New("the image's chalktest facts are not JSON")
	}
	t.Translators = append(t.Translators, func(_ *config.Set, _ string, id *identity.Identity) error {
		return id.SetFlavor("chalktest", json.RawMessage(v.Value))
	})
	return true, nil
}

// chalktestSystemFacts is the file of the chalktest facts in an image's NixOS system.
const chalktestSystemFacts = "etc/chalkos/chalktest.json"

// chalktest is chalkd's plugin of the chalktest flavor: it reads the running image's facts from
// the file running, and those of an image's system from chalktestSystemFacts; without the file,
// the image has none.
type chalktest struct {
	chalkdtest.Stub
	running string
}

func (chalktest) Flavor() sdkflavor.Flavor { return chalktestFlavor{} }

func (p chalktest) RunningFacts() (*anypb.Any, error) {
	return chalktestFlavor{}.ContractFacts(func(string) ([]byte, error) { return os.ReadFile(p.running) })
}

func (chalktest) SystemFacts(read func(string) ([]byte, error)) (*anypb.Any, error) {
	return chalktestFlavor{}.ContractFacts(func(string) ([]byte, error) { return read(chalktestSystemFacts) })
}

// chalktestPlugin is the chalktest plugin of s, whose running image's facts are the file
// chalktest.json of its contract directory.
func chalktestPlugin(s *Server) chalktest {
	return chalktest{Stub: chalkdtest.Stub{Name: "chalktest"}, running: contractFile(s, "chalktest.json")}
}

// factsPayload are the chalktest facts of an image whose contract holds data.
func factsPayload(t *testing.T, data string) *anypb.Any {
	t.Helper()
	facts, err := anypb.New(wrapperspb.String(data))
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// withFacts gives s's running image the chalktest flavor and the facts given.
func withFacts(t *testing.T, s *Server, facts string) {
	t.Helper()
	s.Plugins = chalkdtest.Plugins(t, "chalktest", chalktestPlugin(s))
	write(t, contractFile(s, "chalktest.json"), facts)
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
