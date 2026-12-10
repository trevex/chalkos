package chalkctl

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/operation"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// flavorsGroup is the group of the root's help that lists the flavor commands.
const flavorsGroup = "flavors"

// warningsAnnotation holds, on the root, the warnings the flavor commands gave while chalkctl
// built them, which Execute prints.
const warningsAnnotation = "chalkctl.warnings"

// operationTimeout is how long an operation's hook steps are asked again after RETRY without
// --timeout.
const operationTimeout = 10 * time.Minute

// flavorCommands is a flavor as the cluster files' images, or the node --address names,
// describe it: its descriptor, by the cluster whose images carry it.
type flavorCommands struct {
	name     string
	bundles  map[string]*orchestration.Bundle
	clusters []string
	// primary is the cluster --cluster names, when its images carry the flavor.
	primary string
}

// bundle is the descriptor the commands are built from: that of the cluster --cluster names,
// else that of the first cluster, by name.
func (f *flavorCommands) bundle() *orchestration.Bundle {
	if b, ok := f.bundles[f.primary]; ok {
		return b
	}
	return f.bundles[f.clusters[0]]
}

// addFlavorCommands adds a command per flavor of the fleet's images (its name and aliases) with
// a subcommand per operation, also under run, and lists them in the root's help. Descriptors
// come from the cluster files' images: an image directory's own files, else the cache, which
// also holds those of images in registries. A registry is read only when the command line names
// no command chalkctl knows otherwise, and a node is dialled only then, with --address, when no
// image of the fleet describes the flavor the line names. A name of one of chalkctl's own
// commands is never a flavor's, and a name two flavors claim is dropped for both.
func (a *app) addFlavorCommands(root, run *cobra.Command) {
	if a.args == nil {
		return
	}
	scan := scanFlags(a.args)
	a.scanContext(&scan)
	// cobra adds help and completion as the command runs; they are chalkctl's own commands too.
	known := func(name string) bool {
		if name == "help" || name == "completion" {
			return true
		}
		c, _, err := root.Find([]string{name})
		return err == nil && c != root
	}
	// Help and completion read the cache alone; a line that names a flavor or run reads images.
	unknown := scan.word != "" && !strings.HasPrefix(scan.word, "__complete") && (!known(scan.word) || scan.word == "run")
	found, problems := a.fleetFlavors(scan, unknown && !scan.help)
	if a.fromNode != nil {
		found = append(found, a.fromNode)
	}
	for _, f := range found {
		f.primary = scan.cluster
	}
	claims := map[string][]string{}
	for _, f := range found {
		for _, n := range f.bundle().Descriptor.Commands.Names {
			if !slices.Contains(claims[n], f.name) {
				claims[n] = append(claims[n], f.name)
			}
		}
	}
	var warnings []string
	if unknown {
		// Without these, the line's flavor would be an unknown command and no more.
		warnings = append(warnings, problems...)
	}
	for _, n := range slices.Sorted(maps.Keys(claims)) {
		if len(claims[n]) > 1 && !known(n) {
			warnings = append(warnings, fmt.Sprintf("chalkctl: warning: the alias %s of flavors %s is ambiguous; use their names", n, strs.And(claims[n])))
		}
	}
	if len(warnings) > 0 {
		root.Annotations = map[string]string{warningsAnnotation: strings.Join(warnings, "\n")}
	}
	// A name of one of chalkctl's own commands is the flavor's under run alone.
	var listed []string
	for _, f := range found {
		var names, runNames []string
		for _, n := range f.bundle().Descriptor.Commands.Names {
			if len(claims[n]) != 1 || slices.Contains(runNames, n) {
				continue
			}
			runNames = append(runNames, n)
			if !known(n) {
				names = append(names, n)
			}
		}
		if len(runNames) > 0 {
			run.AddCommand(a.flavorCommand(f, runNames))
		}
		if len(names) == 0 {
			continue
		}
		listed = append(listed, f.name)
		cmd := a.flavorCommand(f, names)
		cmd.GroupID = flavorsGroup
		root.AddCommand(cmd)
	}
	if len(listed) > 0 {
		root.AddGroup(&cobra.Group{ID: flavorsGroup, Title: "Flavors (from the cluster's images):"})
	}
	if a.fromNode == nil && scan.address && unknown {
		// The node --address names may describe the flavor the line names.
		word := scan.word
		parent := root
		if word == "run" {
			word, parent = scan.second, run
		}
		if word != "" && !slices.Contains(listed, word) && claims[word] == nil {
			parent.AddCommand(a.nodeFlavorCommand(word))
		}
	}
	for _, parent := range []*cobra.Command{root, run} {
		unknownNamesFlavors(parent, listed)
	}
}

// unknownNamesFlavors makes the unknown command error of parent name the flavors chalkctl found.
func unknownNamesFlavors(parent *cobra.Command, flavors []string) {
	if len(flavors) == 0 {
		return
	}
	check := parent.Args
	parent.Args = func(cmd *cobra.Command, args []string) error {
		err := check(cmd, args)
		if err == nil {
			return nil
		}
		msg := strings.TrimPrefix(err.Error(), cli.ErrUsage.Error()+": ")
		head, rest, cut := strings.Cut(msg, "\n")
		if cut {
			rest = "\n" + rest
		}
		return cli.Usagef("%s (flavors of the cluster files: %s)%s", head, strings.Join(flavors, ", "), rest)
	}
}

// warnings are the warnings addFlavorCommands gave, which Execute prints.
func warnings(root *cobra.Command) []string {
	if w := root.Annotations[warningsAnnotation]; w != "" {
		return strings.Split(w, "\n")
	}
	return nil
}

// scanned is what chalkctl reads of its command line before it builds its commands: --file,
// the cluster, whether --address is given, and the first two words that are no flags.
type scanned struct {
	file, cluster, context string
	address, help          bool
	word, second           string
}

// scanFlags reads --file, --cluster, --context and --address from args, wherever they are, past
// every other flag.
func scanFlags(args []string) scanned {
	var s scanned
	var addresses []string
	fs := pflag.NewFlagSet("chalkctl", pflag.ContinueOnError)
	fs.ParseErrorsAllowlist.UnknownFlags = true
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.StringVarP(&s.file, "file", "f", "", "")
	fs.StringVarP(&s.cluster, "cluster", "c", "", "")
	fs.StringVar(&s.context, contextFlag, "", "")
	fs.StringArrayVar(&addresses, "address", nil, "")
	fs.BoolVarP(&s.help, "help", "h", false, "")
	_ = fs.Parse(args)
	s.address = len(addresses) > 0
	words := fs.Args()
	if len(words) > 0 {
		s.word = words[0]
	}
	if len(words) > 1 {
		s.second = words[1]
	}
	return s
}

// fleetFlavors are the flavors of the fleet's images that name commands, by flavor name, and the
// warnings of the cluster files and images it could not read. With registry, images in
// registries are read: those a tag names first, those a digest pins when the cache lacks them.
// SIGINT ends the reads.
func (a *app) fleetFlavors(scan scanned, registry bool) ([]*flavorCommands, []string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	docs, err := a.loadDocuments(ctx, flavor.ClusterFlags{File: scan.file})
	if err != nil {
		return nil, []string{"chalkctl: warning: the cluster files: " + err.Error()}
	}
	if docs == nil {
		return nil, nil
	}
	cache := a.descriptorCache()
	byName := map[string]*flavorCommands{}
	var problems []string
	for _, name := range docs.ClusterNames() {
		c, _ := docs.Cluster(name)
		for _, p := range c.Pools {
			// Load checked that the cluster defines its pools' images.
			img, _ := c.Image(p.Spec.ImageName)
			b, err := imageBundle(c, img.Source, cache, registry)
			if err != nil {
				problems = append(problems, fmt.Sprintf("chalkctl: warning: the image %s of cluster %s: %v", p.Spec.ImageName, c.Name(), err))
				continue
			}
			if b == nil || b.Descriptor == nil || b.Descriptor.Commands == nil || len(b.Descriptor.Commands.Names) == 0 {
				continue
			}
			f := byName[b.Descriptor.Flavor]
			if f == nil {
				f = &flavorCommands{name: b.Descriptor.Flavor, bundles: map[string]*orchestration.Bundle{}}
				byName[f.name] = f
			}
			if _, ok := f.bundles[c.Name()]; !ok {
				f.bundles[c.Name()] = b
				f.clusters = append(f.clusters, c.Name())
			}
		}
	}
	var out []*flavorCommands
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		f := byName[name]
		slices.Sort(f.clusters)
		out = append(out, f)
	}
	return out, problems
}

// noDescriptor is what the cache records of an image without a descriptor.
const noDescriptor = "none"

// imageBundle is the descriptor of the image src names, nil for an image without one: an image
// directory's own files, which the cache keeps, or for a directory that is gone the cache's. An
// image in a registry comes from the cache, which help and completion read alone; with registry,
// one a tag names is read from the registry first, falling back to the cache, and one a digest
// pins is read when the cache lacks it. An image a digest pins is never read again, also when it
// has no descriptor. The error is a read that failed with no cache to fall back to.
func imageBundle(c *fleet.Cluster, src fleet.ImageSource, cache descriptorCache, registry bool) (*orchestration.Bundle, error) {
	key := imageKey(src)
	cached := func() (*orchestration.Bundle, bool) {
		digest, ok := cache.image(key)
		if !ok {
			return nil, false
		}
		if digest == noDescriptor {
			return nil, true
		}
		return cache.get(digest)
	}
	pinned := strings.HasPrefix(key, "sha256-")
	var orch, hooks []byte
	switch {
	case src.Directory != "" && dirExists(src.Directory):
		var err error
		if orch, err = readOptional(filepath.Join(src.Directory, orchestration.File)); err != nil {
			return nil, err
		}
		if hooks, err = readOptional(filepath.Join(src.Directory, hook.TableFile)); err != nil {
			return nil, err
		}
	case src.OCI == "" || !registry || pinned:
		if b, ok := cached(); ok || src.OCI == "" || !registry {
			return b, nil
		}
		fallthrough
	default:
		art, err := c.Artifact(src.OCI)
		if err != nil {
			if b, ok := cached(); ok {
				return b, nil
			}
			return nil, err
		}
		orch, hooks = art.Contract.Orchestration, art.Contract.Hooks
	}
	b, err := orchestration.Load(orch, hooks)
	if err != nil {
		return nil, err
	}
	switch {
	case b == nil:
		_ = cache.putImage(key, noDescriptor)
	case cache.put(b.Digest, orch, hooks) == nil:
		_ = cache.putImage(key, b.Digest)
	}
	return b, nil
}

func dirExists(dir string) bool {
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}

// operationFlags are the flags every operation of a flavor takes, on its flavor's command.
type operationFlags struct {
	node      nodeFlags
	timeout   time.Duration
	overwrite bool
}

// flavorCommand is the command of the flavor f, of the names given, the first canonical: a group
// of its operations.
func (a *app) flavorCommand(f *flavorCommands, names []string) *cobra.Command {
	d := f.bundle().Descriptor
	ops := slices.Sorted(maps.Keys(d.Operations))
	short := strings.Join(ops, ", ")
	if len(names) > 1 {
		short += " (also " + strings.Join(names[1:], ", ") + ")"
	}
	cmd := cli.Group(&cobra.Command{
		Use:     names[0],
		Aliases: names[1:],
		Short:   short,
		Long: fill(fmt.Sprintf("Runs the operations of the %s flavor, which the descriptor of its images names. "+
			"Each operation's help says what it does and which credentials it needs.", f.name)),
	})
	var of operationFlags
	pf := cmd.PersistentFlags()
	of.node.RegisterClient(pf)
	of.node.RegisterRuns(pf)
	pf.DurationVar(&of.timeout, "timeout", operationTimeout, "how long the whole operation may run; a step whose hook answers RETRY is asked again until then")
	pf.BoolVar(&of.overwrite, "overwrite", false, "replace the files of the operation's outputs")
	for _, op := range ops {
		cmd.AddCommand(a.operationCommand(f, op, &of))
	}
	return cmd
}

// operationCommand is the command of the flavor's operation op: a flag per argument and per
// output, and the flavor's flags.
func (a *app) operationCommand(f *flavorCommands, op string, of *operationFlags) *cobra.Command {
	o := f.bundle().Descriptor.Operations[op]
	needsSecrets := len(o.DerivesFrom) > 0 || slices.ContainsFunc(o.Steps, func(s orchestration.OpStep) bool { return s.Engine == orchestration.EngineIssue })
	creds := operationCredentials(f.bundle(), o, needsSecrets)
	schemas, _ := orchestration.ArgSchemas(o)
	values := map[string]any{}
	outputs := map[string]*string{}
	var cmd *cobra.Command
	cmd = a.command(&cobra.Command{
		Use:         op,
		Short:       o.Help,
		Long:        paragraphs(o.Help, fill("The command needs "+needs(creds)+".")),
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: creds}.Annotations(),
	}, func(a *app, ctx context.Context, _ []string) error {
		// A flag not given is no argument: the operation takes its default from the descriptor of
		// the cluster it runs on.
		args := map[string]any{}
		for name, v := range values {
			if !cmd.Flags().Changed(orchestration.FlagName(name)) {
				continue
			}
			if d, ok := v.(*durationText); ok {
				if _, err := time.ParseDuration(string(*d)); err != nil {
					return cli.Usagef("--%s %q: %v", orchestration.FlagName(name), string(*d), err)
				}
			}
			args[name] = flagValue(v)
		}
		paths := map[string]string{}
		for name, p := range outputs {
			if *p != "" {
				paths[name] = *p
			}
		}
		return a.runOperation(ctx, f, op, of, args, paths, needsSecrets)
	})
	fs := cmd.Flags()
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		s := schemas[name]
		usage := s.Description
		if usage == "" {
			usage = "the operation's argument " + name
		}
		flag := orchestration.FlagName(name)
		switch s.Type {
		case "boolean":
			def, _ := s.Default.(bool)
			values[name] = fs.Bool(flag, def, usage)
		case "integer":
			def, _ := s.Default.(float64)
			values[name] = fs.Int64(flag, int64(def), usage)
		case "array":
			var def []string
			if list, ok := s.Default.([]any); ok {
				for _, v := range list {
					def = append(def, fmt.Sprint(v))
				}
			}
			values[name] = fs.StringSlice(flag, def, usage+" (comma-separated or repeated)")
		default:
			def, _ := s.Default.(string)
			if s.Format == "duration" {
				values[name] = (*durationText)(fs.String(flag, def, usage+", a duration such as 8h"))
			} else {
				values[name] = fs.String(flag, def, usage)
			}
		}
	}
	for _, s := range o.Steps {
		if out := s.Output; out != nil {
			def := "standard output"
			if out.File != nil {
				def = out.File.Default
			}
			outputs[out.Name] = fs.String(orchestration.FlagName(out.Name), "", fmt.Sprintf("file to write the %s to, - for standard output (default %s)", out.Name, def))
		}
	}
	return cmd
}

// operationCredentials are the credentials an operation needs: the secrets file when it issues
// from or reads the cluster's materials, else the highest role its hooks need, reader at least.
func operationCredentials(b *orchestration.Bundle, o orchestration.Operation, needsSecrets bool) flavor.Credentials {
	if needsSecrets {
		return flavor.SecretsFile
	}
	creds := flavor.Reader
	for _, s := range o.Steps {
		e, _, ok := b.Hooks.Hook(s.Hook)
		switch {
		case !ok:
		case e.Role == string(flavor.Admin):
			creds = flavor.Admin
		case e.Role == string(flavor.Operator) && creds == flavor.Reader:
			creds = flavor.Operator
		}
	}
	return creds
}

// durationText is a duration argument's flag value, checked by time.ParseDuration.
type durationText string

// flagValue is a flag's value as an argument's JSON value.
func flagValue(v any) any {
	switch v := v.(type) {
	case *bool:
		return *v
	case *int64:
		return *v
	case *[]string:
		out := []any{}
		for _, s := range *v {
			out = append(out, s)
		}
		return out
	case *durationText:
		return string(*v)
	case *string:
		return *v
	}
	return nil
}

// runOperation runs the operation op of the flavor f on the cluster the flags choose, of those
// whose images carry the flavor: with the secrets file when it issues from or reads the cluster's
// materials, else with a client file too. An operation that calls a write hook raises the
// cluster's fence first. A run of an operation with derivesFrom is recorded in the cluster's
// outputs record.
func (a *app) runOperation(ctx context.Context, f *flavorCommands, op string, of *operationFlags, args map[string]any, outputs map[string]string, needsSecrets bool) error {
	nf := of.node
	if _, err := a.loadDocuments(ctx, nf.ClusterFlags); err != nil {
		return err
	}
	if nf.Cluster == "" && len(f.clusters) > 1 {
		return cli.Usagef("the clusters %s carry the flavor %s; name one with --cluster or a context", strs.And(f.clusters), f.name)
	}
	if nf.Cluster == "" && f.clusters[0] != "" {
		nf.Cluster = f.clusters[0]
	}
	b, ok := f.bundles[nf.Cluster]
	if !ok && nf.Cluster != "" && f.clusters[0] != "" {
		return fmt.Errorf("the images of cluster %s carry no flavor %s (the clusters %s do)", nf.Cluster, f.name, strs.And(f.clusters))
	}
	if !ok {
		b = f.bundle()
	}
	if _, ok := b.Descriptor.Operations[op]; !ok {
		return fmt.Errorf("the images of cluster %s give the flavor %s no operation %s", nf.Cluster, f.name, op)
	}
	// A node never decides what chalkctl issues from or reads of the cluster's materials: such an
	// operation comes from the descriptor of an image the cluster files name.
	if needsSecrets && f == a.fromNode {
		return fmt.Errorf("the operation %s issues from or reads the cluster's materials, and %s's descriptor came from the node --address names; name its image in cluster files and pass --file", op, f.name)
	}
	// A bare --address reaches the only node of a cluster of one.
	one := ""
	if nf.Address.Bare() != "" {
		c, err := a.loadCluster(ctx, nf.ClusterFlags)
		if err != nil {
			return err
		}
		if names := c.NodeNames(); len(names) == 1 {
			one = names[0]
		}
	}
	s, err := a.reach(ctx, nf, one, !needsSecrets)
	if err != nil {
		return err
	}
	c := s.cluster
	documents := map[string][]config.Document{}
	names := c.NodeNames()
	if c.Partial() {
		names = slices.Sorted(maps.Keys(s.addresses))
	}
	for _, name := range names {
		documents[name] = nil
		if !c.Partial() {
			nc, err := c.Config(name)
			if err != nil {
				return err
			}
			documents[name] = nc.Documents
		}
	}
	files := operation.Files{Paths: outputs, Overwrite: of.overwrite, Out: a.stdout, Written: map[string]string{}}
	req := operation.Request{
		Bundle: b, Name: op, Args: args, Cluster: c.name, Documents: documents, Sink: files, Log: a.stderr,
		Dial: func(_ context.Context, name string) (*client.Conn, error) {
			t, err := s.target(name)
			if err != nil {
				return nil, err
			}
			return dialInstalled(t)
		},
	}
	if s.creds.secrets != nil {
		req.Secrets = *s.creds.secrets
	}
	var fz *fencing
	if slices.ContainsFunc(b.Descriptor.Operations[op].Steps, func(st orchestration.OpStep) bool { return st.Hook != "" && b.Writes(st.Hook) }) {
		if ctx, fz, err = a.oneOff(ctx, s, nf.NodeFlags, f.name+" "+op, names...); err != nil {
			return err
		}
		defer fz.Close()
	}
	ctx, cancel := context.WithTimeout(ctx, of.timeout)
	defer cancel()
	res, err := operation.Run(ctx, req)
	if err != nil {
		return err
	}
	return a.recordOutputs(ctx, nf.NodeFlags, c, f.name+"/"+op, b.Descriptor.Operations[op], args, files.Written, res, fz)
}

// recordOutputs records a run of an operation whose outputs derive from the cluster's materials
// in the cluster's outputs record, under its run lock, which it takes for the write alone: the
// files the run wrote, its arguments, the versions it read and when its certificate expires.
// Outputs it wrote to standard output are not recorded, as no file is left to refresh; it says so.
// fz is the run's fencing when it holds the run lock already; an operation with derivesFrom calls
// no hook that writes, so it holds none, but a descriptor not checked so may.
func (a *app) recordOutputs(ctx context.Context, f flavor.NodeFlags, c *cluster, name string, op orchestration.Operation, args map[string]any, written map[string]string, res *operation.Result, fz *fencing) error {
	if len(res.Materials) == 0 {
		return nil
	}
	for _, st := range op.Steps {
		if o := st.Output; o != nil && written[o.Name] == "" {
			fmt.Fprintf(a.stderr, "the %s went to standard output; chalkctl tracks outputs written to files alone\n", o.Name)
		}
	}
	if len(written) == 0 {
		return nil
	}
	put := func(rec *outputsRecord) (bool, error) {
		rec.put(outputEntry{Operation: name, Args: args, Files: written, Materials: res.Materials, Ran: time.Now().UTC(), Expires: res.Expires})
		return true, nil
	}
	var rec *outputsRecord
	var err error
	if fz != nil {
		if rec, err = readOutputs(fz.store.Dir(), runsName(c)); err == nil {
			put(rec)
			err = rec.save()
		}
	} else {
		rec, err = a.lockedOutputs(ctx, f, c, "run "+name, put)
	}
	if err != nil {
		return err
	}
	var issuers []string
	for _, v := range res.Materials {
		issuers = append(issuers, v.Name+", issued by "+v.Issuer)
	}
	fmt.Fprintf(a.stderr, "recorded in %s: derives from %s\n", rec.path, strings.Join(issuers, "; "))
	return nil
}

// nodeFlavorCommand is the command word, which chalkctl knows of no image of the fleet: it reads
// the contract of the node --address names and, if its descriptor names the flavor command,
// runs the command line again with it.
func (a *app) nodeFlavorCommand(word string) *cobra.Command {
	return a.command(&cobra.Command{
		Use:                word,
		Hidden:             true,
		DisableFlagParsing: true,
		Annotations:        flavor.Meta{Credentials: flavor.Reader}.Annotations(),
	}, func(ca *app, ctx context.Context, raw []string) error {
		var nf nodeFlags
		fs := pflag.NewFlagSet(word, pflag.ContinueOnError)
		fs.ParseErrorsAllowlist.UnknownFlags = true
		fs.SetOutput(io.Discard)
		nf.RegisterClient(fs)
		fs.BoolP("help", "h", false, "")
		_ = fs.Parse(raw)
		named, err := nf.Address.Resolve("")
		if err != nil || len(named) == 0 {
			return cli.Usagef("unknown command %q for \"chalkctl\"; name the node whose flavor it may be as --address NODE=ADDR", word)
		}
		node := slices.Sorted(maps.Keys(named))[0]
		// The command takes its flags apart from cobra, so its secret sources take --identity here,
		// and the context fills its cluster files and credentials here.
		sources := &secretSources{ctx: ctx, app: ca, identities: nf.Secrets.Identities}
		ctx = context.WithValue(ctx, secretSourcesKey{}, sources)
		if err := ca.applyContext(ctx, fs, scanFlags(a.args).context); err != nil {
			return err
		}
		t, err := ca.clientTarget(ctx, nf, node)
		if err != nil {
			return err
		}
		var ct sdk.Contract
		if err := callNode(t, func(conn *client.Conn) error {
			ct, err = sdk.NodeContract(ctx, conn, t.cluster.flavors, node)
			return err
		}); err != nil {
			return err
		}
		b, err := orchestration.Load(ct.Orchestration, ct.Hooks)
		if err != nil {
			return fmt.Errorf("the descriptor of %s: %w", node, err)
		}
		if b == nil || b.Descriptor == nil || b.Descriptor.Commands == nil || !slices.Contains(b.Descriptor.Commands.Names, word) {
			return cli.Usagef("unknown command %q for \"chalkctl\": neither the cluster's images nor %s name a flavor command %s", word, node, word)
		}
		_ = ca.descriptorCache().put(ct.DescriptorDigest, ct.Orchestration, ct.Hooks)
		// The command line runs again with the node's flavor, and with the secrets read so far,
		// as standard input is read once.
		again := *a
		again.fromNode = &flavorCommands{name: b.Descriptor.Flavor, bundles: map[string]*orchestration.Bundle{"": b}, clusters: []string{""}}
		again.sources = sources
		root := newCommand(&again)
		root.SetArgs(a.args)
		root.SetIn(ca.stdin)
		root.SetOut(ca.stdout)
		root.SetErr(ca.stderr)
		_, err = root.ExecuteContextC(ctx)
		return err
	})
}
