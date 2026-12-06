package flavor

import (
	"context"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

type sdkFlavor string

func (f sdkFlavor) Name() string { return string(f) }

type fake struct {
	name string
}

func (f fake) Flavor() sdkflavor.Flavor               { return sdkFlavor(f.name) }
func (f fake) Register(*connect.Server)               {}
func (f fake) Permissions() map[string]rpc.Permission { return nil }
func (f fake) Start(context.Context) error            { return nil }

type healthy struct{ fake }

func (healthy) Health(context.Context) (bool, error) { return true, nil }

func names(plugins []Plugin) []string {
	var n []string
	for _, p := range plugins {
		n = append(n, p.Flavor().Name())
	}
	return n
}

// The plugin of the image's flavor is active; every plugin is listed, in name order.
func TestRegistryActivatesTheImagesFlavor(t *testing.T) {
	r, err := NewRegistry("zeta", false, fake{name: "zeta"}, fake{name: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(r.All()); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Errorf("all %v", got)
	}
	if r.Active() == nil || r.Active().Flavor().Name() != "zeta" || r.Flavor() != "zeta" {
		t.Errorf("active %v, flavor %q", r.Active(), r.Flavor())
	}
	plain, err := NewRegistry("", false, fake{name: "zeta"})
	if err != nil || plain.Active() != nil || plain.Flavor() != "" || len(plain.All()) != 1 {
		t.Errorf("a plain image's registry: %v, %v", plain, err)
	}
	var none *Registry
	if none.Flavor() != "" || none.Active() != nil || len(ActiveHooks[Health](none)) != 0 {
		t.Error("a nil registry has a flavor")
	}
}

// The registry's SDK flavors are the plugins'.
func TestRegistryFlavors(t *testing.T) {
	r, err := NewRegistry("zeta", false, fake{name: "zeta"}, fake{name: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Flavors(); len(got) != 2 || got[0].Name() != "alpha" || got[1].Name() != "zeta" {
		t.Errorf("Flavors = %v", got)
	}
}

// The registry refuses a flavor no plugin serves and two plugins of one flavor.
func TestRegistryRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		image   string
		plugins []Plugin
		want    string
	}{
		"unserved": {"acmedb", []Plugin{fake{name: "alpha"}},
			"the image carries the acmedb flavor, which this chalkd was not built with; build chalkd with daemon.Main and the acmedb flavor's plugin (docs/contribute/internals/flavors.md)"},
		"twice": {"", []Plugin{fake{name: "zeta"}, fake{name: "zeta"}}, "two flavors are called zeta"},
	} {
		if _, err := NewRegistry(tc.image, false, tc.plugins...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// An image of a flavor without a plugin is served when it declares hooks, which are its programs;
// a plugin of the flavor is active whether or not the image declares hooks.
func TestRegistryProgramFlavor(t *testing.T) {
	r, err := NewRegistry("acmedb", true, fake{name: "alpha"})
	if err != nil || r.Flavor() != "acmedb" || r.Active() != nil {
		t.Errorf("acmedb with hooks: %v, %v", r, err)
	}
	if _, err := NewRegistry("acmedb", false, fake{name: "alpha"}); err == nil || !strings.Contains(err.Error(), "which this chalkd was not built with") {
		t.Errorf("acmedb without hooks: %v", err)
	}
	r, err = NewRegistry("alpha", true, fake{name: "alpha"})
	if err != nil || r.Flavor() != "alpha" || r.Active() == nil {
		t.Errorf("alpha with hooks: %v, %v", r, err)
	}
}

// Active and ActiveHooks find a hook of the active plugin; none on a plain image.
func TestRegistryHooks(t *testing.T) {
	r, err := NewRegistry("a", false, healthy{fake{name: "a"}}, fake{name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Active[Health](r); !ok {
		t.Error("the active plugin's Health is not found")
	}
	if got := ActiveHooks[Health](r); len(got) != 1 {
		t.Errorf("ActiveHooks of the active plugin: %v", got)
	}
	plain, err := NewRegistry("", false, healthy{fake{name: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ActiveHooks[Health](plain); len(got) != 0 {
		t.Errorf("ActiveHooks of a plain image: %v", got)
	}
	if got := All[Health](r); len(got) != 1 {
		t.Errorf("all plugins with Health: %v", got)
	}
}
