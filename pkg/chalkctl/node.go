package chalkctl

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
)

func (a *app) disksCommand() *cobra.Command {
	var f nodePinFlags
	var output flavor.Output
	cmd := a.command(&cobra.Command{
		Use:         "disks [<node>]",
		Short:       "List a node's disks",
		Long:        disksLong,
		Example:     disksExample,
		Args:        cli.RangeArgs(0, 1),
		Annotations: flavor.Meta{Credentials: flavor.Reader}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.disks(ctx, f, output, pos) })
	f.node.RegisterClient(cmd.Flags())
	f.pin.register(cmd.Flags())
	output.Register(cmd.Flags())
	return cmd
}

func (a *app) disks(ctx context.Context, f nodePinFlags, output flavor.Output, pos []string) error {
	n, p := f.node, f.pin
	var conn *client.Conn
	var err error
	switch {
	case len(pos) == 1:
		t, err := a.clientTarget(ctx, n, pos[0])
		if err != nil {
			return err
		}
		if conn, err = dialEither(t, p); err != nil {
			return err
		}
	case len(pos) == 0 && n.Address.Named():
		return cli.Usagef("disks without a node reaches the one --address ADDR names; NODE=ADDR goes with a node")
	case len(pos) == 0 && n.Address.Bare() != "":
		// A node not in the fleet documents yet: only maintenance mode, with a certificate when a
		// secrets file or a client file is given, for an image with a Bootstrap CA.
		var cert *tls.Certificate
		if n.Secrets.Path != "" || n.Config != "" {
			creds, err := a.loadCredentials(ctx, n.Secrets, n.Config)
			if err != nil {
				return err
			}
			cert = creds.cert
		}
		if conn, err = p.dial(n.Address.Bare(), "--address", cert); err != nil {
			return err
		}
	default:
		return cli.Usagef("disks needs a node or --address ADDR")
	}
	defer conn.Close()
	resp, err := conn.Disks(ctx, &nodev1.DisksRequest{})
	if err != nil {
		return err
	}
	if p.insecure {
		fmt.Fprintf(a.stderr, "chalkctl: the node's certificate fingerprint is %s\n", conn.Fingerprint())
	}
	if output.JSON() {
		return flavor.WriteJSON(a.stdout, resp)
	}
	return statusview.WriteDisks(a.stdout, resp.Disks)
}

type logsFlags struct {
	nodePinFlags
	follow bool
	unit   string
	lines  uint32
	// linesFlag is --lines, which tells whether it was given.
	linesFlag *pflag.Flag
}

// followLines is how many of the boot's last entries logs -f starts with unless --lines says.
const followLines = 100

func (a *app) logsCommand() *cobra.Command {
	var f logsFlags
	cmd := a.command(&cobra.Command{
		Use:         "logs <node>",
		Short:       "Show a node's journal",
		Long:        logsLong,
		Example:     logsExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.Reader}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.logs(ctx, f, pos) })
	fs := cmd.Flags()
	f.node.RegisterClient(fs)
	f.pin.register(fs)
	fs.BoolVarP(&f.follow, "follow", "f", false, "keep printing new entries")
	fs.StringVar(&f.unit, "unit", "", "unit whose entries alone are printed")
	fs.Uint32VarP(&f.lines, "lines", "n", 0, fmt.Sprintf("how many of the boot's last entries to start with, 0 for the whole boot (default %d with --follow, else the whole boot)", followLines))
	f.linesFlag = fs.Lookup("lines")
	return cmd
}

func (a *app) logs(ctx context.Context, f logsFlags, pos []string) error {
	t, err := a.clientTarget(ctx, f.node, pos[0])
	if err != nil {
		return err
	}
	conn, err := dialEither(t, f.pin)
	if err != nil {
		return err
	}
	defer conn.Close()
	lines := f.lines
	if f.follow && !f.linesFlag.Changed {
		lines = followLines
	}
	stream, err := conn.Logs(ctx, &nodev1.LogsRequest{Unit: f.unit, Follow: f.follow, Lines: lines})
	if err != nil {
		return err
	}
	out := bufio.NewWriter(a.stdout)
	defer out.Flush()
	for {
		msg, err := stream.Receive()
		if errors.Is(err, io.EOF) || err != nil && ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		fmt.Fprintln(out, msg.Line)
		if f.follow {
			out.Flush()
		}
	}
}
