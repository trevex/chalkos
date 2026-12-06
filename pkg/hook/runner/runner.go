package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/command"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// Program is one call of a hook program.
type Program struct {
	// Name is the hook's, CallID the call's: the unit is chalkos-hook-<Name>-<CallID>.service.
	Name, CallID string
	Argv         []string
	// Sandbox are the hook's own service settings, on top of command.Hardened.
	Sandbox map[string]any
	Env     map[string]string
	// Store, when set, is the /nix/store of the image staged in the inactive slot, which the
	// unit sees in place of the running one's.
	Store   string
	Timeout time.Duration
	Stdin   []byte
	// Materials, when set, is the directory of the materials the hook is granted, which the unit
	// loads as its credentials material_<material>.<file>.
	Materials string
}

// Runner runs a program and writes its standard error to stderr as it comes.
type Runner interface {
	Run(ctx context.Context, p Program, stderr io.Writer) (stdout []byte, err error)
}

// Systemd runs each program as a transient unit with systemd-run, its standard output bounded by
// command.MaxOutput.
type Systemd struct{}

func (s Systemd) Run(ctx context.Context, p Program, stderr io.Writer) ([]byte, error) {
	runFor := p.Timeout
	if d, ok := ctx.Deadline(); ok {
		runFor = min(runFor, max(time.Until(d), time.Millisecond))
	}
	unit, err := unitName(p)
	if err != nil {
		return nil, err
	}
	args, err := s.argv(p, unit, runFor)
	if err != nil {
		return nil, err
	}
	// Once the caller gives up, systemd-run goes and the unit would run on until RuntimeMaxSec.
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		stopUnit(unit)
		close(stopped)
	})
	// Through the system bus, as command facts run: systemd-run --pipe --wait on the manager's
	// private socket fails to start the unit ("Invalid request descriptor"). Hooks run once the
	// node serves its API, after the bus started.
	out, err := command.RunTo(ctx, args, p.Stdin, command.MaxOutput, stderr)
	if !stop() {
		<-stopped
	}
	return out, err
}

// stopUnit stops a unit; tests replace it.
var stopUnit = command.StopUnit

var (
	unitPart = regexp.MustCompile(`^[a-z0-9-]+$`)
	setting  = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
)

// unitName is chalkos-hook-<hook>-<call ID>-<random>.service: the caller chooses the call ID, so
// the random part keeps two calls of one ID apart.
func unitName(p Program) (string, error) {
	switch {
	case !unitPart.MatchString(p.Name):
		return "", fmt.Errorf("the hook name %q does not match %s", p.Name, unitPart)
	case !unitPart.MatchString(p.CallID):
		return "", fmt.Errorf("the call ID %q does not match %s", p.CallID, unitPart)
	}
	b := make([]byte, 4)
	rand.Read(b)
	return "chalkos-hook-" + p.Name + "-" + p.CallID + "-" + hex.EncodeToString(b) + ".service", nil
}

// Floor are the properties of every hook unit on top of command.Hardened and before the hook's own
// sandbox, which may widen them: no capabilities, no devices, a private /tmp, and STATE hidden
// behind an empty read-only tmpfs. A later assignment of a bool or DevicePolicy replaces the
// floor's; capabilities a sandbox's CapabilityBoundingSet names are added to the empty set; a
// hook that reads files of STATE binds them back with BindReadOnlyPaths, or BindPaths to write
// them, as systemd cannot bind a path below an InaccessiblePaths= path.
var Floor = []string{
	"--property=PrivateTmp=yes",
	"--property=CapabilityBoundingSet=",
	"--property=AmbientCapabilities=",
	"--property=DevicePolicy=closed",
	"--property=TemporaryFileSystem=" + storage.StateDir + ":ro",
}

// argv is the command line that runs p as the transient unit for at most runFor.
func (Systemd) argv(p Program, unit string, runFor time.Duration) ([]string, error) {
	// --expand-environment=no keeps $ in the program's arguments from systemd, for a shell.
	args := append([]string{"systemd-run", "--pipe", "--wait", "--quiet", "--collect", "--expand-environment=no", "--unit=" + unit}, command.Hardened...)
	args = append(args, Floor...)
	for _, k := range slices.Sorted(maps.Keys(p.Sandbox)) {
		if !setting.MatchString(k) {
			return nil, fmt.Errorf("the sandbox setting %q is no systemd setting's name", k)
		}
		v, err := propertyValue(p.Sandbox[k])
		if err != nil {
			return nil, fmt.Errorf("the sandbox setting %s: %w", k, err)
		}
		args = append(args, "--property="+k+"="+v)
	}
	if p.Materials != "" {
		args = append(args, "--property=LoadCredential=material:"+p.Materials)
	}
	// RuntimeMaxSec stops the unit itself when chalkd stops waiting.
	args = append(args, fmt.Sprintf("--property=RuntimeMaxSec=%dms", runFor.Milliseconds()))
	argv := p.Argv
	if p.Store != "" {
		// The program runs from where the store is on the node, which systemd-run finds.
		args = append(args, "--property=BindReadOnlyPaths="+p.Store+":/nix/store", "--property=ExecPaths="+p.Store)
		if command.InStore(argv[0]) {
			program, err := command.ResolveInStore(p.Store, argv[0])
			if err != nil {
				return nil, err
			}
			argv = append([]string{program}, argv[1:]...)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(p.Env)) {
		args = append(args, "--setenv="+k+"="+p.Env[k])
	}
	return append(append(args, "--"), argv...), nil
}

// propertyValue is a sandbox setting's value as systemd-run takes it: a bool yes or no, a number
// its decimal, a list its items joined by spaces.
func propertyValue(v any) (string, error) {
	var s string
	switch v := v.(type) {
	case string:
		s = v
	case bool:
		s = map[bool]string{true: "yes", false: "no"}[v]
	case float64:
		s = strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		s = strconv.Itoa(v)
	case []string:
		s = strings.Join(v, " ")
	case []any:
		items := make([]string, len(v))
		for i, e := range v {
			str, ok := e.(string)
			if !ok {
				return "", fmt.Errorf("a list may hold strings alone, not %T", e)
			}
			items[i] = str
		}
		s = strings.Join(items, " ")
	default:
		return "", fmt.Errorf("a %T is neither a string, a number, a bool nor a list of strings", v)
	}
	if strings.ContainsAny(s, "\n\x00") {
		return "", fmt.Errorf("the value holds a newline or NUL")
	}
	return s, nil
}
