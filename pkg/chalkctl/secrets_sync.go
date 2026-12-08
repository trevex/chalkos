package chalkctl

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
)

// secretsChangeFlags are the flags of secrets sync and secrets prune: the fleet documents, the
// cluster, the secrets file and where its changes go.
type secretsChangeFlags struct {
	cluster flavor.ClusterFlags
	secrets flavor.SecretsFlags
	change  changeFlags
}

func (f *secretsChangeFlags) register(fs *pflag.FlagSet) {
	f.cluster.Register(fs)
	f.secrets.Register(fs)
	f.secrets.Cluster = &f.cluster
	f.change.register(fs)
}

// secretsCommand is the secrets group: sync and prune, which keep the secrets file in step with
// the images' declarations.
func (a *app) secretsCommand() *cobra.Command {
	secrets := cli.Group(&cobra.Command{Use: "secrets", Short: "Keep the secrets file in step with what the images declare", Long: secretsLong, Example: secretsExample})
	secrets.AddCommand(a.secretsSyncCommand(), a.secretsPruneCommand())
	return secrets
}

func (a *app) secretsSyncCommand() *cobra.Command {
	var f secretsChangeFlags
	cmd := a.command(&cobra.Command{
		Use:         "sync",
		Short:       "Add the fleet's clusters and the materials their images declare to the secrets file",
		Long:        secretsSyncLong,
		Example:     secretsSyncExample,
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, _ []string) error { return a.secretsSync(ctx, f) })
	f.register(cmd.Flags())
	return cmd
}

func (a *app) secretsPruneCommand() *cobra.Command {
	var f secretsChangeFlags
	cmd := a.command(&cobra.Command{
		Use:         "prune",
		Short:       "Remove the materials no image of their cluster declares any more",
		Long:        secretsPruneLong,
		Example:     secretsPruneExample,
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, _ []string) error { return a.secretsPrune(ctx, f) })
	f.register(cmd.Flags())
	return cmd
}

// secretsSync adds the clusters of the fleet documents the secrets file lacks, with their node CA,
// generates every material their images declare that it lacks, marks orphaned those no image of
// the cluster declares any more and names those whose generation parameters changed. It writes the
// file only when something changed.
func (a *app) secretsSync(ctx context.Context, f secretsChangeFlags) error {
	set, clusters, err := a.syncClusters(ctx, f.cluster)
	if err != nil {
		return err
	}
	var decls []clustersecrets.ClusterDeclarations
	var notes []string
	for _, fc := range clusters {
		cd, unread, err := deliver.ClusterDeclarations(set, fc, false)
		if err != nil {
			return err
		}
		decls = append(decls, cd)
		if unread != nil {
			notes = append(notes, syncNote(*unread))
		}
	}
	file, err := a.openSecrets(ctx, f.secrets, f.change)
	if err != nil {
		return err
	}
	defer file.Close()
	s := file.secrets
	changes, err := s.Sync(decls, time.Now())
	if err != nil {
		return err
	}
	return a.writeChanges(file, s, changes, notes)
}

// secretsPrune removes the orphaned materials of the cluster --cluster names, or of every cluster
// of the fleet documents. It reads what the clusters' images declare now, so a material declared
// again since the sync that marked it is kept, and refuses a cluster whose images it cannot read,
// that has no pool or that the secrets file holds with another flavor.
func (a *app) secretsPrune(ctx context.Context, f secretsChangeFlags) error {
	set, clusters, err := a.syncClusters(ctx, f.cluster)
	if err != nil {
		return err
	}
	decls := map[string]*materials.Declarations{}
	for _, fc := range clusters {
		cd, unread, err := deliver.ClusterDeclarations(set, fc, false)
		if err != nil {
			return err
		}
		if unread != nil {
			return fmt.Errorf("%s; secrets prune reads what a cluster's images declare before it removes anything", syncNote(*unread))
		}
		if cd.Declarations == nil {
			return fmt.Errorf("Cluster %s: no MachinePool names an image of it, so nothing says what it declares; secrets prune reads what a cluster's images declare before it removes anything", fc.Name())
		}
		decls[fc.Name()] = cd.Declarations
	}
	file, err := a.openSecrets(ctx, f.secrets, f.change)
	if err != nil {
		return err
	}
	defer file.Close()
	s := file.secrets
	// The declarations of a cluster's images are another flavor's than its materials in the file.
	for _, fc := range clusters {
		if err := s.CheckFlavor(fc.Name(), fc.Spec.Flavor); err != nil {
			return err
		}
	}
	var changes []clustersecrets.Change
	for _, fc := range clusters {
		changes = append(changes, s.Prune(fc.Name(), decls[fc.Name()])...)
	}
	return a.writeChanges(file, s, changes, nil)
}

// syncClusters are the clusters secrets sync and prune work on: the one --cluster names, else
// every cluster of the fleet documents.
func (a *app) syncClusters(ctx context.Context, f flavor.ClusterFlags) (*fleet.Set, []*fleet.Cluster, error) {
	set, err := a.loadFleet(ctx, f)
	if err != nil {
		return nil, nil, err
	}
	if set == nil {
		return nil, nil, cli.Usagef("the secrets file holds the clusters of the fleet documents; pass --fleet")
	}
	if f.Cluster == "" {
		return set, set.Clusters, nil
	}
	c, err := set.Cluster(f.Cluster)
	if err != nil {
		return nil, nil, err
	}
	return set, []*fleet.Cluster{c}, nil
}

// writeChanges prints the changes and the notes and writes the secrets file when a change changed
// it, saying the store version it moved to; else it says that nothing changed.
func (a *app) writeChanges(file *secretsFile, s clustersecrets.Secrets, changes []clustersecrets.Change, notes []string) error {
	printChanges(a.stdout, changes)
	for _, n := range notes {
		fmt.Fprintln(a.stdout, n)
	}
	name := filepath.Base(file.out)
	if !clustersecrets.AnyChanged(changes) {
		fmt.Fprintf(a.stdout, "%s: nothing to change\n", name)
		return nil
	}
	before := file.secrets.StoreVersion
	if err := a.writeSecretsFile(file, s); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s: store version %d → %d\n", name, before, file.secrets.StoreVersion)
	if !file.inPlace() || file.publicOut == "" {
		fmt.Fprintln(a.stdout, file.written())
	}
	return nil
}

// printChanges writes a line for each change that names a material, in columns: cluster,
// material, its type or what it is generated from, and what happened, with the detail after it.
func printChanges(out io.Writer, changes []clustersecrets.Change) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, c := range changes {
		if c.Material == "" {
			continue
		}
		what := c.What
		if c.Detail != "" {
			what += ": " + c.Detail
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", c.Cluster, c.Material, c.Description, what)
	}
	w.Flush()
}

// syncNote is what chalkctl says of a cluster's image whose declarations were not read: to sync
// the cluster once it is built, or once its registry can be read.
func syncNote(u deliver.Unread) string {
	if u.Err != nil {
		return fmt.Sprintf("%s: the image %s cannot be read (%v); run chalkctl secrets sync --cluster %s once it can", u.Cluster, u.Image, u.Err, u.Cluster)
	}
	return fmt.Sprintf("%s: the image %s is not built yet; run chalkctl secrets sync --cluster %s once it is", u.Cluster, u.Image, u.Cluster)
}

// checkDeclared is the preflight of a command that delivers to the nodes of cluster c, as
// deliver.CheckDeclared, warning of each material whose generation parameters changed once per
// command. Without the secrets file, as with a client file, it checks nothing.
func (a *app) checkDeclared(c *cluster, s *clustersecrets.Secrets, image string, ct sdk.Contract) error {
	warnings, err := deliver.CheckDeclared(c.Cluster, s, image, ct)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		a.warnOnce(w)
	}
	return nil
}

// warnOnce prints a warning of the materials preflight once per command: the nodes of a wave
// deliver side by side, each with the preflight.
func (a *app) warnOnce(w string) {
	if a.declaredWarned.first(w) {
		fmt.Fprintf(a.stderr, "chalkctl: warning: %s\n", w)
	}
}

// Label names the image in the preflight's messages: by its name and root hash, or by its
// reference for an image a node pulls from a registry.
func (img *diskImage) Label() string {
	if img.Parts == nil {
		return deliver.ImageLabel(cmp.Or(img.source.GetOci().GetReference(), "the image"), img.header.GetRootHash())
	}
	return deliver.ImageLabel(img.Info.Name(), img.header.GetRootHash())
}
