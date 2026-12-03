package chalkctl

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/pflag"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/sdk/engine"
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
	}
}

// openRun takes the run lock of the cluster s reaches for a run of the command what, as
// "node reboot". The caller closes the store once the run ended.
func (a *app) openRun(s nodeSet, f flavor.NodeFlags, what string) (*engine.FileStore, error) {
	return a.openRuns(f, runsName(s.cluster), fmt.Sprintf("chalkctl %s (pid %d)", what, os.Getpid()))
}

// startRun starts e's run of rec, whose record store keeps, under a new fence over every node of
// the cluster s reaches, and names on standard error the nodes whose fence chalkctl could not read
// or another executor raised. A new run names the unfinished run it replaces; with resume, the run
// continues the unfinished run its request names. The returned context carries the token.
func (a *app) startRun(ctx context.Context, e *engine.Engine, rec *engine.Record, s nodeSet, store *engine.FileStore, what string, resume bool) (context.Context, error) {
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
	a.sayUnread(taken)
	a.sayOtherClusters(taken, s.cluster.InventoryName())
	a.sayNewer(taken)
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

// noDelivery is the FrontEnd part of a run that delivers no config by itself.
type noDelivery struct{}

func (noDelivery) Version(context.Context, *client.Conn, string) (string, error) {
	return "", fmt.Errorf("the run delivers no config")
}

func (noDelivery) Delivery(context.Context, *client.Conn, string, time.Duration) (*nodev1.ApplyConfigRequest, engine.DeliveredConfig, error) {
	return nil, engine.DeliveredConfig{}, fmt.Errorf("the run delivers no config")
}

func (noDelivery) Applied(string, *nodev1.ApplyConfigResponse)         {}
func (noDelivery) Finish(_ context.Context, _ string, err error) error { return err }
