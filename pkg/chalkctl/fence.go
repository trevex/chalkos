package chalkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"time"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	"github.com/trevex/chalkos/pkg/strs"
)

// exitFenced is chalkctl's exit status when another run took over the cluster, EX_TEMPFAIL.
const exitFenced = 75

// executorName names chalkctl's runs on the nodes, as "chalkctl/alice@x1"; "chalkctl" when the
// user or the host is unknown.
func executorName() string {
	u, uerr := user.Current()
	host, herr := os.Hostname()
	if uerr != nil || herr != nil {
		return "chalkctl"
	}
	return "chalkctl/" + u.Username + "@" + host
}

// runsDir is where the cluster's run files are: --runs-dir, else $CHALKOSRUNSDIR, else runs/
// beside a secrets file read from a local path, else $XDG_STATE_HOME/chalkos/runs, as with a
// client file, a secrets file from standard input or a provider URI.
func (a *app) runsDir(f flavor.NodeFlags) string {
	path := f.Secrets.Path
	switch {
	case f.RunsDir != "":
		return f.RunsDir
	case os.Getenv(flavor.RunsDirEnv) != "":
		return os.Getenv(flavor.RunsDirEnv)
	case path != "" && path != "-" && !providerPrefix.MatchString(path):
		return filepath.Join(filepath.Dir(path), "runs")
	}
	state := a.stateHome
	if state == "" {
		state = filepath.Join(a.home, ".local", "state")
	}
	return filepath.Join(state, "chalkos", "runs")
}

// fencing is a command's hold of its cluster's run lock and the token it took.
type fencing struct {
	store *engine.FileStore
	taken engine.Taken
}

// Close releases the run lock.
func (f *fencing) Close() {
	if f != nil {
		f.store.Close()
	}
}

// fence takes the run lock of the cluster s reaches and a token newer than every fence the nodes
// of read hold, raises the nodes of raise to it, and returns ctx carrying it. It names on
// standard error the nodes whose fence another executor raised. what names the command in the
// lock, as "config apply". The caller closes the fencing once the command ended.
func (a *app) fence(ctx context.Context, s nodeSet, f flavor.NodeFlags, what string, read, raise []string) (context.Context, *fencing, error) {
	store, err := engine.OpenFileStore(a.runsDir(f), cmp.Or(s.cluster.InventoryName(), "default"), fmt.Sprintf("chalkctl %s (pid %d)", what, os.Getpid()))
	if err != nil {
		return ctx, nil, err
	}
	ctx, taken, err := engine.Take(ctx, store, s, engine.TakeRequest{Cluster: s.cluster.InventoryName(), Executor: a.executor, Read: read, Raise: raise})
	if err != nil {
		store.Close()
		return ctx, nil, err
	}
	a.sayNewer(taken)
	return ctx, &fencing{store: store, taken: taken}, nil
}

// sayNewer names the nodes whose fence the record did not know, one line per token.
func (a *app) sayNewer(taken engine.Taken) {
	by := map[string][]engine.Observed{}
	for _, o := range taken.Newer {
		key := engine.RecordFence{Cluster: o.Fence.GetCluster(), Generation: o.Fence.GetGeneration()}.String()
		by[key] = append(by[key], o)
	}
	for _, token := range slices.Sorted(maps.Keys(by)) {
		var names []string
		for _, o := range by[token] {
			names = append(names, o.Node)
		}
		f := by[token][0].Fence
		fmt.Fprintf(a.stderr, "chalkctl: %s accepted fence %s from %s at %s; this run takes %s\n",
			strs.And(names), token, cmp.Or(f.GetExecutor(), "an unnamed executor"), f.GetAccepted().AsTime().UTC().Format(time.TimeOnly), taken.Fence)
	}
}

// oneOff is fence for a command that changes the nodes named by its own calls alone.
func (a *app) oneOff(ctx context.Context, s nodeSet, f flavor.NodeFlags, what string, names ...string) (context.Context, *fencing, error) {
	return a.fence(ctx, s, f, what, names, nil)
}

// runFence is fence for a run: it reads and raises every node of the cluster.
func (a *app) runFence(ctx context.Context, s nodeSet, f flavor.NodeFlags, what string) (context.Context, *fencing, error) {
	all := s.names()
	return a.fence(ctx, s, f, what, all, all)
}

// fencedOut is err as a command ends that a node refused for another executor's newer token:
// with the line that says so, and exit status 75.
func fencedOut(err error) error {
	accepted, ok := engine.Fenced(err)
	if !ok {
		return err
	}
	return &cli.Exit{Status: exitFenced, Err: errors.Join(err, fmt.Errorf("another run took over this cluster (fence %s)", accepted))}
}
