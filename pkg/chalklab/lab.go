package chalklab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/imagesign"
	"github.com/chalkos-dev/chalkos/pkg/lab"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// noLabError is what labDir fails with when there is no lab to find.
type noLabError string

func (e noLabError) Error() string { return string(e) + "; chalklab create starts one" }

// labDir finds the lab of that name, or with none the only lab there is.
func labDir(name string) (string, *lab.Lab, error) {
	if name == "" {
		root, err := lab.StateRoot()
		if err != nil {
			return "", nil, err
		}
		entries, err := os.ReadDir(root)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", nil, err
		}
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		switch len(names) {
		case 0:
			return "", nil, noLabError("there is no lab in " + root)
		case 1:
			name = names[0]
		default:
			return "", nil, fmt.Errorf("there are the labs %v in %s; choose one with --name", names, root)
		}
	}
	dir, err := lab.StateDir(name)
	if err != nil {
		return "", nil, err
	}
	l, err := lab.ReadLab(dir)
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Stat(dir); statErr == nil {
			// A create that failed before it recorded the lab; destroy removes what it left.
			return dir, nil, nil
		}
		return "", nil, noLabError("there is no lab " + name + " in " + dir)
	}
	return dir, l, err
}

// readLab is labDir for a command that needs the lab's record.
func readLab(name string) (string, *lab.Lab, error) {
	dir, l, err := labDir(name)
	if err == nil && l == nil {
		err = fmt.Errorf("%s holds no lab; chalklab destroy removes it", dir)
	}
	return dir, l, err
}

func (a *app) statusCommand() *cobra.Command {
	var name string
	cmd := a.command(&cobra.Command{
		Use:     "status",
		Short:   "Show the lab's VMs, ports and files",
		Long:    statusLong,
		Example: statusExample,
		Args:    cli.NoArgs,
	}, func(a *app, ctx context.Context, pos []string) error { return a.status(name) })
	cmd.Flags().StringVar(&name, "name", "", "lab to show (default the only lab)")
	return cmd
}

func (a *app) status(name string) error {
	dir, l, err := readLab(name)
	if err != nil {
		return err
	}
	supervisor := "no supervisor runs it"
	pid, running, err := lab.Supervisor(dir)
	if err != nil {
		return err
	}
	if running {
		supervisor = "its supervisor runs as PID " + strconv.Itoa(pid)
	}
	fmt.Fprintf(a.stdout, "lab %s in %s; %s\n", l.Name, dir, supervisor)
	w := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
	var stopped []string
	fmt.Fprintln(w, "NODE\tVM\tCHALKD\tFORWARDS\tCONSOLE")
	for _, n := range l.Nodes {
		c := l.VMConfig(n)
		state := "running"
		if !lab.Running(c) {
			state = "stopped"
			stopped = append(stopped, n.Name)
		}
		forwards := "-"
		if len(n.Forwards) > 0 {
			forwards = strs.Join(n.Forwards, ",")
		}
		fmt.Fprintf(w, "%s\t%s\t127.0.0.1:%d\t%s\t%s\n", n.Name, state, n.ChalkdPort, forwards, c.ConsolePath())
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(stopped) > 0 {
		verb := "does"
		if len(stopped) > 1 {
			verb = "do"
		}
		fmt.Fprintf(a.stdout, "%s %s not run; chalklab start starts the lab again\n", strs.And(stopped), verb)
	}
	// A lab of several clusters keeps a client file per cluster, chalkctl-<cluster>.json.
	clients, err := filepath.Glob(filepath.Join(dir, "chalkctl*.json"))
	if err != nil {
		return err
	}
	type entry struct{ what, file string }
	files := []entry{{"cluster files", fleetFile}}
	for _, c := range clients {
		files = append(files, entry{"client file", filepath.Base(c)})
	}
	files = append(files, entry{"Secure Boot db key", filepath.Join("keys", "db.key")}, entry{"Secure Boot db certificate", filepath.Join("keys", "db.crt")})
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(dir, f.file)); err == nil {
			fmt.Fprintf(a.stdout, "%s: %s\n", f.what, filepath.Join(dir, f.file))
		}
	}
	return nil
}

// console prints a node's console log and what the node writes to it, until interrupted.
func (a *app) consoleCommand() *cobra.Command {
	var name string
	var follow bool
	cmd := a.command(&cobra.Command{
		Use:     "console <node>",
		Short:   "Follow a node's serial console",
		Long:    consoleLong,
		Example: consoleExample,
		Args:    cli.ExactArgs(1),
	}, func(a *app, ctx context.Context, pos []string) error { return a.console(ctx, name, follow, pos) })
	cmd.Flags().StringVar(&name, "name", "", "lab of the node (default the only lab)")
	cmd.Flags().BoolVar(&follow, "follow", true, "keep printing what the node writes")
	return cmd
}

func (a *app) console(ctx context.Context, name string, follow bool, pos []string) error {
	_, l, err := readLab(name)
	if err != nil {
		return err
	}
	n, err := l.Node(pos[0])
	if err != nil {
		return err
	}
	f, err := os.Open(l.VMConfig(n).ConsolePath())
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		if _, err := io.Copy(a.stdout, f); err != nil {
			return err
		}
		if !follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// sign signs an image with the lab's db key, in place or in a copy of its directory, so the lab's
// firmware boots it, as an upgrade's image.
func (a *app) signCommand() *cobra.Command {
	var name, out string
	cmd := a.command(&cobra.Command{
		Use:     "sign <image>",
		Short:   "Sign an image with the lab's Secure Boot keys, for upgrades",
		Long:    signLong,
		Example: signExample,
		Args:    cli.ExactArgs(1),
	}, func(a *app, ctx context.Context, pos []string) error { return a.sign(ctx, name, out, pos) })
	cmd.Flags().StringVar(&name, "name", "", "lab whose keys to sign with (default the only lab)")
	cmd.Flags().StringVar(&out, "out", "", "new directory to copy the image directory to, with its schemas and metadata, and sign there; needed for an image in the Nix store, which cannot be signed in place")
	return cmd
}

func (a *app) sign(ctx context.Context, name, out string, pos []string) error {
	dir, l, err := readLab(name)
	if err != nil {
		return err
	}
	keys := filepath.Join(dir, "keys")
	if out != "" {
		// SignDirectory refuses a missing parent, which --out may name.
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		signed, err := imagesign.SignDirectory(ctx, pos[0], out, filepath.Join(keys, "db.key"), filepath.Join(keys, "db.crt"))
		if err != nil {
			return err
		}
		for _, s := range signed {
			fmt.Fprintf(a.stdout, "signed %s with the db key of the lab %s\n", filepath.Join(out, s), l.Name)
		}
		return nil
	}
	raw, partitions, err := rawAndPartitions(pos[0])
	if err != nil {
		return err
	}
	f, err := os.OpenFile(raw, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("%w; sign a copy with --out DIR", err)
	}
	f.Close()
	if err := signImage(ctx, raw, partitions, keys); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "signed %s with the db key of the lab %s\n", raw, l.Name)
	return nil
}

// destroy stops the lab and removes its state: disks, firmware variables, TPM state, keys, logs.
func (a *app) destroyCommand() *cobra.Command {
	var name string
	cmd := a.command(&cobra.Command{
		Use:     "destroy",
		Short:   "Stop the lab and remove its state",
		Long:    destroyLong,
		Example: destroyExample,
		Args:    cli.NoArgs,
	}, func(a *app, ctx context.Context, pos []string) error { return a.destroy(ctx, name) })
	cmd.Flags().StringVar(&name, "name", "", "lab to remove (default the only lab)")
	return cmd
}

func (a *app) destroy(ctx context.Context, name string) error {
	dir, _, err := labDir(name)
	if e, ok := errors.AsType[noLabError](err); ok {
		fmt.Fprintf(a.stdout, "%s; nothing to destroy\n", string(e))
		return nil
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := lab.StopLab(ctx, dir); err != nil {
		return fmt.Errorf("stop the lab, so its state is kept: %w", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "removed the lab in %s\n", dir)
	deleted, err := deleteContexts(dir)
	if err != nil {
		return fmt.Errorf("delete the lab's contexts: %w", err)
	}
	for _, name := range deleted {
		fmt.Fprintf(a.stdout, "deleted the context %s\n", name)
	}
	return nil
}

// startCommand starts a stopped lab from its state, as after a host's reboot or a killed
// supervisor, or through its supervisor the VMs that exited.
func (a *app) startCommand() *cobra.Command {
	var name string
	cmd := a.command(&cobra.Command{
		Use:     "start",
		Short:   "Start a stopped lab, or the VMs of a running lab that stopped",
		Long:    startLong,
		Example: startExample,
		Args:    cli.NoArgs,
	}, func(a *app, ctx context.Context, pos []string) error { return a.start(ctx, name) })
	cmd.Flags().StringVar(&name, "name", "", "lab to start (default the only lab)")
	return cmd
}

func (a *app) start(ctx context.Context, name string) error {
	dir, l, err := readLab(name)
	if err != nil {
		return err
	}
	if err := checkKVM(); err != nil {
		return err
	}
	if _, running, err := lab.Supervisor(dir); err != nil {
		return err
	} else if running {
		stopped := l.Stopped()
		if len(stopped) == 0 {
			fmt.Fprintf(a.stdout, "the lab %s runs %s already\n", l.Name, strs.And(l.NodeNames()))
			return nil
		}
		fmt.Fprintf(a.stdout, "starting %s\n", strs.And(stopped))
		startCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if err := lab.StartStopped(startCtx, dir); err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "the lab %s runs %s\n", l.Name, strs.And(l.NodeNames()))
		return nil
	}
	stopCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := lab.PrepareStart(stopCtx, dir); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "starting %s\n", strs.And(l.NodeNames()))
	if err := a.startSupervisor(ctx, dir); err != nil {
		return fmt.Errorf("%w; chalklab status shows the lab", err)
	}
	fmt.Fprintf(a.stdout, "the lab %s runs %s\n", l.Name, strs.And(l.NodeNames()))
	return nil
}
