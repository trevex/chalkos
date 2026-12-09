package chalkctl

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// exitFenced is chalkctl's exit status when another run took over the cluster, EX_TEMPFAIL.
const exitFenced = 75

// executorName names this chalkctl process on the nodes, as "chalkctl/alice@x1#3f9a": the user,
// the host, and a random suffix that tells two commands of theirs apart, as a node admits a token
// equal to its own only from the executor that sent it first. "chalkctl#3f9a" when the user or
// the host is unknown.
func executorName() string {
	var b [2]byte
	rand.Read(b[:])
	suffix := "#" + hex.EncodeToString(b[:])
	u, uerr := user.Current()
	host, herr := os.Hostname()
	if uerr != nil || herr != nil {
		return "chalkctl" + suffix
	}
	return "chalkctl/" + u.Username + "@" + host + suffix
}

// chosenRunsDir is --runs-dir, else $CHALKOSRUNSDIR; empty without either.
func (a *app) chosenRunsDir(f flavor.NodeFlags) string {
	return cmp.Or(f.RunsDir, os.Getenv(flavor.RunsDirEnv))
}

// stateRunsDir is $XDG_STATE_HOME/chalkos/runs, ~/.local/state/chalkos/runs without it.
func (a *app) stateRunsDir() string {
	state := a.stateHome
	if state == "" {
		state = filepath.Join(a.home, ".local", "state")
	}
	return filepath.Join(state, "chalkos", "runs")
}

// runsDirs are where the cluster's run files may be, in the order a command tries them:
// --runs-dir, else $CHALKOSRUNSDIR, else runs/ beside a secrets file read from a local path, the
// one --secrets or else the Cluster names, and then, should chalkctl not be allowed to write there,
// the state directory's; else the state directory's alone, as with a client file and no Cluster
// that names a secrets file, a secrets file from standard input or a provider URI.
func (a *app) runsDirs(f flavor.NodeFlags) []string {
	if dir := a.chosenRunsDir(f); dir != "" {
		return []string{dir}
	}
	path := f.Secrets.Path
	if path == "" {
		// The command loaded its cluster files already, and refused them were they broken.
		if c, err := a.chosenCluster(context.Background(), f.ClusterFlags); err == nil && c != nil {
			path, _ = clusterSecretsPath(c)
		}
	}
	if path != "" && path != "-" && !providerPrefix.MatchString(path) {
		return []string{filepath.Join(filepath.Dir(path), "runs"), a.stateRunsDir()}
	}
	return []string{a.stateRunsDir()}
}

// readRecord reads the cluster's record with the newest fence of every run directory of f, and the
// directory that holds it: a command writes to the first it may write to, so an older record may
// be left in one before it; nil without one.
func (a *app) readRecord(f flavor.NodeFlags, cluster string) (*engine.Record, string, error) {
	var (
		newest *engine.Record
		in     string
	)
	for _, dir := range a.runsDirs(f) {
		rec, err := engine.ReadRecord(dir, cluster)
		if err != nil {
			return nil, "", err
		}
		if rec != nil && (newest == nil || rec.Fence.Generation > newest.Fence.Generation) {
			newest, in = rec, dir
		}
	}
	return newest, in, nil
}

// openRuns opens the cluster's run files and takes its run lock in the first run directory of f
// chalkctl can write to, and refuses a cluster the chalkos controller runs unless f takes it
// over. A *engine.LockedError names the lock file, wherever it is.
func (a *app) openRuns(f flavor.NodeFlags, cluster, holder string) (*engine.FileStore, error) {
	store, err := a.openRunStore(f, cluster, holder)
	if err != nil {
		return nil, err
	}
	return a.handoverChecked(store, f, cluster)
}

// openRunStore opens the cluster's run files and takes its run lock in the first run directory
// of f chalkctl can write to. A *engine.LockedError names the lock file, wherever it is. It does
// not check the handover: chalkctl cluster import does.
func (a *app) openRunStore(f flavor.NodeFlags, cluster, holder string) (*engine.FileStore, error) {
	var failed []string
	for _, dir := range a.runsDirs(f) {
		store, err := engine.OpenFileStore(dir, cluster, holder)
		if err == nil || !unwritable(err) || a.chosenRunsDir(f) != "" {
			return store, err
		}
		failed = append(failed, err.Error())
	}
	return nil, fmt.Errorf("chalkctl may write to no run directory (%s); name one with --runs-dir or $%s", strings.Join(failed, "; "), flavor.RunsDirEnv)
}

// unwritable reports whether err is a directory or file chalkctl may not write to.
func unwritable(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS)
}

// runsName names the run files of the cluster c: its name, "default" without cluster files.
func runsName(c *cluster) string { return cmp.Or(c.name, "default") }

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
	store, err := a.openRuns(f, runsName(s.cluster), runsHolder(what))
	if err != nil {
		return ctx, nil, err
	}
	return a.fenceWith(ctx, store, s, read, raise)
}

// runsHolder is what a command that holds a run lock writes in it, as "chalkctl config apply
// (pid 2)".
func runsHolder(what string) string { return fmt.Sprintf("chalkctl %s (pid %d)", what, os.Getpid()) }

// openRunsWait is openRuns, but waits for a run lock another command holds, calling waiting with
// what the lock file says of its holder once it has to wait.
func (a *app) openRunsWait(ctx context.Context, f flavor.NodeFlags, cluster, holder string, waiting func(holder string)) (*engine.FileStore, error) {
	store, err := a.openRunStoreWait(ctx, f, cluster, holder, waiting)
	if err != nil {
		return nil, err
	}
	return a.handoverChecked(store, f, cluster)
}

// openRunStoreWait is openRunStore, but waits for a run lock another command holds, as
// openRunsWait does. It does not check the handover.
func (a *app) openRunStoreWait(ctx context.Context, f flavor.NodeFlags, cluster, holder string, waiting func(holder string)) (*engine.FileStore, error) {
	var failed []string
	for _, dir := range a.runsDirs(f) {
		store, err := engine.OpenFileStoreWait(ctx, dir, cluster, holder, waiting)
		if err == nil || !unwritable(err) || a.chosenRunsDir(f) != "" {
			return store, err
		}
		failed = append(failed, err.Error())
	}
	return nil, fmt.Errorf("chalkctl may write to no run directory (%s); name one with --runs-dir or $%s", strings.Join(failed, "; "), flavor.RunsDirEnv)
}

// fenceWith is fence with the run store of the cluster s reaches opened already: it closes it when
// it fails.
func (a *app) fenceWith(ctx context.Context, store *engine.FileStore, s nodeSet, read, raise []string) (context.Context, *fencing, error) {
	ctx, taken, err := a.setup(s, flavor.SecretsFlags{}).Fence(ctx, store, read, raise)
	if err != nil {
		store.Close()
		return ctx, nil, err
	}
	return ctx, &fencing{store: store, taken: taken}, nil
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
// with the line that says so, and exit status 75. An engine run's names the runs describe that
// shows its own record, whatever cluster the newer token is of.
func fencedOut(err error) error {
	accepted, ok := engine.Fenced(err)
	if !ok {
		return err
	}
	took := fmt.Errorf("another run took over this cluster (fence %s); this run sent nothing else", accepted)
	if run, ok := errors.AsType[fencedRun](err); ok {
		took = fmt.Errorf("%w.\n  %s shows what it did", took, run.describe)
	}
	return &cli.Exit{Status: exitFenced, Err: errors.Join(err, took)}
}
