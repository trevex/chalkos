package chalkctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/fleet/kube"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	secretsourcekube "github.com/chalkos-dev/chalkos/pkg/sdk/secretsource/kube"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// undoTimeout bounds the release and the delete of a failed import, each.
const undoTimeout = 3 * time.Minute

type clusterImportFlags struct {
	node    flavor.NodeFlags
	to, out string
	timeout time.Duration
}

func (a *app) clusterImportCommand() *cobra.Command {
	var f clusterImportFlags
	cmd := a.command(&cobra.Command{
		Use:         "import",
		Short:       "Hand a cluster to the chalkos controller",
		Long:        clusterImportLong,
		Example:     clusterImportExample,
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, _ []string) error { return a.clusterImport(ctx, f) })
	fs := cmd.Flags()
	f.node.ClusterFlags.Register(fs)
	f.node.Secrets.Cluster = &f.node.ClusterFlags
	f.node.Secrets.Register(fs)
	f.node.RegisterRunsDir(fs)
	fs.StringVar(&f.to, "to", "", "the namespace the controller runs the cluster in: kubernetes://<context>/<namespace>, or kubernetes:///<namespace> for the kubeconfig's current context")
	fs.StringVar(&f.out, "out", "", "directory to write the objects to as YAML, creating nothing, instead of --to")
	fs.DurationVar(&f.timeout, "timeout", 10*time.Minute, "how long to wait for the controller to read every node")
	cmd.MarkFlagsMutuallyExclusive("to", "out")
	cmd.MarkFlagsOneRequired("to", "out")
	return cmd
}

// clusterImport creates the cluster's objects in the location, paused, waits until the controller
// read every node and found no drift, unpauses the Cluster and records the handover. On drift or
// timeout it releases and deletes what it created. With --out it writes the objects instead.
func (a *app) clusterImport(ctx context.Context, f clusterImportFlags) error {
	var loc kube.Location
	if f.out == "" {
		var err error
		if loc, err = kube.ParseLocation(f.to); err != nil {
			return cli.Usagef("--to: %v", err)
		}
	}
	if err := a.pickCluster(ctx, &f.node.ClusterFlags, nil); err != nil {
		return err
	}
	docs, err := a.loadDocuments(ctx, f.node.ClusterFlags)
	if err != nil {
		return err
	}
	if docs == nil {
		return errors.New("chalkctl cluster import reads the cluster from cluster files: name them with --file or a context, or run it beside chalkos.yaml")
	}
	fc, err := chooseCluster(docs, f.node.ClusterFlags, nil)
	if err != nil {
		return err
	}
	if err := directoryImages(fc); err != nil {
		return err
	}
	if f.out != "" {
		return a.writeImport(ctx, f, fc)
	}
	store, err := a.openRunStore(f.node, fc.Name(), runsHolder("cluster import"))
	if err != nil {
		return err
	}
	defer store.Close()
	rec, version, err := store.Load(ctx)
	if err != nil {
		return err
	}
	runsFile := filepath.Join(store.Dir(), fc.Name()+".json")
	switch {
	case handedOver(rec):
		return fmt.Errorf("%s: cluster %s moved to the chalkos controller at %s on %s; it is imported already",
			runsFile, fc.Name(), rec.Handover.To, handoverTime(rec.Handover))
	case rec.Unfinished():
		return fmt.Errorf("cluster %s has an unfinished run, %s %s (%s): finish it first with chalkctl %s -c %s --resume, or see it with %s",
			fc.Name(), rec.Kind, rec.ID, rec.State, kindCommands[rec.Kind], shellWord(fc.Name()), describeCommand(fc.Name(), f.node))
	}
	secrets, err := a.loadSecrets(ctx, f.node.Secrets)
	if err != nil {
		return err
	}
	im, err := kube.FromCluster(fc, loc.Namespace, resolverIn(ctx))
	if err != nil {
		return err
	}
	kc, err := a.kubeClient(loc)
	if err != nil {
		return err
	}
	if err := checkTarget(ctx, kc, loc, &im); err != nil {
		return err
	}
	a.sayRead(docs, fc, im, rec, runsFile)
	if err := a.createImport(ctx, kc, loc, &im, secrets); err != nil {
		return a.undoImport(ctx, kc, loc, im, err)
	}
	if err := a.waitImported(ctx, kc, loc, fc, secrets.TrustGeneration, f.timeout); err != nil {
		return a.undoImport(ctx, kc, loc, im, err)
	}
	if err := setPaused(ctx, kc, &im.Cluster, false); err != nil {
		return a.undoImport(ctx, kc, loc, im, err)
	}
	fmt.Fprintf(a.stdout, "no drift: unpaused Cluster %s\n", fc.Name())
	if rec == nil {
		rec = &engine.Record{APIVersion: engine.APIVersion, Cluster: fc.Name()}
	}
	rec.Handover = &engine.Handover{To: loc.String(), At: time.Now().UTC()}
	if _, err := store.Save(ctx, rec, version); err != nil {
		return fmt.Errorf("the controller at %s runs cluster %s now, but %s could not record it: %w. Pause the Cluster there before you run chalkctl on these files again", loc, fc.Name(), runsFile, err)
	}
	fmt.Fprintf(a.stdout, "handover: %s records that the controller at %s runs cluster %s;\n  chalkctl refuses to run it from these files\n", runsFile, loc, fc.Name())
	fmt.Fprintf(a.stdout, "the files are as they were. The secrets file stays a copy of the secrets at store version %d: the controller\n  rotates the cluster's secrets in the Secret %s from now on\n", secrets.StoreVersion, kube.StoreSecretName(fc.Name()))
	return a.sayOutputs(store.Dir(), fc.Name())
}

// directoryImages refuses an image of a directory, naming the commands that push it.
func directoryImages(fc *fleet.Cluster) error {
	for _, name := range slices.Sorted(maps.Keys(fc.Spec.Images)) {
		dir := fc.Spec.Images[name].Source.Directory
		if dir == "" {
			continue
		}
		rel := dir
		if r, err := filepath.Rel(filepath.Dir(fc.Path), dir); err == nil {
			rel = r
		}
		return fmt.Errorf("Cluster %s: the image %s names a directory, %s; the chalkos controller reads images from registries. Push it and name its oci reference in the files:\n    chalkbuild oci %s layouts/%s\n    chalkbuild push layouts/%s ghcr.io/<you>/%s:<tag>",
			fc.Name(), name, rel, rel, name, name, name)
	}
	return nil
}

// checkTarget refuses a namespace without the controller's kinds, and one that holds an object of
// the import's names already.
func checkTarget(ctx context.Context, kc ctrlclient.Client, loc kube.Location, im *kube.Import) error {
	gk := schema.GroupKind{Group: v1.GroupVersion.Group, Kind: fleet.KindCluster}
	if _, err := kc.RESTMapper().RESTMapping(gk, v1.GroupVersion.Version); apimeta.IsNoMatchError(err) {
		return fmt.Errorf("%s: the server has no kind Cluster of %s; install the chalkos controller first", loc.Describe(), v1.GroupVersion)
	} else if err != nil {
		return fmt.Errorf("%s: %w", loc.Describe(), err)
	}
	objs := append(im.Create(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: loc.Namespace, Name: kube.StoreSecretName(im.Cluster.Name)}})
	for _, pool := range im.MachinePools {
		for _, name := range slices.Sorted(maps.Keys(pool.Spec.Machines)) {
			objs = append(objs, &v1.Machine{ObjectMeta: metav1.ObjectMeta{Namespace: loc.Namespace, Name: name}})
		}
	}
	var held []string
	for _, o := range objs {
		probe := o.DeepCopyObject().(ctrlclient.Object)
		switch err := kc.Get(ctx, ctrlclient.ObjectKeyFromObject(o), probe); {
		case err == nil:
			held = append(held, kube.KindOf(o)+" "+o.GetName())
		case !apierrors.IsNotFound(err):
			return fmt.Errorf("%s: %w", loc.Describe(), err)
		}
	}
	switch {
	case slices.ContainsFunc(held, func(h string) bool { return strings.HasPrefix(h, "MachineConfig ") }):
		return fmt.Errorf("%s holds %s already; delete them, or import into another namespace. A MachineConfig that clusters of the files share is the first cluster's once it is imported: give the clusters their own MachineConfigs, or import them into namespaces of their own", loc.Describe(), strings.Join(held, ", "))
	case len(held) > 0:
		return fmt.Errorf("%s holds %s already; delete them, or import into another namespace", loc.Describe(), strings.Join(held, ", "))
	}
	return nil
}

// writeImport writes the objects of the import of fc into the directory --out, and creates
// nothing: <cluster>.yaml the Cluster, paused, its pools, Machines and MachineConfigs, and
// <cluster>-secrets.yaml, readable by its owner alone, the Secrets, the secrets store among them.
// It records no handover.
func (a *app) writeImport(ctx context.Context, f clusterImportFlags, fc *fleet.Cluster) error {
	secrets, err := a.loadSecrets(ctx, f.node.Secrets)
	if err != nil {
		return err
	}
	im, err := kube.FromCluster(fc, "", resolverIn(ctx))
	if err != nil {
		return err
	}
	store, err := secretsourcekube.ImportSecret(&im.Cluster, secrets)
	if err != nil {
		return err
	}
	var objects, plaintext []ctrlclient.Object
	for _, o := range im.Create() {
		if _, ok := o.(*corev1.Secret); ok {
			plaintext = append(plaintext, o)
		} else {
			objects = append(objects, o)
		}
	}
	plaintext = append([]ctrlclient.Object{store}, plaintext...)
	name := fc.Name()
	objectsFile, secretsFile := filepath.Join(f.out, name+".yaml"), filepath.Join(f.out, name+"-secrets.yaml")
	if err := os.MkdirAll(f.out, 0o755); err != nil {
		return err
	}
	if err := writeObjects(objectsFile, 0o644, "", objects); err != nil {
		return err
	}
	header := "# The Secrets of cluster " + name + " in plaintext, the secrets store with the cluster's CA keys among\n# them. Keep this file out of version control.\n"
	if err := writeObjects(secretsFile, 0o600, header, plaintext); err != nil {
		return err
	}
	w := a.table()
	fmt.Fprintf(w, "wrote %s\tCluster %s (paused), %s, %s of their own, %s\n", objectsFile, name,
		strs.Count(len(im.MachinePools), "MachinePool"), strs.Count(len(im.Machines), "Machine"), strs.Count(len(im.MachineConfigs), "MachineConfig"))
	fmt.Fprintf(w, "wrote %s\t%s, the secrets store %s among them\n", secretsFile, strs.Count(len(plaintext), "Secret"), store.Name)
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(a.stderr, "warning: %s holds the cluster's CA keys in plaintext; protect it, for example keep it out of version control\n", secretsFile)
	fmt.Fprintf(a.stdout, "no handover is recorded: chalkctl still runs cluster %s from these files. Unpause the Cluster only once it no longer does\n", name)
	return nil
}

// writeObjects writes the objects to a new file as YAML documents, after the header, each with
// its kind and without the fields the API server fills in.
func writeObjects(path string, perm os.FileMode, header string, objs []ctrlclient.Object) error {
	var values []any
	for _, o := range objs {
		gvk, err := apiutil.GVKForObject(o, kube.Scheme())
		if err != nil {
			return err
		}
		o.GetObjectKind().SetGroupVersionKind(gvk)
		raw, err := json.Marshal(o)
		if err != nil {
			return err
		}
		docs, err := config.Parse(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		obj := docs[0].Object
		if m, ok := obj["metadata"].(map[string]any); ok && m["creationTimestamp"] == nil {
			delete(m, "creationTimestamp")
		}
		if st, ok := obj["status"].(map[string]any); ok && len(st) == 0 {
			delete(obj, "status")
		}
		values = append(values, obj)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.WriteString(header); err != nil {
		return err
	}
	if err := config.DumpYAML(file, values...); err != nil {
		return err
	}
	return file.Close()
}

// sayRead says what import read of the cluster files and the run record.
func (a *app) sayRead(docs *fleet.Documents, fc *fleet.Cluster, im kube.Import, rec *engine.Record, runsFile string) {
	images := slices.Sorted(maps.Keys(fc.Spec.Images))
	fmt.Fprintf(a.stdout, "read cluster %s of %s: %s, %s, %s, image %s\n", fc.Name(), docs.Display(fc.Path),
		strs.Count(len(fc.Pools), "pool"), strs.Count(len(fc.NodeNames()), "machine"), strs.Count(len(im.MachineConfigs), "MachineConfig"), strings.Join(images, ", "))
	last := "no run yet"
	switch {
	case rec != nil && rec.ID != "":
		last = fmt.Sprintf("no unfinished run (last: %s %s, %s)", rec.Kind, rec.ID, rec.State)
	// An export writes the fence and the handover alone: the runs went on in the controller.
	case rec != nil && rec.Handover != nil && rec.Handover.From != "":
		last = fmt.Sprintf("no run since the cluster came back from %s (fence %s)", rec.Handover.From, rec.Fence)
	}
	fmt.Fprintf(a.stdout, "run record %s: %s\n", runsFile, last)
}

// sayOutputs names the outputs chalkctl tracks of the cluster, which the controller does not
// know.
func (a *app) sayOutputs(dir, cluster string) error {
	rec, err := readOutputs(dir, cluster)
	if err != nil || len(rec.Outputs) == 0 {
		return err
	}
	var ops []string
	for _, o := range rec.Outputs {
		if !slices.Contains(ops, o.Operation) {
			ops = append(ops, o.Operation)
		}
	}
	fmt.Fprintf(a.stdout, "%s tracks %s (%s); the controller does not know them: refresh them with chalkctl after a rotation, or run them as Operations\n",
		rec.path, strs.Count(len(rec.Outputs), "output"), strings.Join(ops, ", "))
	return nil
}

// createImport creates the secrets store and the import's objects, in order, and says what it
// created.
func (a *app) createImport(ctx context.Context, kc ctrlclient.Client, loc kube.Location, im *kube.Import, secrets clustersecrets.Secrets) error {
	if _, err := secretsourcekube.ImportStore(ctx, kc, &im.Cluster, secrets); err != nil {
		return err
	}
	for _, o := range im.Create() {
		if err := kc.Create(ctx, o); err != nil {
			return fmt.Errorf("create %s %s: %w", kube.KindOf(o), o.GetName(), err)
		}
	}
	fmt.Fprintf(a.stdout, "created in %s:\n", loc.Describe())
	w := a.table()
	fmt.Fprintf(w, "  Secret %s\tsecrets store, store version %d, trust generation %d\n", kube.StoreSecretName(im.Cluster.Name), secrets.StoreVersion, secrets.TrustGeneration)
	for _, s := range im.Secrets {
		what := strs.Count(len(s.Data), "value")
		if s.Type == corev1.SecretTypeTLS {
			what = "bootstrap client certificate and key"
		}
		fmt.Fprintf(w, "  Secret %s\t%s\n", s.Name, what)
	}
	var mcs []string
	for _, mc := range im.MachineConfigs {
		mcs = append(mcs, mc.Name)
	}
	fmt.Fprintf(w, "  MachineConfigs\t%s\n", strings.Join(mcs, ", "))
	fmt.Fprintf(w, "  Cluster %s (paused)\t%s, %s of their own\n", im.Cluster.Name, strs.Count(len(im.MachinePools), "MachinePool"), strs.Count(len(im.Machines), "Machine"))
	return w.Flush()
}

// waitImported polls the objects until the controller read every node and the store with no
// drift. It fails at once on drift, and after timeout with what it waits for.
func (a *app) waitImported(ctx context.Context, kc ctrlclient.Client, loc kube.Location, fc *fleet.Cluster, trust uint64, timeout time.Duration) error {
	fmt.Fprintf(a.stdout, "waiting for the controller to read the nodes (timeout %s)\n", durationWords(timeout))
	shown := map[string]string{}
	var (
		waiting []string
		drift   error
	)
	err := poll.Until(ctx, "", timeout, a.poll(), func(ctx context.Context) error {
		o, err := kube.List(ctx, kc, loc.Namespace, fc.Name())
		if err != nil {
			return err
		}
		var rows []kube.NodeRead
		rows, waiting = o.Imported(fc.NodeNames(), trust)
		for _, r := range rows {
			if line := importRow(r); shown[r.Name] != line {
				shown[r.Name] = line
				fmt.Fprintln(a.stdout, "  "+line)
			}
			if r.Drift != "" && drift == nil {
				drift = driftError(fc, r)
			}
		}
		if drift != nil {
			return poll.Permanent{Err: drift}
		}
		if len(waiting) > 0 {
			return errors.New(strings.Join(waiting, "; "))
		}
		return nil
	})
	switch {
	case err == nil, drift != nil, ctx.Err() != nil:
		return err
	}
	return timeoutError(fc, waiting, timeout, err)
}

// importRow is a node's line in the wait.
func importRow(r kube.NodeRead) string {
	if r.Image == "" && r.Config == "" {
		return r.Name + "  " + r.Waiting
	}
	image := "✓"
	if r.Image != r.DesiredImage {
		image = "≠ " + short(r.DesiredImage)
	}
	cfg := "= desired"
	if r.Config != r.DesiredConfig {
		cfg = "≠ desired " + short(r.DesiredConfig)
	}
	state := "UpToDate"
	switch {
	case r.Drift != "":
		state = r.Drift
	case r.Waiting != "":
		state = r.Waiting
	}
	return fmt.Sprintf("%s  name ✓  image %s %s  config %s %s  trust %d  %s", r.Name, short(r.Image), image, short(r.Config), cfg, r.Trust, state)
}

// short is a root hash or version as the wait shows it: a root hash's first 8 characters, an
// algorithm's digest's first 4 after the algorithm, as sha256:51aa…; "-" when empty.
func short(v string) string {
	n, prefix, rest := 8, "", v
	if algo, digest, ok := strings.Cut(v, ":"); ok {
		n, prefix, rest = 4, algo+":", digest
	}
	switch {
	case v == "":
		return "-"
	case len(rest) > n:
		return prefix + rest[:n] + "…"
	}
	return v
}

// durationWords is d as messages give it, without zero units at its end: "10m", "1h30m".
func durationWords(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// driftError says what the controller would do to the node r and how to set it right.
func driftError(fc *fleet.Cluster, r kube.NodeRead) error {
	switch r.Drift {
	case kube.DriftNewerTrust:
		return fmt.Errorf("%s holds trust generation %d, newer than the secrets file's: another copy of the secrets went on with a rotation or revocation. Import with that copy", r.Name, r.Trust)
	case kube.DriftImage:
		return fmt.Errorf("the controller would upgrade %s to %s: the files name another image than it runs.\n  Upgrade it with chalkctl upgrade -c %s, or name the image it runs, then import again", r.Name, short(r.DesiredImage), fc.Name())
	}
	return fmt.Errorf("the controller would deliver config to %s: the files differ from what it runs.\n  Deliver them with chalkctl config apply -c %s, or put them back, then import again", r.Name, fc.Name())
}

// timeoutError names the nodes the controller did not read within timeout and what pods need to
// reach them; without such a node, what the wait waited for, last.
func timeoutError(fc *fleet.Cluster, waiting []string, timeout time.Duration, last error) error {
	var unread []string
	for _, w := range waiting {
		if node, _, ok := strings.Cut(w, ": "); ok && fc.Pool(node) != nil {
			unread = append(unread, node)
		}
	}
	if len(unread) == 0 {
		return fmt.Errorf("the controller did not get the cluster ready within %s: %w", durationWords(timeout), last)
	}
	var at []string
	for _, n := range unread {
		at = append(at, fc.Pool(n).Spec.Machines[n].Address)
	}
	return fmt.Errorf("the controller did not read %s within %s. Pods of the namespace's cluster must reach chalkd at %s port 50000; check the nodes' firewalls and the routes from pods",
		strs.And(unread), durationWords(timeout), strs.And(at))
}

// undoImport releases and deletes what the import created, and returns cause with what it did.
func (a *app) undoImport(ctx context.Context, kc ctrlclient.Client, loc kube.Location, im kube.Import, cause error) error {
	// Bounds the two polls of undoTimeout each and the calls outside them, as Release's patch.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*undoTimeout)
	defer cancel()
	key := ctrlclient.ObjectKeyFromObject(&im.Cluster)
	err := kube.Release(ctx, kc, key, a.poll(), undoTimeout)
	if apierrors.IsNotFound(err) {
		// The Cluster was not created, so neither were its Machines.
		err = nil
	}
	if err == nil {
		err = kube.DeleteImported(ctx, kc, im, a.poll(), undoTimeout)
	}
	if err != nil {
		return fmt.Errorf("%w\nthe cleanup failed: %v.\n  The Cluster %s stays paused; once its Machines hold no finalizer, delete what the import created:\n    %s",
			cause, err, im.Cluster.Name, deleteCommand(loc, im))
	}
	return fmt.Errorf("%w\nreleased and deleted what the import created; the nodes, the files and the run record are as before", cause)
}

// deleteCommand is the kubectl command that deletes the objects of im and its secrets store.
func deleteCommand(loc kube.Location, im kube.Import) string {
	words := []string{kubectl(loc), "delete"}
	for _, o := range append(im.Create(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: kube.StoreSecretName(im.Cluster.Name)}}) {
		words = append(words, strings.ToLower(kube.KindOf(o))+"/"+o.GetName())
	}
	return strings.Join(words, " ")
}

// setPaused sets spec.paused of the Cluster.
func setPaused(ctx context.Context, kc ctrlclient.Client, c *v1.Cluster, paused bool) error {
	var now v1.Cluster
	if err := kc.Get(ctx, ctrlclient.ObjectKeyFromObject(c), &now); err != nil {
		return err
	}
	patch := ctrlclient.MergeFrom(now.DeepCopy())
	now.Spec.Paused = paused
	return kc.Patch(ctx, &now, patch)
}
