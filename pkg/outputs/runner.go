package outputs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/command"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// A Program is a renderer, a check or a validator to run, with Out as its $OUT, which a renderer
// may write and a check only read; a validator gets an empty directory of its own. The sandbox
// keeps the input and output in files beside Out and names the unit after Out's base name, the
// definition's name and a suffix that makes it unique. Report keeps standard output, up to
// refusals.MaxReport bytes, as a report of refusals; any other program's is discarded. Netlink allows the netlink sockets a check such as
// nft --check needs. Timeout bounds the program.
type Program struct {
	Argv    []string
	Stdin   []byte
	Out     string
	Write   bool
	Report  bool
	Netlink bool
	Timeout time.Duration
}

// Runner runs renderers, checks and validators, and returns what a program that reports refusals
// printed, whether it failed or not. A program that fails is a ProgramError, and one that does not
// finish within its timeout an error that wraps context.DeadlineExceeded.
type Runner interface {
	Run(ctx context.Context, p Program) ([]byte, error)
}

// A ProgramError is a renderer, a check or a validator that failed. Status is "exit N", or why
// systemd stopped it; Stderr is the start of what it wrote to standard error, or, in the sandbox,
// empty, and Unit names the transient unit whose journal holds it.
type ProgramError struct {
	Status, Stderr, Unit string
}

func (e *ProgramError) Error() string { return "the program failed (" + e.Status + ")" }

// RenderUser is the unprivileged system user renderers, checks and validators run as on a node,
// which owns $OUT while the renderer writes it.
const RenderUser = "chalkos-render"

// Sandbox runs programs as oneshot transient units, standard error to the journal and a report to a
// file of chalkd's, as RenderUser without capabilities, devices or network, in command.Hardened
// without STATE or /var, so a program reads no Secret's value. A renderer may write $OUT alone;
// only a check may open netlink sockets besides Unix ones. Through netlink a check reaches only its
// own network namespace, but nf_tables there loads the modules a ruleset uses despite
// ProtectKernelModules.
// Renders at boot run before the system bus, so systemd-run uses the manager's private socket,
// which cannot follow a unit as --wait and --pipe do: stdin comes from a file, the oneshot's start
// job ends with the program and its exit status is the unit's. The units have no default
// dependencies, which would wait for sysinit.target.
type Sandbox struct{}

// stopMargin is how much longer than a program's timeout chalkd waits for systemd-run, so the
// unit's own timeout stops the program first and its result says so.
const stopMargin = 10 * time.Second

// DefaultTimeout bounds a program when the Renderer sets no timeout. A delivery renders its
// outputs and runs its validators under the config lock.
const DefaultTimeout = 30 * time.Second

// sandbox holds the properties of the units Sandbox runs, command.Hardened and its own.
var sandbox = append(slices.Clone(command.Hardened),
	"--property=User="+RenderUser,
	"--property=CapabilityBoundingSet=",
	"--property=AmbientCapabilities=",
	// A private /tmp, small enough that a renderer cannot fill memory through it.
	"--property=TemporaryFileSystem=/tmp:size=16M,mode=1777",
	// No file the program writes, its standard output among them, grows past MaxSize: a renderer
	// that prints without end stops there, so its report and files fit the outputs' tmpfs.
	fmt.Sprintf("--property=LimitFSIZE=%d", MaxSize),
	"--property=PrivateDevices=yes",
	"--property=PrivateNetwork=yes",
	// A check's unshare --map-root-user --net, which nft --check takes.
	"--property=RestrictNamespaces=user net",
	"--property=InaccessiblePaths=-/state -/var",
	// A program that loops cannot starve the node while chalkd holds the config lock or boots. The
	// largest, vtysh's and Kea's checks, peak near 24 MiB.
	"--property=MemoryMax=256M",
	"--property=DefaultDependencies=no",
)

// sandboxArgs is the systemd-run command line that runs p as unit, reading input and, for a
// program that reports refusals, printing into output.
func sandboxArgs(unit string, p Program, input, output string) []string {
	// Without --expand-environment=no, the manager would expand $NAME and ${NAME} in the program's
	// arguments, such as the $OUT and $FILE of chalkos-render's checks, which Direct passes as
	// they are.
	args := append([]string{"systemd-run", "--quiet", "--expand-environment=no", "--service-type=oneshot", "--unit=" + unit}, sandbox...)
	stdout := "null"
	if p.Report {
		// The manager opens the file, root's alone, before the unit drops its privileges.
		stdout = "truncate:" + output
	}
	args = append(args,
		// The start of a oneshot unit lasts until its program exits.
		fmt.Sprintf("--property=TimeoutStartSec=%dms", p.Timeout.Milliseconds()),
		"--setenv=OUT="+p.Out,
		"--property=StandardInput=file:"+input,
		"--property=StandardOutput="+stdout,
		"--property=StandardError=journal",
	)
	//  is below /run/chalkos, which command.Hardened hides: the unit binds it back, writable
	// for a renderer alone.
	if p.Write {
		args = append(args, "--property=BindPaths="+p.Out)
	} else {
		args = append(args, "--property=BindReadOnlyPaths="+p.Out)
	}
	families := "AF_UNIX"
	if p.Netlink {
		// Netlink reaches the network namespace PrivateNetwork gives the program or one of its
		// own, so nft --check can take a ruleset to the kernel.
		families += " AF_NETLINK"
	}
	args = append(args, "--property=RestrictAddressFamilies="+families)
	return append(append(args, "--"), p.Argv...)
}

func (Sandbox) Run(ctx context.Context, p Program) ([]byte, error) {
	input, output := p.Out+".input", p.Out+".output"
	if err := os.WriteFile(input, p.Stdin, 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(input)
	if p.Report {
		// systemd truncates the file and keeps its mode: root's alone.
		if err := os.WriteFile(output, nil, 0o600); err != nil {
			return nil, err
		}
		defer os.Remove(output)
	}
	if p.Write {
		u, err := user.Lookup(RenderUser)
		if err != nil {
			return nil, fmt.Errorf("the renderers' user: %w", err)
		}
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		if err := os.Chown(p.Out, uid, gid); err != nil {
			return nil, err
		}
	}
	unit := unitOf(p.Out)
	waitCtx, cancel := context.WithTimeout(ctx, p.Timeout+stopMargin)
	defer cancel()
	_, err := command.Run(waitCtx, sandboxArgs(unit, p, input, output), nil, command.MaxOutput, command.Manager)
	if waitCtx.Err() != nil {
		// systemd-run is gone, and the unit may run on.
		command.StopUnit(unit)
		return nil, fmt.Errorf("%s: %w", unit, waitCtx.Err())
	}
	var printed []byte
	if p.Report {
		var rerr error
		if printed, rerr = readOutput(output); rerr != nil {
			return nil, rerr
		}
	}
	exit, ok := errors.AsType[*command.Error](err)
	if !ok {
		return printed, err
	}
	// A unit that failed stays loaded, with its result, until it is reset.
	result, status, ok := command.FailedUnit(unit)
	switch {
	case !ok:
		return printed, &ProgramError{Status: exit.Status, Unit: unit}
	case result == "timeout":
		return nil, fmt.Errorf("%s: %w", unit, context.DeadlineExceeded)
	}
	return printed, &ProgramError{Status: status, Unit: unit}
}

// unitOf is the transient unit of a program whose $OUT is out, a directory scratch made: named after
// the definition and the directory's unique suffix, such as chalkos-render-bird-conf-1234.service.
// It cuts a long definition name so the unit name stays within the 255 bytes systemd allows.
func unitOf(out string) string {
	const prefix = "chalkos-render-"
	name, suffix, _ := strings.Cut(filepath.Base(out), ".")
	tail := "-" + suffix + ".service"
	return prefix + name[:min(len(name), 255-len(prefix)-len(tail))] + tail
}

// readOutput reads what a program printed into the file at path, and refuses more than
// refusals.MaxReport bytes, as Direct refuses it.
func readOutput(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, refusals.MaxReport+1))
	if err != nil {
		return nil, err
	}
	if len(data) > refusals.MaxReport {
		return nil, fmt.Errorf("it printed more than %d bytes", refusals.MaxReport)
	}
	return data, nil
}

// Direct runs programs as they are, as the image's build, its checker and tests do. A program
// without Write finds $OUT read-only, as in the sandbox: Direct takes the write permission from
// the files and directories below it while the program runs. Root, and a program that gives
// itself the permission back, write despite the modes.
type Direct struct{}

func (Direct) Run(ctx context.Context, p Program) (printed []byte, err error) {
	if !p.Write {
		restore, roErr := readOnly(p.Out)
		if roErr != nil {
			return nil, roErr
		}
		defer func() { err = errors.Join(err, restore()) }()
	}
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	limit := command.MaxOutput
	if p.Report {
		limit = refusals.MaxReport
	}
	printed, err = command.Run(ctx, p.Argv, p.Stdin, limit, "OUT="+p.Out)
	if !p.Report {
		printed = nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if failed, ok := errors.AsType[*command.Error](err); ok {
		return printed, &ProgramError{Status: failed.Status, Stderr: failed.Stderr}
	}
	return printed, err
}

// readOnly takes the write permission from dir and the files and directories below it, and
// returns a function that gives them their modes back.
func readOnly(dir string) (func() error, error) {
	modes := map[string]fs.FileMode{}
	restore := func() error {
		var errs []error
		for path, mode := range modes {
			errs = append(errs, os.Chmod(path, mode))
		}
		return errors.Join(errs...)
	}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.Type()&fs.ModeSymlink != 0 {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		mode := info.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
		if err := os.Chmod(path, mode&^0o222); err != nil {
			return err
		}
		modes[path] = mode
		return nil
	})
	if err != nil {
		return nil, errors.Join(err, restore())
	}
	return restore, nil
}
