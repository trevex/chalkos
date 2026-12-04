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
	name    string
	actions map[string]func(context.Context) error
}

func (f fake) Flavor() sdkflavor.Flavor                        { return sdkFlavor(f.name) }
func (f fake) Register(*connect.Server)                        {}
func (f fake) Permissions() map[string]rpc.Permission          { return nil }
func (f fake) Start(context.Context) error                     { return nil }
func (f fake) Actions() map[string]func(context.Context) error { return f.actions }

type issuer struct{ fake }

func (issuer) IssueNodeCertificate(context.Context, []byte) (string, error) { return "", nil }

func names(plugins []Plugin) []string {
	var n []string
	for _, p := range plugins {
		n = append(n, p.Flavor().Name())
	}
	return n
}

// The plugin of the image's flavor is active; every plugin is listed, in name order.
func TestRegistryActivatesTheImagesFlavor(t *testing.T) {
	r, err := NewRegistry("router", false, fake{name: "router"}, fake{name: "kubernetes"})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(r.All()); !slices.Equal(got, []string{"kubernetes", "router"}) {
		t.Errorf("all %v", got)
	}
	if r.Active() == nil || r.Active().Flavor().Name() != "router" || r.Flavor() != "router" {
		t.Errorf("active %v, flavor %q", r.Active(), r.Flavor())
	}
	plain, err := NewRegistry("", false, fake{name: "router"})
	if err != nil || plain.Active() != nil || plain.Flavor() != "" || len(plain.All()) != 1 {
		t.Errorf("a plain image's registry: %v, %v", plain, err)
	}
	var none *Registry
	if none.Flavor() != "" || none.Active() != nil || len(ActiveHooks[Issuer](none)) != 0 {
		t.Error("a nil registry has a flavor")
	}
}

// The registry's SDK flavors are the plugins'.
func TestRegistryFlavors(t *testing.T) {
	r, err := NewRegistry("router", false, fake{name: "router"}, fake{name: "kubernetes"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Flavors(); len(got) != 2 || got[0].Name() != "kubernetes" || got[1].Name() != "router" {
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
		"unserved": {"acmedb", []Plugin{fake{name: "kubernetes"}},
			"the image carries the acmedb flavor, which this chalkd was not built with; build chalkd with daemon.Main and the acmedb flavor's plugin (docs/contribute/internals/flavors.md)"},
		"twice": {"", []Plugin{fake{name: "router"}, fake{name: "router"}}, "two flavors are called router"},
	} {
		if _, err := NewRegistry(tc.image, false, tc.plugins...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// An image of a flavor without a plugin is served when it declares hooks, which are its programs;
// a plugin of the flavor is active whether or not the image declares hooks.
func TestRegistryProgramFlavor(t *testing.T) {
	r, err := NewRegistry("acmedb", true, fake{name: "kubernetes"})
	if err != nil || r.Flavor() != "acmedb" || r.Active() != nil {
		t.Errorf("acmedb with hooks: %v, %v", r, err)
	}
	if _, err := NewRegistry("acmedb", false, fake{name: "kubernetes"}); err == nil || !strings.Contains(err.Error(), "which this chalkd was not built with") {
		t.Errorf("acmedb without hooks: %v", err)
	}
	r, err = NewRegistry("kubernetes", true, fake{name: "kubernetes"})
	if err != nil || r.Flavor() != "kubernetes" || r.Active() == nil {
		t.Errorf("kubernetes with hooks: %v, %v", r, err)
	}
}

// An action is the active plugin's, by <flavor>:<action>; another flavor's or an unknown one is
// refused.
func TestRegistryAction(t *testing.T) {
	ran := ""
	act := func(name string) func(context.Context) error {
		return func(context.Context) error { ran = name; return nil }
	}
	r, err := NewRegistry("kubernetes", false,
		fake{name: "kubernetes", actions: map[string]func(context.Context) error{"restart": act("restart")}},
		fake{name: "router", actions: map[string]func(context.Context) error{"reload": act("reload")}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := r.Action("kubernetes:restart")
	if err != nil || run(context.Background()) != nil || ran != "restart" {
		t.Errorf("kubernetes:restart: %v, ran %q", err, ran)
	}
	plain, err := NewRegistry("", false, fake{name: "kubernetes"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		r          *Registry
		name, want string
	}{
		{r, "router:reload", "no action router:reload: this image carries the kubernetes flavor, not router"},
		{r, "kubernetes:reload", "the kubernetes flavor has no action reload"},
		{r, "restart", `"restart" names no action as <flavor>:<action>`},
		{plain, "kubernetes:restart", "no action kubernetes:restart: this image carries no flavor"},
	} {
		if _, err := tc.r.Action(tc.name); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

// Active and ActiveHooks find a hook of the active plugin; none on a plain image.
func TestRegistryHooks(t *testing.T) {
	r, err := NewRegistry("a", false, issuer{fake{name: "a"}}, fake{name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Active[Issuer](r); !ok {
		t.Error("the active plugin's Issuer is not found")
	}
	if got := ActiveHooks[Issuer](r); len(got) != 1 {
		t.Errorf("ActiveHooks of the active plugin: %v", got)
	}
	if got := ActiveHooks[Actions](r); len(got) != 1 {
		t.Errorf("ActiveHooks of a hook the active plugin has: %v", got)
	}
	plain, err := NewRegistry("", false, issuer{fake{name: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ActiveHooks[Issuer](plain); len(got) != 0 {
		t.Errorf("ActiveHooks of a plain image: %v", got)
	}
	if got := All[Actions](r); len(got) != 2 {
		t.Errorf("all actions: %v", got)
	}
}
