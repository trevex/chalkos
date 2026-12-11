package chalkctl

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/pflag"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
)

// rolloutQuorumWait is how long a run retries a flavor's gates, such as etcd keeping its quorum
// before a control plane reboots or gets a new API server; at most a run's --timeout. Tests lower
// it.
var rolloutQuorumWait = time.Minute

// printer prints lines to w, one at a time, from any goroutine of a run.
type printer struct {
	mu sync.Mutex
	w  io.Writer
}

func (p *printer) say(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.w, format+"\n", args...)
}

// engine is an orchestration engine of the nodes s reaches, with chalkctl's flavors, timings and
// output: progress through out, warnings on standard error.
func (a *app) engine(s nodeSet, front engine.FrontEnd, out *printer) *engine.Engine {
	generation, secrets := s.creds.trustGeneration()
	return &engine.Engine{
		Nodes: s, Flavors: a.sdk, Executor: a.executor, FrontEnd: front,
		Say: out.say,
		Warn: func(format string, args ...any) {
			fmt.Fprintf(a.stderr, "chalkctl: warning: "+format+"\n", args...)
		},
		Dial: func(_ context.Context, name string) (*client.Conn, error) {
			t, err := s.target(name)
			if err != nil {
				return nil, err
			}
			conn, err := dialInstalled(t)
			if err != nil {
				return nil, flavor.Named(name, err)
			}
			return conn, nil
		},
		Poll: a.poll(), Grace: a.unhealthyGrace, GateWait: rolloutQuorumWait, TrialEnd: trialEnd,
		Renewer: s.renewer(), TrustGeneration: generation, Secrets: secrets, Trust: s.catchUpTrust(),
	}
}

// catchUpTrust is the trust bundle a command gives the nodes s reaches that report an older trust
// generation than the secrets file's, as runsetup.Setup.CatchUpTrust gives it.
func (s nodeSet) catchUpTrust() *nodev1.TrustBundle { return s.setup().CatchUpTrust() }

// renewer issues node certificates from the node issuer of the cluster s reaches, for a run to
// renew those in their renewal window; nil where runsetup.Setup.Renews says a run renews none.
func (s nodeSet) renewer() engine.Renewer {
	if !s.setup().Renews() {
		return nil
	}
	return nodeRenewer{s: s}
}

// nodeRenewer issues node certificates from the node issuer of its cluster, as runsetup.Renewer.
type nodeRenewer struct {
	s nodeSet
	// ignoreRevoked skips a revoked node's renewal, as a run with --ignore-revoked reaches it,
	// where the run otherwise fails the node.
	ignoreRevoked bool
}

func (r nodeRenewer) Renew(ctx context.Context, node string) ([]byte, []byte, *x509.Certificate, error) {
	return runsetup.Renewer{Setup: r.s.setup(), IgnoreRevoked: r.ignoreRevoked}.Renew(ctx, node)
}

// setup is the run setup of the cluster s reaches, printing what it finds: progress on standard
// output, notes and warnings on standard error. The pending revocations that succeed leave the
// secrets file sf names.
func (a *app) setup(s nodeSet, sf flavor.SecretsFlags) *runsetup.Setup {
	st := s.setup()
	st.Executor = a.executor
	st.Output = runsetup.Output{
		Say:  func(format string, args ...any) { fmt.Fprintf(a.stdout, format+"\n", args...) },
		Note: func(format string, args ...any) { fmt.Fprintf(a.stderr, "chalkctl: "+format+"\n", args...) },
		Warn: func(format string, args ...any) { fmt.Fprintf(a.stderr, "chalkctl: warning: "+format+"\n", args...) },
	}
	if st.Secrets != nil {
		st.ClearPending = func(ctx context.Context, names []string) error { return a.clearPending(ctx, sf, s, names) }
	}
	return st
}

// openRun takes the run lock of the cluster s reaches for a run of the command what, as
// "node reboot". The caller closes the store once the run ended. A cluster whose cluster files
// list a retired name runs nothing.
func (a *app) openRun(s nodeSet, f flavor.NodeFlags, what string) (*engine.FileStore, error) {
	if s.creds != nil && s.creds.secrets != nil {
		if err := deliver.RetiredListed(s.cluster.Cluster, *s.creds.secrets); err != nil {
			return nil, err
		}
	}
	return a.openRuns(f, runsName(s.cluster), fmt.Sprintf("chalkctl %s (pid %d)", what, os.Getpid()))
}

// startRun starts e's run of rec, whose record store keeps, under a new fence over every node of
// the cluster s reaches, and says what taking the fence found, as runsetup.Setup.Started does. A
// new run names the unfinished run it replaces; with resume, the run continues the unfinished run
// its request names. The returned context carries the token. The cluster's pending revocations
// run once the run holds its token, and those that succeed leave the secrets file sf names.
func (a *app) startRun(ctx context.Context, e *engine.Engine, rec *engine.Record, s nodeSet, sf flavor.SecretsFlags, store *engine.FileStore, what string, resume bool) (context.Context, error) {
	e.Store = store
	var (
		taken engine.Taken
		err   error
	)
	if resume {
		ctx, taken, err = e.Resume(ctx, rec)
	} else {
		if old, _, lerr := store.Load(ctx); lerr == nil && unfinished(old) {
			fmt.Fprintf(a.stderr, "chalkctl: replacing run %s (%s)\n", old.ID, where(old))
		}
		ctx, taken, err = e.Start(ctx, rec)
	}
	if err != nil {
		return ctx, err
	}
	// The holder only names the run in another command's refusal.
	_ = store.SetHolder(fmt.Sprintf("chalkctl %s %s (pid %d)", what, e.Record().ID, os.Getpid()))
	a.setup(s, sf).Started(ctx, taken, e.TrustGeneration)
	return ctx, nil
}

// commandLine is the command chalkctl runs, for a run's record.
func commandLine() string { return "chalkctl " + strings.Join(os.Args[1:], " ") }

// optionFlags are the flags of the flavors' engine options of a command: what gives their values,
// by flavor, and their names.
type optionFlags struct {
	values map[string]func() map[string]string
	names  []string
}

// get is the values of the flavors' engine options, by flavor.
func (o optionFlags) get() engine.Options {
	opts := engine.Options{}
	for name, get := range o.values {
		opts[name] = get()
	}
	return opts
}

// registerOptions registers on fs the flags of the flavors' engine options of a command, as
// register registers them, such as flavor.Options.UpgradeOptions.
func (a *app) registerOptions(fs *pflag.FlagSet, register func(flavor.Options, *pflag.FlagSet) func() map[string]string) optionFlags {
	before := map[string]bool{}
	fs.VisitAll(func(f *pflag.Flag) { before[f.Name] = true })
	o := optionFlags{values: map[string]func() map[string]string{}}
	for _, p := range a.flavors {
		if opts, ok := p.(flavor.Options); ok {
			o.values[p.Flavor().Name()] = register(opts, fs)
		}
	}
	fs.VisitAll(func(f *pflag.Flag) {
		if !before[f.Name] {
			o.names = append(o.names, f.Name)
		}
	})
	return o
}

// runFlags are the flags of a run's orchestration: --allow-disruption, --set, --allow-degraded
// and --max-pause.
type runFlags struct {
	allowDisruption bool
	set             []string
	allowDegraded   string
	maxPause        time.Duration
}

// disruptive adds to a run's refusal for a disruptive gate how to allow the disruption.
func disruptive(err error) error {
	if _, ok := errors.AsType[*engine.DisruptionError](err); ok {
		return fmt.Errorf("%w; pass --allow-disruption to go ahead", err)
	}
	return err
}

// runFlagNames are the flags of runFlags, which --resume refuses: it takes their values from the
// run's record.
var runFlagNames = []string{"allow-disruption", "set", "allow-degraded", "max-pause"}

func (r *runFlags) register(fs *pflag.FlagSet) {
	fs.BoolVar(&r.allowDisruption, "allow-disruption", false, "go ahead where a flavor's gate says the cluster loses availability, such as its quorum while one of few coordinators reboots; the run prints each reason before it starts")
	fs.StringArrayVar(&r.set, "set", nil, "FLAVOR.FLAG=VALUE: set a flag of a flavor's orchestration descriptor, such as --set acmedb.skipVacuum=true; may be repeated")
	fs.StringVar(&r.allowDegraded, "allow-degraded", "", "REASON: start the run although its cluster's health is not OK; the reason goes into the run's record")
	fs.DurationVar(&r.maxPause, "max-pause", engine.DefaultMaxPause, "how long the run may pause for its cluster's health before it stops, paused, for --resume to continue")
}

// given reports whether a flag of runFlags was given, as changed tells.
func (r runFlags) given(changed func(string) bool) bool {
	return slices.ContainsFunc(runFlagNames, changed)
}

// values are the --set values by flavor and flag; one that is no FLAVOR.FLAG=VALUE is refused.
func (r runFlags) values() (engine.Options, error) {
	var set engine.Options
	for _, v := range r.set {
		key, value, ok := strings.Cut(v, "=")
		fl, name, dotted := strings.Cut(key, ".")
		if !ok || !dotted || fl == "" || name == "" {
			return nil, cli.Usagef("--set %s: give FLAVOR.FLAG=VALUE", v)
		}
		if set == nil {
			set = engine.Options{}
		}
		if set[fl] == nil {
			set[fl] = map[string]string{}
		}
		set[fl][name] = value
	}
	return set, nil
}

// apply puts the flags into req, or with resumed the values the run recorded.
func (r runFlags) apply(req *engine.Request, resumed *engine.Record) error {
	if resumed != nil {
		req.AllowDisruption, req.Set, req.AllowDegraded = resumed.Inputs.AllowDisruption, resumed.Inputs.Set, resumed.Inputs.AllowDegraded
		if resumed.Inputs.MaxPause != "" {
			d, err := time.ParseDuration(resumed.Inputs.MaxPause)
			if err != nil {
				return fmt.Errorf("run %s recorded --max-pause %q: %w", resumed.ID, resumed.Inputs.MaxPause, err)
			}
			req.MaxPause = d
		}
		return nil
	}
	if r.maxPause <= 0 {
		return cli.Usagef("--max-pause %v: give a duration above zero", r.maxPause)
	}
	set, err := r.values()
	req.AllowDisruption, req.Set, req.AllowDegraded, req.MaxPause = r.allowDisruption, set, r.allowDegraded, r.maxPause
	return err
}
