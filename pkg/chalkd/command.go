package chalkd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/cli"
)

// NewCommand returns chalkd's command tree: its own commands cmds, and below a command named after
// each plugin's flavor, the plugin's commands, run as chalkd <flavor> <name> whether or
// not the image carries the flavor. A flavor named like one of chalkd's own commands, such as
// hooks, is refused, as its commands would be out of reach.
func NewCommand(reg *flavor.Registry, cmds ...*cobra.Command) (*cobra.Command, error) {
	root := cli.Root(&cobra.Command{
		Use:   "chalkd",
		Short: "The chalkos node agent",
		Long: "chalkd is the chalkos node agent. It serves the node API on port 50000 and applies the node's\n" +
			"config at boot. The commands below a flavor's name are those its units run.",
	})
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(cmds...)
	for _, p := range reg.All() {
		if c, _, err := root.Find([]string{p.Flavor().Name()}); err == nil && c != root {
			return nil, fmt.Errorf("the %s flavor is named like chalkd's own command %s; give the flavor another name", p.Flavor().Name(), c.CommandPath())
		}
		c, ok := p.(flavor.Commands)
		if !ok {
			continue
		}
		group := cli.Group(&cobra.Command{Use: p.Flavor().Name(), Short: "Commands of the " + p.Flavor().Name() + " flavor"})
		group.AddCommand(c.Commands()...)
		root.AddCommand(group)
	}
	return root, nil
}

// Execute runs chalkd's command tree root, prints its error and returns the exit status: 0 after
// success, 2 and the command's usage after a usage error, 1 after another error, whose joined
// errors are printed one per line.
func Execute(root *cobra.Command) int {
	return cli.Execute(context.Background(), root, cli.Options{SplitJoined: true})
}
