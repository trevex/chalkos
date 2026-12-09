package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/revocation"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

type nodeRevokeFlags struct {
	node   nodeFlags
	reason string
	retire bool
}

// nodeRevokeCommand revokes a name's certificates issued until now, or retires the name, for the
// cluster.
func (a *app) nodeRevokeCommand() *cobra.Command {
	var f nodeRevokeFlags
	cmd := a.command(&cobra.Command{
		Use:         "revoke <name>",
		Short:       "Revoke a name's certificates issued until now, or retire the name, on every node of the cluster",
		Long:        nodeRevokeLong,
		Example:     nodeRevokeExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeRevoke(ctx, f, pos[0]) })
	fs := cmd.Flags()
	registerListChange(&f.node.NodeFlags, fs)
	fs.StringVar(&f.reason, "reason", "", "why the name is revoked, kept with its cutoff")
	fs.BoolVar(&f.retire, "retire", false, "retire the name: no certificate is ever issued for it again, and the cluster's own software refuses it too")
	return cmd
}

// registerListChange registers the flags of a command that changes the lists: those of a command
// that changes nodes.
func registerListChange(f *flavor.NodeFlags, fs *pflag.FlagSet) {
	f.Register(fs)
	f.RegisterRuns(fs)
}

type nodeRemoveFlags struct {
	node     nodeFlags
	keepName bool
}

// nodeRemoveCommand runs the remove phase of a node's flavor and retires its name.
func (a *app) nodeRemoveCommand() *cobra.Command {
	var f nodeRemoveFlags
	cmd := a.command(&cobra.Command{
		Use:         "remove <node>",
		Short:       "Remove a node from its cluster: run its flavor's remove phase, then retire its name",
		Long:        nodeRemoveLong,
		Example:     nodeRemoveExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeRemove(ctx, f, pos[0]) })
	fs := cmd.Flags()
	registerListChange(&f.node.NodeFlags, fs)
	fs.BoolVar(&f.keepName, "keep-name", false, "keep the name, for a node reinstalled under it: revoke it with chalkctl node revoke before the install")
	return cmd
}

// nodeRemove runs the remove phase of the descriptor of the cluster's images about the node, under
// the cluster's run lock and fence, and then retires the name unless keepName. A remove phase
// that fails retires nothing.
func (a *app) nodeRemove(ctx context.Context, f nodeRemoveFlags, name string) error {
	r, err := a.openRevocation(ctx, f.node, "node remove", name)
	if err != nil {
		return err
	}
	defer r.close()
	if err := r.change.Fence(ctx); err != nil {
		return err
	}
	r.change.RunPending(ctx)
	if !r.change.Listed(name) {
		return fmt.Errorf("no MachinePool or Machine of the cluster files declares %s", name)
	}
	if err := r.change.RemovePhase(ctx, name, fmt.Sprintf("remove-%s-%d", name, time.Now().UnixNano())); err != nil {
		return fmt.Errorf("the remove phase of %s stopped: %w; the name is not retired, run chalkctl node remove %s again", name, err, name)
	}
	if f.keepName {
		fmt.Fprintf(a.stdout, "removed: %s. Its name stays: revoke it with chalkctl node revoke %s before you install a node under it again\n", name, name)
		return nil
	}
	return a.revokeIn(ctx, r, nodeRevokeFlags{node: f.node, reason: "removed", retire: true}, name)
}

// nodeUnrevokeCommand drops a name's cutoff.
func (a *app) nodeUnrevokeCommand() *cobra.Command {
	var f nodeFlags
	cmd := a.command(&cobra.Command{
		Use:         "unrevoke <name>",
		Short:       "Drop a name's cutoff on every node of the cluster",
		Long:        nodeUnrevokeLong,
		Example:     nodeUnrevokeExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeUnrevoke(ctx, f, pos[0]) })
	registerListChange(&f.NodeFlags, cmd.Flags())
	return cmd
}

// pruneRevocationsCommand drops the cutoffs every certificate of which has expired.
func (a *app) pruneRevocationsCommand() *cobra.Command {
	var f nodeFlags
	cmd := a.command(&cobra.Command{
		Use:         "prune-revoked",
		Short:       "Drop the cutoffs whose certificates have all expired",
		Long:        pruneRevocationsLong,
		Example:     pruneRevocationsExample,
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, _ []string) error { return a.pruneRevocations(ctx, f) })
	registerListChange(&f.NodeFlags, cmd.Flags())
	return cmd
}

func (a *app) nodeRevoke(ctx context.Context, f nodeRevokeFlags, name string) error {
	r, err := a.openRevocation(ctx, f.node, "node revoke", name)
	if err != nil {
		return err
	}
	defer r.close()
	if err := r.change.Fence(ctx); err != nil {
		return err
	}
	r.change.RunPending(ctx)
	return a.revokeIn(ctx, r, f, name)
}

// revokeIn revokes or retires the name in the change r, which holds the cluster's run lock and
// fence.
func (a *app) revokeIn(ctx context.Context, r *listChange, f nodeRevokeFlags, name string) error {
	var e clustersecrets.Revocation
	from, err := r.lists(ctx, func(s *clustersecrets.Secrets) error {
		if !f.retire {
			var err error
			e, err = s.Revoke(name, f.reason, time.Now())
			return err
		}
		changed, err := s.Retire(name)
		if err == nil && !changed {
			fmt.Fprintf(a.stdout, "%s is retired already\n", name)
			return revocation.ErrUnchanged
		}
		return err
	})
	if err != nil {
		return err
	}
	listed := r.change.Listed(name)
	switch {
	case f.retire && listed:
		fmt.Fprintf(a.stdout, "retired: %s (cluster %s). The name can never be issued again.\n", name, r.cluster.name)
	case f.retire:
		fmt.Fprintf(a.stdout, "retired: %s. The name can never be issued again.\n", name)
	default:
		rev, err := r.cur.RevocationList()
		if err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "revocations v%d: certificates of %s issued before %s are revoked\n", rev.Version, name, e.IssuedBefore.UTC().Format(time.RFC3339))
	}
	r.sayGeneration(from)
	// The cluster that lists the name has its flavor refuse it too; one that fails is pending,
	// which the cluster's next command runs again.
	if _, err := r.change.Entry(ctx, name, f.retire); err != nil {
		return err
	}
	if err := r.push(ctx, from); err != nil {
		return err
	}
	if !listed {
		return nil
	}
	c := r.cluster
	if f.retire {
		if c.Fleet().OwnDocument(name) {
			fmt.Fprintf(a.stderr, "chalkctl: delete the Machine document of %s (%s); a retired name can't be declared\n", name, c.docs.Display(c.Fleet().DeclaredIn(name)))
		} else {
			fmt.Fprintf(a.stderr, "chalkctl: remove %s from %s; a retired name can't be listed\n", name, c.Fleet().Declaration(name))
		}
		return nil
	}
	if w, ok := pluginOf[flavor.CutoffWarning](a.flavors, c.Fleet().Spec.Flavor); ok {
		d, _ := r.declarations(name)
		if line := w.CutoffWarning(c.name, name, e.IssuedBefore, d); line != "" {
			fmt.Fprintf(a.stderr, "chalkctl: warning: cluster %s (%s): %s\n", c.name, c.Fleet().Spec.Flavor, line)
		}
	}
	return nil
}

func (a *app) nodeUnrevoke(ctx context.Context, f nodeFlags, name string) error {
	r, err := a.openRevocation(ctx, f, "node unrevoke", name)
	if err != nil {
		return err
	}
	defer r.close()
	// A retired name is refused before any fence is raised.
	if r.cur.IsRetired(name) {
		return r.cur.Unrevoke(name)
	}
	if err := r.change.Fence(ctx); err != nil {
		return err
	}
	r.change.RunPending(ctx)
	from, err := r.lists(ctx, func(s *clustersecrets.Secrets) error { return s.Unrevoke(name) })
	if err != nil {
		return err
	}
	rev, err := r.cur.RevocationList()
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "revocations v%d: %s has no cutoff any more\n", rev.Version, name)
	r.sayGeneration(from)
	return r.push(ctx, from)
}

func (a *app) pruneRevocations(ctx context.Context, f nodeFlags) error {
	r, err := a.openRevocation(ctx, f, "node prune-revoked")
	if err != nil {
		return err
	}
	defer r.close()
	if err := r.change.Fence(ctx); err != nil {
		return err
	}
	r.change.RunPending(ctx)
	if p := r.cur.PendingRevocations; r.cluster != nil && len(p) > 0 {
		var names []string
		for _, e := range p {
			names = append(names, e.Name)
		}
		return fmt.Errorf("revocations are pending (cluster %s: %s); prune-revoked drops nothing until their flavor part succeeds, which the cluster's next command tries again", r.cluster.name, strs.And(names))
	}
	var pruned []string
	from, err := r.lists(ctx, func(s *clustersecrets.Secrets) error {
		var err error
		if pruned, err = s.PruneRevocations(time.Now()); err == nil && len(pruned) == 0 {
			return revocation.ErrUnchanged
		}
		return err
	})
	if err != nil {
		return err
	}
	if len(pruned) == 0 {
		fmt.Fprintln(a.stdout, "pruned nothing: every cutoff may still refuse a valid certificate")
		return nil
	}
	rev, err := r.cur.RevocationList()
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "revocations v%d: pruned %s, whose certificates have all expired\n", rev.Version, strs.And(pruned))
	r.sayGeneration(from)
	return r.push(ctx, from)
}

// listChange is a change of the lists: the secrets file, which it locks for each write alone, and
// the cluster in the cluster files, whose run lock it holds for the command's life. The lists and
// the trust generation are the core part of the file, which only a command that holds the run lock
// of every cluster of the file writes: so the file holds the command's cluster alone.
type listChange struct {
	a    *app
	file *secretsFile
	// cur is the secrets as the change leaves them, which the credentials hold too.
	cur   *clustersecrets.Secrets
	creds *credentials
	// cluster is the command's cluster and store its run store; nil without cluster files.
	cluster *cluster
	store   *engine.FileStore
	change  *revocation.Change
}

// declarations are the materials declarations of the image the cluster files give the node.
func (r *listChange) declarations(name string) (*materials.Declarations, error) {
	ct, err := r.cluster.ImageContract(name)
	if err != nil {
		return nil, err
	}
	return ct.Declarations()
}

// openRevocation takes the run lock of the cluster in the cluster files, waiting for a command
// that holds it and naming it, and reads the secrets file, for a change of the lists. The secrets
// file from standard input is refused: the change could not be written back, and so is a secrets
// file of another cluster. A name of a node
// of another cluster is refused, naming its cluster.
func (a *app) openRevocation(ctx context.Context, f nodeFlags, what string, names ...string) (_ *listChange, err error) {
	path, err := a.secretsPath(ctx, f.Secrets)
	if err != nil {
		return nil, err
	}
	if path == "-" {
		return nil, errors.New("the secrets file from standard input can't be written back with the changed lists; name the file with --secrets")
	}
	docs, err := a.loadDocuments(ctx, f.ClusterFlags)
	if err != nil {
		return nil, err
	}
	r := &listChange{a: a}
	defer func() {
		if err != nil {
			r.close()
		}
	}()
	if docs != nil {
		fc, err := chooseCluster(docs, f.ClusterFlags, names)
		if err != nil {
			return nil, err
		}
		c := a.clusterOf(ctx, docs, fc)
		name := runsName(c)
		if r.store, err = a.openRunsWait(ctx, f.NodeFlags, name, runsHolder(what), func(holder string) {
			fmt.Fprintf(a.stdout, "waiting for the run of %s (%s)\n", name, holder)
		}); err != nil {
			return nil, err
		}
		r.cluster = c
	}
	if r.file, err = a.openSecretsPerWrite(ctx, f.Secrets, changeFlags{}); err != nil {
		return nil, err
	}
	if r.cluster != nil {
		if err := r.file.secrets.CheckCluster(r.cluster.name); err != nil {
			return nil, err
		}
	}
	if r.creds, err = secretCredentials(r.file.secrets); err != nil {
		return nil, err
	}
	r.creds.secretsName = filepath.Base(r.file.path)
	r.cur = r.creds.secrets
	r.change = &revocation.Change{Secrets: r.cur, Update: r.update}
	if r.cluster != nil {
		addresses, err := f.addresses(r.cluster, "")
		if err != nil {
			return nil, err
		}
		s := nodeSet{cluster: r.cluster, creds: r.creds, addresses: addresses, release: a.releases}
		r.change.Setup, r.change.Store = a.setup(s, flavor.SecretsFlags{}), r.store
	}
	return r, nil
}

// close releases the run lock.
func (r *listChange) close() {
	if r.store != nil {
		r.store.Close()
	}
	if r.file != nil {
		r.file.Close()
	}
}

// update writes change into the secrets file as it is then and returns what it wrote, or what it
// read when change returned revocation.ErrUnchanged, which comes back.
func (r *listChange) update(ctx context.Context, change func(*clustersecrets.Secrets) error) (clustersecrets.Secrets, error) {
	unchanged := false
	s, err := r.a.updateSecretsFile(ctx, r.file, func(s *clustersecrets.Secrets) error {
		err := change(s)
		if errors.Is(err, revocation.ErrUnchanged) {
			unchanged = true
			return errUnchanged
		}
		return err
	})
	if err == nil && unchanged {
		return s, revocation.ErrUnchanged
	}
	return s, err
}

// lists writes change into the secrets file through the change of the lists and returns the
// trust generation before it; a change that leaves the lists as they are writes nothing.
func (r *listChange) lists(ctx context.Context, change func(*clustersecrets.Secrets) error) (uint64, error) {
	from, err := r.change.Lists(ctx, change)
	if errors.Is(err, revocation.ErrUnchanged) {
		err = nil
	}
	return from, err
}

// sayGeneration says how the trust generation moved.
func (r *listChange) sayGeneration(from uint64) {
	if to := r.cur.TrustGeneration; to != from {
		fmt.Fprintf(r.a.stdout, "trust generation %d → %d\n", from, to)
	}
}

// push gives every node of the cluster the new trust bundle, once the trust generation moved on
// from from, and says what it reached. Without cluster files nothing is pushed: the nodes get the
// lists with their next delivery. A push that fails, and a node that refuses the bundle, fail the
// command once every node is asked.
func (r *listChange) push(ctx context.Context, from uint64) error {
	if r.cur.TrustGeneration == from {
		return nil
	}
	if r.change.Setup == nil {
		fmt.Fprintln(r.a.stdout, "no cluster files name the nodes; they get the lists with their next delivery")
		return nil
	}
	rep, err := r.change.Push(ctx, from)
	r.a.sayPushed(rep)
	return err
}
