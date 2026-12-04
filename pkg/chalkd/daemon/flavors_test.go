package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/flavors"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

type sdkFlavor string

func (f sdkFlavor) Name() string { return string(f) }

// plugin is a flavor's plugin bound to the node its factory was given, with one command,
// chalkd <flavor> backup, which fails unless the plugin was bound to a node.
type plugin struct {
	name string
	node flavor.Node
}

func (p plugin) Flavor() sdkflavor.Flavor             { return sdkFlavor(p.name) }
func (plugin) Register(*connect.Server)               {}
func (plugin) Permissions() map[string]rpc.Permission { return nil }
func (plugin) Start(context.Context) error            { return nil }
func (p plugin) Commands() []*cobra.Command {
	return []*cobra.Command{{
		Use:  "backup",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if p.node == nil {
				return errors.New("the plugin is bound to no node")
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s backup\n", p.name)
			return err
		},
	}}
}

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

// chalkd built with a third party's flavor beside chalkos's runs the flavor's command as
// chalkd <flavor> <command>, with the plugin bound to the node.
func TestThirdPartyFlavorCommand(t *testing.T) {
	root, err := daemon{flavors: append(flavors.Builtin(), factory("acmedb"))}.newCommand()
	if err != nil {
		t.Fatal(err)
	}
	if cmd, _, err := root.Find([]string{"acmedb", "backup"}); err != nil || cmd.CommandPath() != "chalkd acmedb backup" {
		t.Fatalf("chalkd acmedb backup resolves to %v, %v", cmd, err)
	}
	var stdout, stderr bytes.Buffer
	root.SetArgs([]string{"acmedb", "backup"})
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	if status := chalkd.Execute(root); status != 0 || stdout.String() != "acmedb backup\n" {
		t.Errorf("chalkd acmedb backup exits with %d:\n%s%s", status, stdout.String(), stderr.String())
	}
}

// chalkd refuses to build its commands with two flavors of one name.
func TestTwoFlavorsOfOneName(t *testing.T) {
	if _, err := (daemon{flavors: []flavor.Factory{factory("acmedb"), factory("acmedb")}}).newCommand(); err == nil {
		t.Error("chalkd built with two acmedb flavors")
	}
}

// chalkd refuses a flavor named like one of its own commands, whose commands would be out of reach.
func TestFlavorNamedLikeACommand(t *testing.T) {
	for _, name := range []string{"hooks", "orchestration", "serve", "load-config", "health", "check"} {
		if _, err := (daemon{flavors: []flavor.Factory{factory(name)}}).newCommand(); err == nil || !strings.Contains(err.Error(), "named like chalkd's own command chalkd "+name) {
			t.Errorf("a flavor %s: %v", name, err)
		}
	}
}
