package daemon

import (
	"fmt"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/hook"
)

// hooksCommand is chalkd hooks describe and chalkd hooks run, of the built-in hooks of the plugin
// of the flavor --flavor names. They run where no /etc/chalkos/flavor names it: describe at build
// time, run from a staged image's store.
func (d daemon) hooksCommand() *cobra.Command {
	group := cli.Group(&cobra.Command{Use: "hooks", Short: "Describe and run the built-in hooks of a flavor"})
	var name string
	describe := &cobra.Command{
		Use:   "describe",
		Short: "Print the description of a flavor's built-in hooks",
		Long: "Print the description of the built-in hooks of the flavor --flavor names, as JSON. A flavor\n" +
			"without a plugin or without built-in hooks has none.",
		Args: cli.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := protojson.MarshalOptions{Multiline: true}.Marshal(hook.Describe(d.builtinHooks(name)...))
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", out)
			return err
		},
	}
	run := &cobra.Command{
		Use:   "run",
		Short: "Answer a hook call on standard input with a flavor's built-in hooks",
		Long: "Answer the ProgramRequest on standard input with the built-in hooks of the flavor --flavor\n" +
			"names, as a hook program does, and exit with the program's status. The flavor's plugin does\n" +
			"not start, so only hooks that read their arguments alone answer.",
		Args: cli.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			status := hook.ServeIO(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), d.builtinHooks(name)...)
			if status != 0 {
				return cli.Status(status)
			}
			return nil
		},
	}
	for _, c := range []*cobra.Command{describe, run} {
		c.Flags().StringVar(&name, "flavor", "", "the flavor whose built-in hooks to use")
		_ = c.MarkFlagRequired("flavor")
	}
	group.AddCommand(describe, run)
	return group
}

// builtinHooks are the built-in hooks of the plugin of the flavor name; none without one.
func (d daemon) builtinHooks(name string) []hook.Handler {
	for _, p := range d.plugins(chalkd.Offline(chalkd.DefaultPaths())) {
		if h, ok := p.(flavor.Hooks); ok && p.Flavor().Name() == name {
			return h.Hooks()
		}
	}
	return nil
}
