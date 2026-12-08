package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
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
	if err := r.fence(ctx); err != nil {
		return err
	}
	r.runPending(ctx)
	lister := r.lister(name)
	if lister == nil {
		return fmt.Errorf("no MachinePool or Machine of the fleet documents declares %s", name)
	}
	b, err := lister.s.cluster.Bundle()
	if err != nil {
		return err
	}
	if b != nil && b.Descriptor != nil && len(b.Descriptor.Phases["remove"].Actions) > 0 {
		run := fmt.Sprintf("remove-%s-%d", name, time.Now().UnixNano())
		if err := a.setup(lister.s, flavor.SecretsFlags{}).RunActions(lister.ctx, b, "remove", run, orchestration.PlaceStep, name, nil); err != nil {
			return fmt.Errorf("the remove phase of %s stopped: %w; the name is not retired, run chalkctl node remove %s again", name, err, name)
		}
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
	if err := r.fence(ctx); err != nil {
		return err
	}
	r.runPending(ctx)
	return a.revokeIn(ctx, r, f, name)
}

// revokeIn revokes or retires the name in the change r, which holds the cluster's run lock and
// fence.
func (a *app) revokeIn(ctx context.Context, r *listChange, f nodeRevokeFlags, name string) error {
	from := r.cur.TrustGeneration
	var err error
	var e clustersecrets.Revocation
	err = r.update(ctx, func(s *clustersecrets.Secrets) error {
		from = s.TrustGeneration
		if !f.retire {
			e, err = s.Revoke(name, f.reason, time.Now())
			return err
		}
		changed, err := s.Retire(name)
		if err == nil && !changed {
			fmt.Fprintf(a.stdout, "%s is retired already\n", name)
			return errUnchanged
		}
		return err
	})
	if err != nil {
		return err
	}
	lister := r.lister(name)
	switch {
	case f.retire && lister != nil:
		fmt.Fprintf(a.stdout, "retired: %s (cluster %s). The name can never be issued again.\n", name, lister.s.cluster.name)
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
	if lister != nil {
		// The cluster that lists the name has its flavor refuse it too; one that fails is
		// pending, which the cluster's next command runs again.
		if err := a.setup(lister.s, flavor.SecretsFlags{}).RevokeEntry(lister.ctx, r.cur, name, f.retire); err != nil {
			fmt.Fprintf(a.stderr, "chalkctl: warning: cluster %s (%s): %v; the revocation is pending, and the cluster's next command runs it again\n", lister.s.cluster.name, lister.s.cluster.Fleet().Spec.Flavor, err)
			pending := []clustersecrets.PendingRevocation{{Name: name, Retired: f.retire}}
			if err := r.update(context.WithoutCancel(ctx), func(s *clustersecrets.Secrets) error {
				s.RecordPending(lister.s.cluster.name, pending, time.Now())
				return nil
			}); err != nil {
				return err
			}
		}
	}
	if err := r.push(from); err != nil {
		return err
	}
	if lister == nil {
		return nil
	}
	c := lister.s.cluster
	if f.retire {
		if c.Fleet().OwnDocument(name) {
			fmt.Fprintf(a.stderr, "chalkctl: delete the Machine document of %s (%s); a retired name can't be declared\n", name, c.docs.Display(c.Fleet().DeclaredIn(name)))
		} else {
			fmt.Fprintf(a.stderr, "chalkctl: remove %s from %s; a retired name can't be listed\n", name, c.Fleet().Declaration(name))
		}
		return nil
	}
	if w, ok := pluginOf[flavor.CutoffWarning](a.flavors, c.Fleet().Spec.Flavor); ok {
		d, _ := lister.declarations(name)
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
	if err := r.fence(ctx); err != nil {
		return err
	}
	r.runPending(ctx)
	from := r.cur.TrustGeneration
	if err := r.update(ctx, func(s *clustersecrets.Secrets) error {
		from = s.TrustGeneration
		return s.Unrevoke(name)
	}); err != nil {
		return err
	}
	rev, err := r.cur.RevocationList()
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "revocations v%d: %s has no cutoff any more\n", rev.Version, name)
	r.sayGeneration(from)
	return r.push(from)
}

func (a *app) pruneRevocations(ctx context.Context, f nodeFlags) error {
	r, err := a.openRevocation(ctx, f, "node prune-revoked")
	if err != nil {
		return err
	}
	defer r.close()
	if err := r.fence(ctx); err != nil {
		return err
	}
	r.runPending(ctx)
	var pending []string
	for _, c := range r.clusters {
		if p := r.cur.PendingOf(c.s.cluster.name); len(p) > 0 {
			var names []string
			for _, e := range p {
				names = append(names, e.Name)
			}
			pending = append(pending, fmt.Sprintf("cluster %s: %s", c.s.cluster.name, strs.And(names)))
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("revocations are pending (%s); prune-revoked drops nothing until their flavor part succeeds, which the cluster's next command tries again", strings.Join(pending, "; "))
	}
	from := r.cur.TrustGeneration
	var pruned []string
	if err := r.update(ctx, func(s *clustersecrets.Secrets) error {
		from = s.TrustGeneration
		if pruned, err = s.PruneRevocations(time.Now()); err == nil && len(pruned) == 0 {
			return errUnchanged
		}
		return err
	}); err != nil {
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
	return r.push(from)
}

// listChange is a change of the lists: the secrets file, which it locks for each write alone, and
// the cluster of the fleet documents, whose run lock it holds for the command's life. The lists and
// the trust generation are the core part of the file, which only a command that holds the run lock
// of every cluster of the file writes: so the file holds the command's cluster alone.
type listChange struct {
	a    *app
	f    flavor.NodeFlags
	file *secretsFile
	// cur is the secrets as the change leaves them.
	cur   clustersecrets.Secrets
	creds *credentials
	// clusters is the command's cluster; none without fleet documents.
	clusters []*revocationCluster
}

// revocationCluster is the cluster a change of the lists reaches: its nodes, its run store and,
// once fenced, the context that carries its token.
type revocationCluster struct {
	s     nodeSet
	store *engine.FileStore
	ctx   context.Context
}

// declarations are the materials declarations of the image the fleet documents give the node.
func (c *revocationCluster) declarations(name string) (*materials.Declarations, error) {
	ct, err := c.s.cluster.ImageContract(name)
	if err != nil {
		return nil, err
	}
	return ct.Declarations()
}

// openRevocation takes the run lock of the cluster of the fleet documents, waiting for a command
// that holds it and naming it, and reads the secrets file, for a change of the lists. The secrets
// file from standard input is refused: the change could not be written back, and so is a secrets
// file that holds another cluster too, whose nodes the change would leave behind. A name of a node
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
	r := &listChange{a: a, f: f.NodeFlags}
	defer func() {
		if err != nil {
			r.close()
		}
	}()
	var clusters []*cluster
	if docs != nil {
		fc, err := chooseCluster(docs, f.ClusterFlags, names)
		if err != nil {
			return nil, err
		}
		c := a.clusterOf(ctx, docs, fc)
		name := runsName(c)
		store, err := a.openRunsWait(ctx, f.NodeFlags, name, runsHolder(what), func(holder string) {
			fmt.Fprintf(a.stdout, "waiting for the run of %s (%s)\n", name, holder)
		})
		if err != nil {
			return nil, err
		}
		r.clusters = append(r.clusters, &revocationCluster{store: store})
		clusters = append(clusters, c)
	}
	if r.file, err = a.openSecretsPerWrite(ctx, f.Secrets, changeFlags{}); err != nil {
		return nil, err
	}
	r.cur = r.file.secrets
	for _, c := range clusters {
		if err := soleClusterOf(r.cur, c.name, what); err != nil {
			return nil, err
		}
	}
	if r.creds, err = secretCredentials(r.cur); err != nil {
		return nil, err
	}
	r.creds.secretsName = filepath.Base(r.file.path)
	for i, c := range clusters {
		addresses, err := f.addresses(c, "")
		if err != nil {
			return nil, err
		}
		r.clusters[i].s = nodeSet{cluster: c, creds: r.creds, addresses: addresses, release: a.releases}
	}
	return r, nil
}

// close releases the run locks.
func (r *listChange) close() {
	for _, c := range r.clusters {
		c.store.Close()
	}
	if r.file != nil {
		r.file.Close()
	}
}

// fence takes a token of the cluster over every node that answers, refusing a secrets file older
// than the nodes' trust before anything changes.
func (r *listChange) fence(ctx context.Context) error {
	for _, c := range r.clusters {
		names := c.s.names()
		cctx, taken, err := engine.Take(ctx, c.store, c.s, engine.TakeRequest{
			Cluster: c.s.cluster.name, Executor: r.a.executor, Read: names, Raise: names,
			TrustGeneration: r.cur.TrustGeneration, Secrets: r.creds.secretsName, Trust: c.s.catchUpTrust(),
		})
		if err != nil {
			return fmt.Errorf("cluster %s: %w", c.s.cluster.name, err)
		}
		r.a.setup(c.s, flavor.SecretsFlags{}).Report(taken, r.cur.TrustGeneration)
		c.ctx = cctx
	}
	return nil
}

// runPending runs the cluster's pending revocations first, dropping those that succeed from the
// secrets file.
func (r *listChange) runPending(ctx context.Context) {
	for _, c := range r.clusters {
		st := r.a.setup(c.s, flavor.SecretsFlags{})
		st.ClearPending = func(_ context.Context, names []string) error {
			return r.update(context.WithoutCancel(ctx), func(s *clustersecrets.Secrets) error {
				for _, name := range names {
					s.ClearPending(c.s.cluster.name, name)
				}
				return nil
			})
		}
		st.RunPending(c.ctx)
	}
}

// update writes change into the secrets file as it is then, and keeps what it wrote as the
// secrets the change leaves.
func (r *listChange) update(ctx context.Context, change func(s *clustersecrets.Secrets) error) error {
	s, err := r.a.updateSecretsFile(ctx, r.file, change)
	r.cur = s
	*r.creds.secrets = s
	return err
}

// lister is the cluster whose fleet documents list name; nil when none does.
func (r *listChange) lister(name string) *revocationCluster {
	for _, c := range r.clusters {
		if c.s.cluster.Fleet().Pool(name) != nil {
			return c
		}
	}
	return nil
}

// sayGeneration says how the trust generation moved.
func (r *listChange) sayGeneration(from uint64) {
	if to := r.cur.TrustGeneration; to != from {
		fmt.Fprintf(r.a.stdout, "trust generation %d → %d\n", from, to)
	}
}

// push gives every node of the cluster the new trust bundle, once the trust generation moved on
// from from, and says what it reached. Without fleet documents nothing is pushed: the nodes get the
// lists with their next delivery. A push that fails, and a node that refuses the bundle, fail the
// command once every node is asked.
func (r *listChange) push(from uint64) error {
	if r.cur.TrustGeneration == from {
		return nil
	}
	if len(r.clusters) == 0 {
		fmt.Fprintln(r.a.stdout, "no fleet documents name the nodes; they get the lists with their next delivery")
		return nil
	}
	var all runsetup.PushReport
	var errs []error
	for _, c := range r.clusters {
		rep, err := runsetup.PushTrust(c.ctx, c.s, r.cur, c.s.names())
		if err != nil {
			errs = append(errs, fmt.Errorf("cluster %s: %w", c.s.cluster.name, err))
			continue
		}
		all.Add(rep)
	}
	slices.Sort(all.Pushed)
	r.a.sayPushed(all)
	return errors.Join(append(errs, all.Refused())...)
}
