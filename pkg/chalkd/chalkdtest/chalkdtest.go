// Package chalkdtest holds the fixtures of the tests that run chalkd's server: a registry of
// flavor plugins and an image's effects. It does not import chalkd, so chalkd's own tests share
// it.
package chalkdtest

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/effects"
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

// Effects are the test image's effects by name, without those that run an action of a flavor
// other than image, as an image without the flavor has none. An action that the image's flavor
// lacks stays, so the delivery refuses it.
func Effects(t testing.TB, image string) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(effectsFixture)
	if err != nil {
		t.Fatal(err)
	}
	var defs map[string]json.RawMessage
	if err := json.Unmarshal(data, &defs); err != nil {
		t.Fatal(err)
	}
	maps.DeleteFunc(defs, func(_ string, raw json.RawMessage) bool {
		var d effects.Definition
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		name, _, _ := strings.Cut(d.Chalkd, ":")
		return d.Chalkd != "" && name != image
	})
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
