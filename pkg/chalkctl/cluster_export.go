package chalkctl

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/spf13/cobra"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/agefile"
	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/fleet/kube"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
	secretsourcekube "github.com/chalkos-dev/chalkos/pkg/sdk/secretsource/kube"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// The names of the chalkos controller that export reads and names in messages.
const (
	// annotationAbandonRun on a Cluster makes the controller give up its unfinished run.
	annotationAbandonRun = "fleet.chalkos.dev/abandon-run"
	// labelProvision on a Machine names the Provision that made it.
	labelProvision = "fleet.chalkos.dev/provision"
)

type clusterExportFlags struct {
	cluster, from, out string
	recipients         []string
	plaintext          bool
	timeout            time.Duration
}

func (a *app) clusterExportCommand() *cobra.Command {
	var f clusterExportFlags
	cmd := a.command(&cobra.Command{
		Use:         "export",
		Short:       "Bring a cluster back from the chalkos controller as cluster files",
		Long:        clusterExportLong,
		Example:     clusterExportExample,
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: flavor.NoCredentials}.Annotations(),
	}, func(a *app, ctx context.Context, _ []string) error { return a.clusterExport(ctx, f) })
	fs := cmd.Flags()
	fs.StringVarP(&f.cluster, "cluster", "c", "", "the Cluster to export (default the context's cluster)")
	fs.StringVar(&f.from, "from", "", "the namespace the controller runs the cluster in: kubernetes://<context>/<namespace>, or kubernetes:///<namespace> for the kubeconfig's current context")
	fs.StringVar(&f.out, "out", "", "new or empty directory to write the cluster files to")
	fs.StringArrayVar(&f.recipients, "recipient", nil, "age recipient to encrypt the secrets file and the values file to: an age public key, an SSH public key, or an age plugin recipient; may be repeated")
	fs.BoolVar(&f.plaintext, "plaintext", false, "write the secrets file and the values file unencrypted, for files protected by other means")
	fs.DurationVar(&f.timeout, "timeout", 5*time.Minute, "how long to wait for the cluster's run to end and for the controller to release it")
	_ = cmd.MarkFlagRequired("from")
	_ = cmd.MarkFlagRequired("out")
	return cmd
}

// clusterExport pauses the Cluster, waits until no job runs, releases it, and writes its cluster
// files, its secrets file and a run record under --out, once the files give every node the config
// version the controller wants. The objects stay, released; it prints the command that deletes
// them.
func (a *app) clusterExport(ctx context.Context, f clusterExportFlags) error {
	loc, err := kube.ParseLocation(f.from)
	if err != nil {
		return cli.Usagef("--from: %v", err)
	}
	name := f.cluster
	if name == "" {
		return cli.Usagef("name the cluster to export with -c/--cluster")
	}
	if (len(f.recipients) == 0) == !f.plaintext {
		return cli.Usagef("pass --recipient (one or more) or --plaintext")
	}
	recipients, err := a.ageRecipients(f.recipients)
	if err != nil {
		return cli.Usagef("--recipient: %v", err)
	}
	if err := emptyOut(f.out); err != nil {
		return err
	}
	kc, err := a.kubeClient(loc)
	if err != nil {
		return err
	}
	key := ctrlclient.ObjectKey{Namespace: loc.Namespace, Name: name}
	var c v1.Cluster
	if err := kc.Get(ctx, key, &c); err != nil {
		return fmt.Errorf("%s: %w", loc.Describe(), err)
	}
	if err := exportable(ctx, kc, loc, &c); err != nil {
		return err
	}
	if err := setPaused(ctx, kc, &c, true); err != nil {
		return err
	}
	if err := kube.Release(ctx, kc, key, a.poll(), f.timeout); err != nil {
		return fmt.Errorf("%w. The Cluster %s stays paused; to give it back to the controller, remove its annotation %s and unpause it", err, name, v1.AnnotationRelease)
	}
	if err := a.exportReleased(ctx, kc, f, recipients, loc, name); err != nil {
		return fmt.Errorf("%w. The Cluster %s stays paused and released; to give it back to the controller, remove its annotation %s and unpause it", err, name, v1.AnnotationRelease)
	}
	return nil
}

// exportReleased writes the files of the released Cluster name of loc, and says what it wrote.
func (a *app) exportReleased(ctx context.Context, kc ctrlclient.Client, f clusterExportFlags, recipients []age.Recipient, loc kube.Location, name string) error {
	objs, err := kube.List(ctx, kc, loc.Namespace, name)
	if err != nil {
		return err
	}
	last := "no run yet"
	if r := objs.Cluster.Status.Run; r != nil && r.ID != "" {
		last = fmt.Sprintf("last: %s %s, %s", r.Kind, r.ID, r.State)
	}
	fmt.Fprintf(a.stdout, "paused Cluster %s; no run is active (%s)\n", name, last)
	fmt.Fprintf(a.stdout, "released Cluster %s: the controller no longer reads its nodes or removes them\n", name)
	store, err := secretsourcekube.LoadStore(ctx, kc, &objs.Cluster)
	if err != nil {
		return err
	}
	x := export{flags: f, recipients: recipients, loc: loc, objs: objs, secrets: store.Secrets, valuesURI: "age://values.age", valuesFile: "values.age", secretsFile: name + ".age"}
	if f.plaintext {
		x.valuesURI, x.valuesFile, x.secretsFile = "file://values.json", "values.json", name+".json"
	}
	if x.files, err = objs.Files(x.secretsFile, x.valuesURI, secretsourcekube.New(ctx, kc, loc.Namespace)); err != nil {
		return err
	}
	if x.rec, err = exportRecord(objs.Cluster, loc); err != nil {
		return err
	}
	if err := a.writeExport(ctx, &x); err != nil {
		return err
	}
	a.sayExported(x, store.Name())
	return nil
}

// export is what chalkctl cluster export writes.
type export struct {
	flags                              clusterExportFlags
	recipients                         []age.Recipient
	loc                                kube.Location
	objs                               kube.Objects
	files                              kube.Export
	secrets                            clustersecrets.Secrets
	rec                                *engine.Record
	valuesURI, valuesFile, secretsFile string
}

// emptyOut refuses an --out that exists and is not an empty directory, or that does not exist
// and has no parent directory. writeExport removes an empty one and writes it anew.
func emptyOut(out string) error {
	entries, err := os.ReadDir(out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := atomicfile.CheckNew(out); err != nil {
			return fmt.Errorf("--out: %w", err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("--out %s: %w", out, err)
	case len(entries) > 0:
		return fmt.Errorf("--out %s is not empty; export writes a new directory", out)
	}
	return nil
}

// exportable refuses a Cluster with an unfinished run, an Operation that runs or waits to run, or
// a Machine a Provision made.
func exportable(ctx context.Context, kc ctrlclient.Client, loc kube.Location, c *v1.Cluster) error {
	if r := c.Status.Run; r != nil && r.ID != "" && r.State != string(engine.Succeeded) && r.State != string(engine.RolledBack) {
		return fmt.Errorf("Cluster %s has an unfinished run, %s %s (%s): let it end, or give it up with\n    %s annotate cluster %s %s=%s",
			c.Name, r.Kind, r.ID, r.State, kubectl(loc), c.Name, annotationAbandonRun, r.ID)
	}
	var ops v1.OperationList
	if err := kc.List(ctx, &ops, ctrlclient.InNamespace(c.Namespace)); err != nil {
		return fmt.Errorf("%s: %w", loc.Describe(), err)
	}
	for _, op := range ops.Items {
		if op.Spec.ClusterRef.Name != c.Name {
			continue
		}
		switch op.Status.Phase {
		case v1.OperationRunning:
			return fmt.Errorf("the Operation %s of cluster %s is running; let it end before the export", op.Name, c.Name)
		case "", v1.OperationPending:
			return fmt.Errorf("the Operation %s of cluster %s waits to run; let it run and end, or delete it, before the export", op.Name, c.Name)
		}
	}
	var ms v1.MachineList
	if err := kc.List(ctx, &ms, ctrlclient.InNamespace(c.Namespace)); err != nil {
		return fmt.Errorf("%s: %w", loc.Describe(), err)
	}
	for _, m := range ms.Items {
		if p := m.Labels[labelProvision]; p != "" && m.Spec.ClusterRef.Name == c.Name {
			return fmt.Errorf("chalkctl cluster export exports clusters without Provisions for now; Machine %s was made by the Provision %s", m.Name, p)
		}
	}
	return nil
}

// exportRecord is the run record export writes: the fence of the controller's last run, which
// the next chalkctl command takes a newer one than, and the handover back from loc.
func exportRecord(c v1.Cluster, loc kube.Location) (*engine.Record, error) {
	rec := &engine.Record{APIVersion: engine.APIVersion, Cluster: c.Name, Fence: engine.RecordFence{Cluster: c.Name},
		Handover: &engine.Handover{From: loc.String(), At: time.Now().UTC()}}
	if r := c.Status.Run; r != nil && r.Fence != "" {
		f, err := client.ParseFence(r.Fence)
		if err != nil {
			return nil, fmt.Errorf("Cluster %s: status.run: %w", c.Name, err)
		}
		rec.Fence = engine.RecordFence{Cluster: f.Cluster, Generation: f.Generation, Executor: r.Executor}
	}
	return rec, nil
}

// writeExport writes x into a new directory --out: chalkos.yaml, the values file, the secrets
// file and the run record. It checks the files first, in the directory before it is
// renamed to --out, so files that would change a node's config are never written there.
func (a *app) writeExport(ctx context.Context, x *export) error {
	cluster := x.objs.Cluster.Name
	if err := emptyOut(x.flags.out); err != nil {
		return err
	}
	// Empty, as emptyOut checked, or gone.
	if err := os.Remove(x.flags.out); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return atomicfile.NewDir(x.flags.out, func(dir string) error {
		if err := writeExportFile(filepath.Join(dir, fleet.DefaultFile), x.files.File, 0o644); err != nil {
			return err
		}
		if len(x.files.Values) > 0 {
			values, err := json.MarshalIndent(x.files.Values, "", "  ")
			if err != nil {
				return err
			}
			if !x.flags.plaintext {
				if values, err = agefile.Encrypt(values, x.recipients...); err != nil {
					return err
				}
			}
			if err := writeExportFile(filepath.Join(dir, x.valuesFile), values, 0o600); err != nil {
				return err
			}
		}
		secrets, err := a.encodeSecrets(x.secrets, x.flags.recipients, x.flags.plaintext)
		if err != nil {
			return err
		}
		if err := writeExportFile(filepath.Join(dir, x.secretsFile), secrets, 0o600); err != nil {
			return err
		}
		docs, fc, err := a.loadExport(ctx, dir, x)
		if err != nil {
			return err
		}
		if err := a.checkExport(fc, x); err != nil {
			return fmt.Errorf("the files export wrote do not give the controller's config, a bug of chalkctl: %w", err)
		}
		a.raiseToNodes(ctx, docs, fc, x)
		store, err := engine.OpenFileStore(filepath.Join(dir, "runs"), cluster, runsHolder("cluster export"))
		if err != nil {
			return err
		}
		defer store.Close()
		_, err = store.Save(ctx, x.rec, "")
		return err
	})
}

func writeExportFile(p string, data []byte, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, perm)
}

// loadExport loads the cluster files written in dir as chalkctl reads them, and their cluster.
func (a *app) loadExport(ctx context.Context, dir string, x *export) (*fleet.Documents, *fleet.Cluster, error) {
	docs, err := fleet.Load(ctx, filepath.Join(dir, fleet.DefaultFile), fleet.Options{Filters: []fleet.Filter{a.sdk.NodeDocuments}, Registry: a.registry})
	if err != nil {
		return nil, nil, err
	}
	fc, err := docs.Cluster(x.objs.Cluster.Name)
	if err != nil {
		return nil, nil, err
	}
	return docs, fc, nil
}

// raiseToNodes raises the fence of x's record to the newest fence of the cluster its nodes hold,
// so the record matches the nodes after a command the controller did not run, such as a
// break-glass command with --take-over. Nodes that do not answer are left out. Without
// credentials to read the fences, as with an expired cluster CA, it warns and keeps the
// controller's fence.
func (a *app) raiseToNodes(ctx context.Context, docs *fleet.Documents, fc *fleet.Cluster, x *export) {
	creds, err := secretCredentials(x.secrets)
	if err != nil {
		fmt.Fprintf(a.stderr, "chalkctl: warning: the nodes' fences are not read: %v; the run record keeps the controller's fence %s, which may be older than a fence the nodes accepted\n", err, x.rec.Fence)
		return
	}
	s := nodeSet{cluster: a.clusterOf(ctx, docs, fc), creds: creds}
	o, ok := engine.NewestFence(ctx, s, fc.NodeNames(), x.rec.Fence.Cluster)
	if !ok || o.Fence.GetGeneration() <= x.rec.Fence.Generation {
		return
	}
	newer := engine.RecordFence{Cluster: o.Fence.GetCluster(), Generation: o.Fence.GetGeneration(), Executor: o.Fence.GetExecutor()}
	fmt.Fprintf(a.stdout, "%s accepted fence %s from %s after the controller's last fence %s; the run record takes it\n",
		o.Node, newer, cmp.Or(newer.Executor, "an unnamed executor"), x.rec.Fence)
	x.rec.Fence = newer
}

// checkExport checks that each node's config in the cluster files fc, the values from x.files,
// has the version its Machine's status says the controller wants. A node whose Machine says none
// is skipped, with a warning.
func (a *app) checkExport(fc *fleet.Cluster, x *export) error {
	desired := map[string]string{}
	for _, m := range x.objs.Machines {
		if m.Status.Config != nil {
			desired[m.Name] = m.Status.Config.Desired
		}
	}
	var differ []string
	for _, n := range fc.NodeNames() {
		want := desired[n]
		if want == "" {
			fmt.Fprintf(a.stderr, "chalkctl: warning: the Machine %s says no config version the controller wants; its config is not checked\n", n)
			continue
		}
		nc, err := fc.Node(n)
		if err != nil {
			return err
		}
		resolved, _, err := secretsource.Resolve(nc, x.files, false)
		if err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		e, err := config.Encode(resolved.Documents)
		if err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		if e.Version != want {
			differ = append(differ, fmt.Sprintf("%s gets %s, the controller wants %s", n, short(e.Version), short(want)))
		}
	}
	if len(differ) > 0 {
		return errors.New(strings.Join(differ, "; "))
	}
	return nil
}

// sayExported says what export wrote, and the command that deletes the objects it leaves.
func (a *app) sayExported(x export, store string) {
	o, out, cluster := x.objs, x.flags.out, x.objs.Cluster.Name
	if !x.flags.plaintext {
		a.sayRecipients(filepath.Join(out, x.secretsFile), x.flags.recipients)
	}
	w := a.table()
	parts := []string{"Cluster " + cluster}
	var standalone []v1.Machine
	for _, m := range o.Machines {
		if !kube.OwnedByPool(&m) {
			standalone = append(standalone, m)
		}
	}
	for _, p := range o.MachinePools {
		parts = append(parts, fmt.Sprintf("MachinePool %s (%s)", p.Name, strs.Count(len(p.Spec.Machines), "inline machine")))
	}
	if len(standalone) > 0 {
		parts = append(parts, strs.Count(len(standalone), "Machine")+" of its own")
	}
	configs := len(x.files.MachineConfigs)
	if len(o.Endpoints) > 0 {
		configs++
	}
	parts = append(parts, strs.Count(configs, "MachineConfig"))
	fmt.Fprintf(w, "wrote %s\t%s\n", filepath.Join(out, fleet.DefaultFile), strings.Join(parts, ", "))
	if n := countValues(x.files.Values); n > 0 {
		scheme, _, _ := strings.Cut(x.valuesURI, "://")
		fmt.Fprintf(w, "wrote %s\t%s of Secret documents, named as %s:// sources\n", filepath.Join(out, x.valuesFile), strs.Count(n, "value"), scheme)
	}
	fmt.Fprintf(w, "wrote %s\tthe secrets store, store version %d, trust generation %d\n", filepath.Join(out, x.secretsFile), x.secrets.StoreVersion, x.secrets.TrustGeneration)
	fmt.Fprintf(w, "wrote %s\tfence %s, handed over from %s\n", filepath.Join(out, "runs", cluster+".json"), x.rec.Fence, x.loc)
	_ = w.Flush()
	for _, n := range slices.Sorted(maps.Keys(o.Cluster.Spec.Images)) {
		fmt.Fprintf(a.stdout, "image %s: %s (the digest the controller pinned)\n", n, x.files.Images[n])
	}
	if x.flags.plaintext {
		plain := filepath.Join(out, x.secretsFile) + " holds"
		if len(x.files.Values) > 0 {
			plain = filepath.Join(out, x.secretsFile) + " and " + filepath.Join(out, x.valuesFile) + " hold"
		}
		fmt.Fprintf(a.stderr, "warning: %s the cluster's secrets unencrypted; protect them by other means, for example keep them out of version control with a .gitignore entry\n", plain)
	}
	words := []string{"cluster/" + cluster}
	for _, p := range o.MachinePools {
		words = append(words, "machinepool/"+p.Name)
	}
	for _, m := range standalone {
		words = append(words, "machine/"+m.Name)
	}
	for _, mc := range x.files.MachineConfigs {
		words = append(words, "machineconfig/"+mc)
	}
	for _, e := range o.Endpoints {
		// Fully qualified: endpoint/<name> is the core Endpoints of kubectl.
		words = append(words, "endpoints."+v1.GroupVersion.Group+"/"+e.Name)
	}
	for _, s := range append(x.files.Secrets, store) {
		words = append(words, "secret/"+s)
	}
	fmt.Fprintf(a.stdout, "the objects stay in %s, released. Delete them with:\n  %s delete %s\n", x.loc.Describe(), kubectl(x.loc), strings.Join(words, " "))
}

// countValues counts the values of a values file.
func countValues(v map[string]map[string]map[string]string) int {
	n := 0
	for _, docs := range v {
		for _, keys := range docs {
			n += len(keys)
		}
	}
	return n
}

// kubectl is the start of a kubectl command on the namespace of loc.
func kubectl(loc kube.Location) string {
	words := []string{"kubectl"}
	if loc.Context != "" {
		words = append(words, "--context", shellWord(loc.Context))
	}
	return strings.Join(append(words, "-n", loc.Namespace), " ")
}
