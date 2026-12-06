// Package chalkdtest holds the fixtures of the tests that run chalkd's server: a registry of
// flavor plugins and an image's effects. It does not import chalkd, so chalkd's own tests share
// it.
package chalkdtest

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// effectsFixture is a test image's effects.json, test/fixtures/kinds/effects.json,
// relative to the directory go test runs a package's tests in, the package's own. Effects reads
// it from there, so only the tests of a package two directories below the repository root, such
// as pkg/chalkd or pkg/chalkctl, call it. The path is not resolved from this file's, which a
// build with -trimpath, as Nix's, does not record.
const effectsFixture = "../../test/fixtures/kinds/effects.json"

// Plugins is the registry of the plugins given on an image of the flavor given.
func Plugins(t testing.TB, image string, plugins ...flavor.Plugin) *flavor.Registry {
	t.Helper()
	reg, err := flavor.NewRegistry(image, false, plugins...)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// Effects are the test image's effects by name.
func Effects(t testing.TB) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(effectsFixture)
	if err != nil {
		t.Fatal(err)
	}
	var defs map[string]json.RawMessage
	if err := json.Unmarshal(data, &defs); err != nil {
		t.Fatal(err)
	}
	return defs
}

// Stub is a plugin of the flavor Name with no API and no loops, which tests embed to give a
// flavor the parts they test, such as flavor.Hooks.
type Stub struct{ Name string }

func (s Stub) Flavor() sdkflavor.Flavor             { return stubFlavor(s.Name) }
func (Stub) Register(*connect.Server)               {}
func (Stub) Permissions() map[string]rpc.Permission { return nil }
func (Stub) Start(context.Context) error            { return nil }

type stubFlavor string

func (f stubFlavor) Name() string { return string(f) }
