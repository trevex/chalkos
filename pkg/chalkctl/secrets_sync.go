package chalkctl

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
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
		cd, note, err := clusterDeclarations(set, fc, false)
		if err != nil {
			return err
		}
		decls = append(decls, cd)
		if note != "" {
			notes = append(notes, note)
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
		cd, note, err := clusterDeclarations(set, fc, false)
		if err != nil {
			return err
		}
		if note != "" {
			return fmt.Errorf("%s; secrets prune reads what a cluster's images declare before it removes anything", note)
		}
		if cd.Declarations == nil {
			return fmt.Errorf("Cluster %s: no StaticMachinePool names an image of it, so nothing says what it declares; secrets prune reads what a cluster's images declare before it removes anything", fc.Name())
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

// clusterDeclarations are what the images of the cluster's pools declare, which every pool's image
// must declare alike. When an image is not built yet, or with lenient an image of a registry cannot
// be read, the declarations are not read, and note says to sync the cluster once it is; they are
// not read either for a cluster without pools.
func clusterDeclarations(set *fleet.Set, fc *fleet.Cluster, lenient bool) (cd clustersecrets.ClusterDeclarations, note string, err error) {
	cd = clustersecrets.ClusterDeclarations{Name: fc.Name(), Flavor: fc.Spec.Flavor}
	type declared struct {
		pool, image, digest string
		// canonical is the declarations decoded and encoded again, which compares them.
		canonical []byte
		d         *materials.Declarations
	}
	var seen []declared
	for _, p := range slices.SortedFunc(slices.Values(fc.Pools), func(a, b *fleet.Pool) int { return strings.Compare(a.Name, b.Name) }) {
		d, flavor, built, err := imageSecrets(set, p.Spec.ImageName)
		if err != nil && lenient {
			return cd, fmt.Sprintf("%s: the image %s cannot be read (%v); run chalkctl secrets sync --cluster %s once it can", fc.Name(), p.Spec.ImageName, err, fc.Name()), nil
		}
		if err != nil {
			return cd, "", fmt.Errorf("StaticMachinePool %s: the image %s: %w", p.Name, p.Spec.ImageName, err)
		}
		if !built {
			return cd, fmt.Sprintf("%s: the image %s is not built yet; run chalkctl secrets sync --cluster %s once it is", fc.Name(), p.Spec.ImageName, fc.Name()), nil
		}
		// The declarations are the flavor's of the cluster, as the image's metadata.json says.
		if flavor != fc.Spec.Flavor {
			return cd, "", fmt.Errorf("Cluster %s: the image %s of StaticMachinePool %s carries the flavor %s, not %s; every image of a cluster carries the cluster's flavor",
				fc.Name(), p.Spec.ImageName, p.Name, cmp.Or(flavor, "none"), cmp.Or(fc.Spec.Flavor, "none"))
		}
		if d == nil && flavor != "" {
			return cd, "", fmt.Errorf("Cluster %s: the image %s of StaticMachinePool %s carries no secrets.json, which every image of a flavor carries; build it with this version of chalkos",
				fc.Name(), p.Spec.ImageName, p.Name)
		}
		// Only an unflavored image without secrets.json declares nothing; a file that is there,
		// empty or not, is decoded.
		decoded := &materials.Declarations{APIVersion: materials.APIVersion, Flavor: fc.Spec.Flavor}
		if d != nil {
			if decoded, err = materials.Decode(d); err != nil {
				return cd, "", fmt.Errorf("Cluster %s: the image %s: %w", fc.Name(), p.Spec.ImageName, err)
			}
		}
		canonical, err := json.Marshal(decoded)
		if err != nil {
			return cd, "", err
		}
		sum := sha256.Sum256(d)
		seen = append(seen, declared{p.Name, p.Spec.ImageName, "sha256:" + hex.EncodeToString(sum[:])[:12], canonical, decoded})
	}
	if len(seen) == 0 {
		return cd, "", nil
	}
	if slices.ContainsFunc(seen, func(d declared) bool { return !bytes.Equal(d.canonical, seen[0].canonical) }) {
		var list []string
		for _, d := range seen {
			list = append(list, fmt.Sprintf("%s %s %s", d.pool, d.image, d.digest))
		}
		return cd, "", fmt.Errorf("Cluster %s: the images of its pools declare different materials: %s; every image of a cluster declares the same materials", fc.Name(), strings.Join(list, ", "))
	}
	cd.Declarations = seen[0].d
	return cd, "", nil
}

// imageSecrets reads the secrets.json of the fleet's image and the flavor its metadata.json names:
// from its directory, or from the contract of its OCI artifact. built is false for a directory that
// does not exist yet; an image without secrets.json has none.
func imageSecrets(set *fleet.Set, name string) (data []byte, flavor string, built bool, err error) {
	img, ok := set.Fleet.Spec.Images[name]
	if !ok {
		return nil, "", false, fmt.Errorf("the Fleet names no image %s", name)
	}
	if dir := img.Source.Directory; dir != "" {
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			return nil, "", false, nil
		}
		md, err := schema.ReadMetadata(dir)
		if err != nil {
			return nil, "", false, err
		}
		data, err := os.ReadFile(filepath.Join(dir, materials.File))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, md.Flavor, true, nil
		}
		return data, md.Flavor, err == nil, err
	}
	a, err := set.Artifact(img.Source.OCI)
	if err != nil {
		return nil, "", false, err
	}
	md, err := schema.ParseMetadata(a.Contract.Metadata)
	if err != nil {
		return nil, "", false, err
	}
	return a.Contract.Secrets, md.Flavor, true, nil
}

// checkDeclared is the preflight of a command that delivers to the nodes of cluster c: it refuses
// an image ct describes that declares materials the secrets lack, naming chalkctl secrets sync, and
// warns of each material whose generation parameters changed, once per image. image names the
// image in messages. Without the secrets file, as with a client file, it checks nothing.
func (a *app) checkDeclared(c *cluster, s *clustersecrets.Secrets, image string, ct sdk.Contract) error {
	if s == nil {
		return nil
	}
	d, err := ct.Declarations()
	if err != nil {
		return fmt.Errorf("the image %s: %w", image, err)
	}
	warnings, err := sdkmaterials.CheckDeclared(*s, secretsCluster(c, *s), image, d)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		// The nodes of a wave deliver side by side, each with this preflight.
		if a.declaredWarned.first(w) {
			fmt.Fprintf(a.stderr, "chalkctl: warning: %s\n", w)
		}
	}
	return nil
}

// label names the image in the preflight's messages: by its name and root hash, or by its
// reference for an image a node pulls from a registry.
func (img *diskImage) label() string {
	if img.Parts == nil {
		return imageLabel(cmp.Or(img.source.GetOci().GetReference(), "the image"), img.header.GetRootHash())
	}
	return imageLabel(img.Info.Name(), img.header.GetRootHash())
}

// imageLabel names an image in the preflight's messages: its name and the first 12 hex digits of
// its root hash, when it is known.
func imageLabel(name string, rootHash []byte) string {
	if len(rootHash) == 0 {
		return name
	}
	return fmt.Sprintf("%s@%s", name, statusview.ImageName(rootHash, "", ""))
}
