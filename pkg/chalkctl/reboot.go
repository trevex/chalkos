package chalkctl

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/sdk/engine"
)

type nodeRebootFlags struct {
	node    nodeFlags
	pin     pinFlags
	noDrain bool
	options map[string]func() map[string]string
	timeout time.Duration
}

func (a *app) nodeRebootCommand() *cobra.Command {
	var f nodeRebootFlags
	cmd := a.command(&cobra.Command{
		Use:         "reboot <node>",
		Short:       "Reboot a node, held by its flavor, and wait until it is healthy again",
		Long:        nodeRebootLong,
		Example:     nodeRebootExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.Operator}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeReboot(ctx, f, pos[0]) })
	cli.Details(cmd, nodeRebootDetails)
	fs := cmd.Flags()
	f.node.RegisterClient(fs)
	f.node.RegisterRuns(fs)
	f.pin.register(fs)
	fs.BoolVar(&f.noDrain, "no-drain", false, "reboot the node without its flavor holding it before and releasing it after, such as without draining a Kubernetes node")
	fs.DurationVar(&f.timeout, "timeout", 30*time.Minute, "how long to wait for the node to come back healthy and for its drain")
	f.options = a.registerOptions(fs, flavor.Options.UpgradeOptions)
	return cmd
}

// nodeReboot reboots an installed node through the reboot step upgrade runs, into the image it
// boots next: the one an upgrade or a rollback activated, or else the one it runs. A node in
// maintenance mode, reached with --fingerprint or --insecure, reboots without more.
func (a *app) nodeReboot(ctx context.Context, f nodeRebootFlags, name string) error {
	if f.timeout <= 0 {
		return cli.Usagef("--timeout must be positive")
	}
	s, err := a.reach(ctx, f.node, name, true)
	if err != nil {
		return err
	}
	if f.pin.set() {
		t, err := s.target(name)
		if err != nil {
			return err
		}
		conn, err := dialEither(t, f.pin)
		if err != nil {
			return err
		}
		defer conn.Close()
		if _, err := conn.Reboot(ctx, &nodev1.RebootRequest{}); err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "%s reboots\n", t.name)
		return nil
	}
	if err := s.cluster.node(name); err != nil {
		return err
	}
	// The node's boot and role are read under the run lock. Below the operator role the node
	// refuses the drain or the reboot, naming the role.
	store, err := a.openRun(s, f.node.NodeFlags, "node reboot")
	if err != nil {
		return err
	}
	defer store.Close()
	e := a.engine(s, nil, &printer{w: a.stdout})
	rec, err := e.Plan(ctx, engine.Request{
		Kind: engine.KindReboot, Nodes: []string{name}, Named: []string{name}, All: s.names(), Until: engine.UntilReboot,
		NoHold: f.noDrain, Timeout: f.timeout, Options: options(f.options), Command: commandLine(),
	})
	if err != nil {
		return err
	}
	if ctx, err = a.startRun(ctx, e, rec, s, store, "node reboot"); err != nil {
		return err
	}
	return e.Run(ctx)
}
