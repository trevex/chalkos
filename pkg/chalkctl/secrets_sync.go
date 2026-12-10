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
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
)

// secretsChangeFlags are the flags of secrets sync and secrets prune: the cluster files, the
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
		Short:       "Add the materials the cluster's images declare to its secrets file",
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

// secretsSync generates every material the images of the cluster declare that its secrets file
// lacks, marks orphaned
// those no image of the cluster declares any more and names those whose generation parameters
// changed. It writes the file only when something changed.
func (a *app) secretsSync(ctx context.Context, f secretsChangeFlags) error {
	fc, err := a.syncCluster(ctx, f.cluster)
	if err != nil {
		return err
	}
	d, unread, err := deliver.ClusterDeclarations(fc, false)
	if err != nil {
		return err
	}
	var notes []string
	if unread != nil {
		notes = append(notes, syncNote(*unread))
	}
	file, err := a.openSecrets(ctx, f.secrets, f.change)
	if err != nil {
		return err
	}
	defer file.Close()
	s := file.secrets
	if err := s.CheckFlavor(fc.Spec.Flavor); err != nil {
		return err
	}
	changes, err := s.Sync(d, time.Now())
	if err != nil {
		return err
	}
	return a.writeChanges(file, s, changes, notes)
}

// secretsPrune removes the orphaned materials of the cluster. It reads what the cluster's images
// declare now, so a material declared again since the sync that marked it is kept, and refuses a
// cluster whose images it cannot read, that has no pool or that the secrets file holds with
// another flavor.
func (a *app) secretsPrune(ctx context.Context, f secretsChangeFlags) error {
	fc, err := a.syncCluster(ctx, f.cluster)
	if err != nil {
		return err
	}
	d, unread, err := deliver.ClusterDeclarations(fc, false)
	if err != nil {
		return err
	}
	if unread != nil {
		return fmt.Errorf("%s; secrets prune reads what a cluster's images declare before it removes anything", syncNote(*unread))
	}
	if d == nil {
		return fmt.Errorf("Cluster %s: no MachinePool names an image of it, so nothing says what it declares; secrets prune reads what a cluster's images declare before it removes anything", fc.Name())
	}
	file, err := a.openSecrets(ctx, f.secrets, f.change)
	if err != nil {
		return err
	}
	defer file.Close()
	s := file.secrets
	// The declarations of the cluster's images are another flavor's than its materials in the file.
	if err := s.CheckFlavor(fc.Spec.Flavor); err != nil {
		return err
	}
	return a.writeChanges(file, s, s.Prune(d), nil)
}

// syncCluster is the cluster secrets sync and prune work on, of the cluster files, as
// chooseCluster picks it.
func (a *app) syncCluster(ctx context.Context, f flavor.ClusterFlags) (*fleet.Cluster, error) {
	c, err := a.chosenCluster(ctx, f)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, cli.Usagef("the materials of a cluster are those its images declare; pass --file")
	}
	return c, nil
}

// writeChanges prints the changes and the notes and writes the secrets file when a change changed
// it, saying the store version it moved to; else it says that nothing changed.
func (a *app) writeChanges(file *secretsFile, s clustersecrets.Secrets, changes []clustersecrets.Change, notes []string) error {
	printChanges(a.stdout, s.Cluster, changes)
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
func printChanges(out io.Writer, cluster string, changes []clustersecrets.Change) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, c := range changes {
		if c.Material == "" {
			continue
		}
		what := c.What
		if c.Detail != "" {
			what += ": " + c.Detail
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", cluster, c.Material, c.Description, what)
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
// command. Without secrets it checks nothing; an upgrade with a client file reads them with
// materialsSecrets.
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

// materialsSecrets are the secrets the materials check of an upgrade to the images reads: those
// of the credentials when they are the secrets file. With a client file, chalkctl decrypts the
// secrets file it knows of the cluster, once: the secrets of the context whose client it
// authenticates with, else the file the Cluster's spec.secrets.file names. Only the secrets file
// lists the cluster's materials: the public secrets file holds the CAs alone, and a node only the
// materials shared with its role. It reads none when no image declares a material. Without a
// secrets file, or with one it cannot read, it warns that the check is skipped and returns nil.
func (a *app) materialsSecrets(ctx context.Context, sf flavor.SecretsFlags, creds *credentials, cluster string, images map[string]deliver.Image) *clustersecrets.Secrets {
	if creds.secrets != nil {
		return creds.secrets
	}
	declares := false
	for _, img := range images {
		if d, err := img.Contract().Declarations(); err != nil || d != nil && len(d.Materials) > 0 {
			declares = true
			break
		}
	}
	if !declares {
		return nil
	}
	path := a.clientContextSecrets
	if path == "" {
		path, _ = a.secretsPath(ctx, flavor.SecretsFlags{Cluster: sf.Cluster})
	}
	skipped := "the check that the images declare no material the secrets file lacks is skipped"
	if path == "" || path == "-" {
		a.warnOnce(fmt.Sprintf("cluster %s: no secrets file is known, so %s; name one in the context or the Cluster's spec.secrets.file, or pass --secrets", cluster, skipped))
		return nil
	}
	s, err := a.loadSecrets(ctx, flavor.SecretsFlags{Path: path, Identities: sf.Identities, Cluster: sf.Cluster})
	if err != nil {
		a.warnOnce(fmt.Sprintf("cluster %s: %s: %v", cluster, skipped, err))
		return nil
	}
	return &s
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
