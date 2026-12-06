package chalkd

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/cli"
)

// NewCommand returns chalkd's command tree of its own commands cmds. A flavor's commands are its
// own binary's, which its units run.
func NewCommand(cmds ...*cobra.Command) *cobra.Command {
	root := cli.Root(&cobra.Command{
		Use:   "chalkd",
		Short: "The chalkos node agent",
		Long:  "chalkd is the chalkos node agent. It serves the node API on port 50000 and applies the node's\nconfig at boot.",
	})
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(cmds...)
	return root
}

// Execute runs chalkd's command tree root, prints its error and returns the exit status: 0 after
// success, 2 and the command's usage after a usage error, 1 after another error, whose joined
// errors are printed one per line.
func Execute(root *cobra.Command) int {
	return cli.Execute(context.Background(), root, cli.Options{SplitJoined: true})
}
