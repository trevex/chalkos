package chalkd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/atomicfile"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/esp"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/poll"
	"github.com/trevex/chalkos/pkg/tool"
	"github.com/trevex/chalkos/pkg/tool/systemctl"
	"github.com/trevex/chalkos/pkg/uki"
	"github.com/trevex/chalkos/pkg/upgrade"
)

// Health decides whether a boot of the node is healthy, which a boot of a new image must be to
// be blessed: chalkd serves, and then the image's flavor decides once it runs; until it does, and
// on a plain image, the node's identity was applied and no unit failed. The node health hooks of
// the image's descriptor, if it names any, decide last.
type Health struct {
	Run tool.Runner
	// Flavor is the flavor's check; nil on a plain image.
	Flavor flavor.Health
	// Chalkd is where chalkd serves.
	Chalkd string
	// NodeCertificate is the file of the node's certificate and key, which the check presents to
	// chalkd: a handshake without a client certificate would fill its log with refusals.
	NodeCertificate string
	// ESP, EFIVars and Cmdline are what the reboot after an unhealthy boot reads.
	ESP, EFIVars, Cmdline string
	// Record is the file the journal of a boot that was not found healthy is kept in.
	Record string
	// IgnoreUnits are units whose failure leaves a node healthy while the common checks decide.
	IgnoreUnits []string
	// RequireUnits are units that must be active for the boot to be healthy, such as a flavor's
	// services: one still starting keeps the check waiting.
	RequireUnits []string
	// Interval is the time between two checks while waiting; zero is five seconds.
	Interval time.Duration
	// FlavorName is the image's flavor, whose node health hooks Hooks are; RunHook runs one,
	// logging an OK answer unless quiet. They run after the other checks passed.
	FlavorName string
	Hooks      []NodeHook
	RunHook    func(ctx context.Context, h NodeHook, quiet bool) (*hookv1.RunResponse, error)
	// recent is the last run of Hooks that CheckRecent reuses; nil without hooks.
	recent *hookRun

	// setup, until it succeeds once, runs before the node health hooks of each check; mu guards
	// it and what it sets.
	mu    sync.Mutex
	setup func() error
}

// recentHooks is how long CheckRecent reuses the answer of a run of the node health hooks.
const recentHooks = 10 * time.Second

// hookRun shares one run of the node health hooks among the callers that ask at once, and keeps
// its answer for recentHooks.
type hookRun struct {
	mu sync.Mutex
	// done is closed when the run in flight ends; nil while none runs.
	done chan struct{}
	err  error
	at   time.Time
}

// answer is the answer of a run of the hooks that ended less than recentHooks ago, of the run in
// flight, or of a new run. A run whose caller's context ended answers that caller with the
// context's error and is not kept: the callers that waited for it start a run of their own.
func (r *hookRun) answer(ctx context.Context, run func(context.Context) error) error {
	r.mu.Lock()
	for r.done != nil {
		done := r.done
		r.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		r.mu.Lock()
	}
	if !r.at.IsZero() && time.Since(r.at) < recentHooks {
		defer r.mu.Unlock()
		return r.err
	}
	done := make(chan struct{})
	r.done = done
	r.mu.Unlock()
	err := run(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = nil
	close(done)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.err, r.at = err, time.Now()
	return err
}

// NodeHook is a node health hook of the image's descriptor and its arguments for this node.
type NodeHook struct {
	Name string
	Args *structpb.Struct
}

// UseNodeHooks has h run the node health hooks of the image's orchestration bundle b on s, the
// node named node, with their arguments evaluated for it. A bundle without them leaves h as it is.
func (h *Health) UseNodeHooks(s *Server, b *orchestration.Bundle, node string) error {
	steps := b.NodeHealth()
	if len(steps) == 0 {
		return nil
	}
	c, err := orchestration.Compile(b)
	if err != nil {
		return err
	}
	vars := map[string]any{"node": map[string]any{"name": node}, "target": map[string]any{"name": node}}
	hooks := make([]NodeHook, 0, len(steps))
	for _, st := range steps {
		args := map[string]any{}
		for name, expr := range st.Args {
			if args[name], err = c.Eval(orchestration.PlaceNodeHealth, expr, vars); err != nil {
				return fmt.Errorf("node health hook %s's argument %s: %w", st.Hook, name, err)
			}
		}
		in, err := structpb.NewStruct(args)
		if err != nil {
			return fmt.Errorf("node health hook %s's arguments: %w", st.Hook, err)
		}
		hooks = append(hooks, NodeHook{Name: st.Hook, Args: in})
	}
	h.FlavorName, h.Hooks, h.recent = b.Descriptor.Flavor, hooks, &hookRun{}
	h.RunHook = func(ctx context.Context, hook NodeHook, quiet bool) (*hookv1.RunResponse, error) {
		return s.RunNodeHealthHook(ctx, node, hook, quiet)
	}
	return nil
}

// NodeHooksAtCheck has h set up the node health hooks of the bundle load reads at its next check,
// on s, whose HookTable is the bundle's, for the node its certificate names, as UseNodeHooks does. Until that succeeds, a check finds
// the boot not healthy yet with the error, so a certificate written late is waited for, and a boot
// whose hooks cannot be set up fails at the deadline with the error in its record.
func (h *Health) NodeHooksAtCheck(s *Server, load func() (*orchestration.Bundle, error)) {
	h.setup = func() error {
		b, err := load()
		if err != nil {
			return fmt.Errorf("the node health hooks: %w", err)
		}
		if len(b.NodeHealth()) == 0 {
			return nil
		}
		name, err := NodeNameOf(h.NodeCertificate)
		if err != nil {
			return fmt.Errorf("the node health hooks: %w", err)
		}
		if err := h.UseNodeHooks(s, b, name); err != nil {
			return fmt.Errorf("the node health hooks: %w", err)
		}
		return nil
	}
}

// setUp runs setup until it succeeded once.
func (h *Health) setUp() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.setup == nil {
		return nil
	}
	if err := h.setup(); err != nil {
		return err
	}
	h.setup = nil
	return nil
}

// DefaultHealth checks the node's own services and those of the flavor given.
func DefaultHealth(f flavor.Health) *Health {
	paths := DefaultPaths()
	return &Health{
		Run:             tool.ExecRunner{},
		Flavor:          f,
		Chalkd:          "127.0.0.1:50000",
		NodeCertificate: filepath.Join(paths.StateDir, "chalkd", NodeCertificateFile),
		ESP:             paths.ESP,
		EFIVars:         paths.EFIVars,
		Cmdline:         paths.Cmdline,
		Record:          paths.FailedBoot,
	}
}

// Check returns nil when the node is healthy, or what is not.
func (h *Health) Check(ctx context.Context) error {
	return h.check(ctx, nil, false)
}

// CheckIgnoring is Check with the units given left out besides those the image ignores, as a
// config's trial names them.
func (h *Health) CheckIgnoring(ctx context.Context, ignore []string) error {
	return h.check(ctx, ignore, false)
}

// CheckRecent is Check for Status, which clients poll: the answer of the node health hooks may be
// up to recentHooks old, callers that ask at once share one run of them, and an OK answer is not
// logged.
func (h *Health) CheckRecent(ctx context.Context) error {
	return h.check(ctx, nil, true)
}

// check runs the checks, leaving out the units ignore names besides those the image ignores. With
// recent, the node health hooks answer as CheckRecent says.
func (h *Health) check(ctx context.Context, ignore []string, recent bool) error {
	if err := h.chalkdServes(ctx); err != nil {
		return err
	}
	// Once the flavor checked, the units of the boot are its to judge.
	checked := false
	if h.Flavor != nil {
		var err error
		if checked, err = h.Flavor.Health(ctx); checked && err != nil {
			return err
		}
	}
	if !checked {
		if err := h.applied(ctx, ignore); err != nil {
			return err
		}
	}
	if err := h.required(ctx); err != nil {
		return err
	}
	if err := h.setUp(); err != nil {
		return err
	}
	if recent && h.recent != nil {
		return h.recent.answer(ctx, func(ctx context.Context) error { return h.nodeHooks(ctx, true) })
	}
	return h.nodeHooks(ctx, false)
}

// nodeHooks runs the flavor's node health hooks in their order; quiet leaves OK answers out of
// the journal. A hook that answers RETRY is asked again after the delay it gives; one that answers
// DENIED fails the boot at once.
func (h *Health) nodeHooks(ctx context.Context, quiet bool) error {
	for _, hook := range h.Hooks {
		name := h.FlavorName + "/" + hook.Name
		resp, err := h.RunHook(ctx, hook, quiet)
		if err != nil {
			return fmt.Errorf("health check %s: %w", name, err)
		}
		switch resp.Result {
		case hookv1.RunResponse_RESULT_OK:
		case hookv1.RunResponse_RESULT_RETRY:
			return poll.Later{After: resp.RetryAfter.AsDuration(), Err: fmt.Errorf("health check %s: %s", name, resp.Message)}
		default:
			return poll.Permanent{Err: fmt.Errorf("health check %s DENIED %s/%s %q", name, resp.Reason.GetDomain(), resp.Reason.GetReason(), resp.Message)}
		}
	}
	return nil
}

// NodeNameOf is the name of the node whose certificate and key file holds.
func NodeNameOf(file string) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read the node certificate: %w", err)
	}
	cert, err := tls.X509KeyPair(data, data)
	if err != nil {
		return "", fmt.Errorf("the node certificate: %w", err)
	}
	if cert.Leaf.Subject.CommonName == "" {
		return "", errors.New("the node certificate names no node")
	}
	return cert.Leaf.Subject.CommonName, nil
}

// chalkdServes checks that chalkd completes a TLS handshake with the node's certificate: the node
// is reachable and managed. The check presents that certificate too, so chalkd does not log a
// refused handshake every few seconds.
func (h *Health) chalkdServes(ctx context.Context) error {
	data, err := os.ReadFile(h.NodeCertificate)
	if err != nil {
		return fmt.Errorf("read the node certificate: %w", err)
	}
	cert, err := tls.X509KeyPair(data, data)
	if err != nil {
		return fmt.Errorf("the node certificate: %w", err)
	}
	cfg := &tls.Config{
		// The certificate is compared with the node's own instead.
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{cert},
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !bytes.Equal(cs.PeerCertificates[0].Raw, cert.Certificate[0]) {
				return errors.New("the server does not present the node's certificate")
			}
			return nil
		},
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: cfg}
	conn, err := d.DialContext(ctx, "tcp", h.Chalkd)
	if err != nil {
		return fmt.Errorf("chalkd does not serve: %w", err)
	}
	return conn.Close()
}

// applied checks that the node's config was applied and that no unit of the boot failed: none
// that multi-user.target or sysinit.target pull in, or what those need. Jobs a timer or a socket
// started, which may fail at any time, do not count, nor the units the image ignores.
func (h *Health) applied(ctx context.Context, ignore []string) error {
	if _, err := systemctl.IsActive(ctx, h.Run, "chalkos-config.service"); err != nil {
		return errors.New("the config was not applied")
	}
	failedUnits, err := systemctl.FailedUnits(ctx, h.Run)
	if err != nil {
		return fmt.Errorf("list failed units: %w", err)
	}
	if len(failedUnits) == 0 {
		return nil
	}
	boot, err := systemctl.Dependencies(ctx, h.Run, "multi-user.target", "sysinit.target")
	if err != nil {
		return fmt.Errorf("list the units of the boot: %w", err)
	}
	failedUnits = slices.DeleteFunc(failedUnits, func(u string) bool {
		return !slices.Contains(boot, u) || slices.Contains(h.IgnoreUnits, u) || slices.Contains(ignore, u)
	})
	if len(failedUnits) > 0 {
		return fmt.Errorf("units failed: %s", strings.Join(failedUnits, ", "))
	}
	return nil
}

// required checks that every unit the image requires is active. A unit that is not says its state
// and the status text it last reported, as a Type=notify service tells what it waits for.
func (h *Health) required(ctx context.Context) error {
	if len(h.RequireUnits) == 0 {
		return nil
	}
	states, err := systemctl.Show(ctx, h.Run, h.RequireUnits, "Id", "ActiveState", "StatusText")
	if err != nil {
		return fmt.Errorf("read the units the image requires: %w", err)
	}
	var not []string
	for i, unit := range h.RequireUnits {
		var st map[string]string
		if i < len(states) {
			st = states[i]
		}
		if st["ActiveState"] == "active" {
			continue
		}
		state := cmp.Or(st["ActiveState"], "unknown")
		if text := st["StatusText"]; text != "" {
			state += fmt.Sprintf(" (%q)", text)
		}
		not = append(not, unit+" is "+state)
	}
	if len(not) > 0 {
		return fmt.Errorf("units the image requires are not active: %s", strings.Join(not, ", "))
	}
	return nil
}

// Wait checks until the node is healthy or the timeout passed. After an unhealthy boot it reboots
// the node, but only while the boot loader counts this boot and a reboot leads it on: to another
// try of this image, or to the image it falls back to. The checks end at the timeout, so Wait
// decides before systemd's own timeout of the health check stops it.
func (h *Health) Wait(ctx context.Context, timeout time.Duration) error {
	interval := h.Interval
	if interval == 0 {
		interval = 5 * time.Second
	}
	var last string
	var denied bool
	err := poll.Until(ctx, "", timeout, interval, func(ctx context.Context) error {
		err := h.Check(ctx)
		if err != nil && err.Error() != last {
			last = err.Error()
			log.Printf("not healthy yet: %v", err)
		}
		_, denied = errors.AsType[poll.Permanent](err)
		return err
	})
	switch {
	case err == nil:
		log.Print("the node is healthy")
		h.forgetFailedBoot()
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case denied:
		// A node health hook denied the boot, which waiting does not change.
		return h.unhealthy(ctx, err)
	}
	return h.unhealthy(ctx, fmt.Errorf("the node did not become healthy within %v: %s", timeout, last))
}

// Stopped handles a health check that ended undecided, stopped at its unit's timeout or crashed;
// result and status are systemd's $SERVICE_RESULT and $EXIT_STATUS for ExecStopPost=. Like Wait
// after an unhealthy boot, it records the boot and reboots only when that leads the boot loader
// on, so a boot with nothing to fall back to never reboots in a loop. A check that succeeded or
// failed with status 1 decided by itself.
func (h *Health) Stopped(ctx context.Context, result, status string) error {
	if result == "" || result == "success" || result == "exit-code" && status == "1" {
		return nil
	}
	return h.unhealthy(ctx, fmt.Errorf("the health check ended before it decided: %s, status %s", result, status))
}

// unhealthy records a boot that was not found healthy and reboots the node when that leads the
// boot loader on.
func (h *Health) unhealthy(ctx context.Context, err error) error {
	h.record(ctx, err)
	reboot, why := h.rebootHelps()
	if !reboot {
		log.Printf("%v; not rebooting: %s", err, why)
		return err
	}
	log.Printf("%v; rebooting: %s", err, why)
	if _, rerr := tool.Run(ctx, h.Run, "systemctl", "reboot", "--no-block"); rerr != nil {
		return fmt.Errorf("%w; the reboot failed: %v", err, rerr)
	}
	return err
}

// booted finds the entry the node booted and the root hash of the store it runs.
func (h *Health) booted() (esp.Entry, []byte, error) {
	running, err := uki.RunningHash(h.Cmdline)
	if err != nil {
		return esp.Entry{}, nil, err
	}
	entries, err := esp.Entries(h.ESP)
	if err != nil {
		return esp.Entry{}, running, err
	}
	booted, err := upgrade.Booted(entries, h.EFIVars, running)
	return booted, running, err
}

// rebootHelps says whether a reboot after an unhealthy boot leads the boot loader on, and why.
func (h *Health) rebootHelps() (bool, string) {
	entries, err := esp.Entries(h.ESP)
	if err != nil {
		return false, err.Error()
	}
	running, err := uki.RunningHash(h.Cmdline)
	if err != nil {
		return false, err.Error()
	}
	return upgrade.RebootHelps(entries, h.EFIVars, running)
}

// forgetFailedBoot removes the record of a failed boot once a boot the loader counts was found
// healthy: the node boots that image for good, and the record would describe an image it tried
// before.
func (h *Health) forgetFailedBoot() {
	booted, _, err := h.booted()
	if err != nil || booted.TriesLeft < 0 {
		return
	}
	if err := os.Remove(h.Record); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("remove the record of a failed boot: %v", err)
	}
}

// recordLines is how much of the boot's journal a failed boot keeps.
const recordLines = 30

// record keeps the journal lines chalkd and the health check wrote during this boot, with the
// failure, in a file on VAR, where the image the node falls back to finds them. The journal does
// not serve: the read-only image makes a new machine ID at every boot, under which the journal of
// a boot is kept apart from the others. The record names the store of the boot and the generation
// of its entry, which stays the same while the boot loader counts it.
func (h *Health) record(ctx context.Context, failure error) {
	booted, running, _ := h.booted()
	out, err := tool.Run(ctx, h.Run, "journalctl", "--boot", "--no-pager", "--output=short-iso", "--lines="+strconv.Itoa(recordLines), "--unit=chalkd.service", "--unit=chalkos-health.service")
	text := recordHeader(running, booted.Generation) + "\n" + string(out)
	if err != nil {
		text += fmt.Sprintf("the journal could not be read: %v\n", err)
	}
	text += failure.Error() + "\n"
	if err := atomicfile.WriteFile(h.Record, []byte(text), 0o600); err != nil {
		log.Printf("record the failed boot: %v", err)
	}
}
