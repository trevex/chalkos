package daemon

import (
	"context"
	"slices"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

type sdkFlavor string

func (f sdkFlavor) Name() string { return string(f) }

// plugin is a flavor's plugin bound to the node its factory was given.
type plugin struct {
	name string
	node flavor.Node
}

func (p plugin) Flavor() sdkflavor.Flavor             { return sdkFlavor(p.name) }
func (plugin) Register(*connect.Server)               {}
func (plugin) Permissions() map[string]rpc.Permission { return nil }
func (plugin) Start(context.Context) error            { return nil }

// factory builds the plugin of the flavor name, as a program with a flavor of its own does.
func factory(name string) flavor.Factory {
	return func(n flavor.Node) flavor.Plugin { return plugin{name: name, node: n} }
}

// plugins calls each factory with the node given, in the order of the flavors.
func TestPluginsBindEachFactoryToTheNode(t *testing.T) {
	node := chalkd.Offline(chalkd.Paths{})
	got := daemon{flavors: []flavor.Factory{factory("zeta"), factory("acmedb")}}.plugins(node)
	var names []string
	for _, p := range got {
		names = append(names, p.Flavor().Name())
		if p.(plugin).node != node {
			t.Errorf("the %s plugin is bound to %v, want the node given", p.Flavor().Name(), p.(plugin).node)
		}
	}
	if want := []string{"zeta", "acmedb"}; !slices.Equal(names, want) {
		t.Errorf("plugins = %v, want %v", names, want)
	}
}
