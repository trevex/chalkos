// Package chalkdtest holds the fixtures of the tests that run chalkd's server: the flavors chalkd
// compiles in and the Kubernetes image's effects. It does not import chalkd, so chalkd's own tests
// share it.
package chalkdtest

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	kubernetesplugin "github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes"
	routerplugin "github.com/trevex/chalkos/pkg/chalkd/flavors/router"
	"github.com/trevex/chalkos/pkg/effects"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
)

// effectsFixture is the Kubernetes image's effects.json, test/fixtures/kinds/effects.json,
// relative to the directory go test runs a package's tests in, the package's own. Effects reads
// it from there, so only the tests of a package two directories below the repository root, such
// as pkg/chalkd or pkg/chalkctl, call it. The path is not resolved from this file's, which a
// build with -trimpath, as Nix's, does not record.
const effectsFixture = "../../test/fixtures/kinds/effects.json"

// Plugins compiles the Kubernetes and router flavors into node, on an image of the flavor given:
// the plugins given, and for a flavor none of them is, one built with chalkd's own options.
func Plugins(t testing.TB, node flavor.Node, image string, plugins ...flavor.Plugin) *flavor.Registry {
	t.Helper()
	given := func(name string) bool {
		return slices.ContainsFunc(plugins, func(p flavor.Plugin) bool { return p.Flavor().Name() == name })
	}
	if !given(imageflavor.Kubernetes) {
		plugins = append(plugins, kubernetesplugin.New(node, kubernetesplugin.Options{}))
	}
	if !given(imageflavor.Router) {
		plugins = append(plugins, routerplugin.New(node, routerplugin.Options{}))
	}
	reg, err := flavor.NewRegistry(image, plugins...)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// Effects are the Kubernetes image's effects by name, without those that run an action of a flavor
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
