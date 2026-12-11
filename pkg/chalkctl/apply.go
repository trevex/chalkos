package chalkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/bringup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

type applyConfigFlags struct {
	node         nodeFlags
	passwordFile string
	staged, diff bool
	// dryRun has the node check the config and print the delivery's plan in place of applying it.
	dryRun bool
	// materials delivers the nodes' materials, fresh leaves included, even when they hold them.
	materials bool
	// ignoreRevoked delivers to a node whose certificate its name's cutoff revokes.
	ignoreRevoked bool
	// ignoreReadiness makes failed runtime readiness checks warnings.
	ignoreReadiness bool
	// try is how long the config is on trial; zero applies it for good. noConfirm leaves the
	// trial open. ignoreUnits are the units the trial's health check leaves out.
	try         time.Duration
	noConfirm   bool
	ignoreUnits []string
	// until is how far a delivery takes the nodes: untilDeliver leaves the first node it delivers
	// to on trial.
	until applyStep
	// options are the flags of the flavors' engine options; run those of the run's orchestration.
	options optionFlags
	run     runFlags
	// resume continues the cluster's unfinished delivery; changed reports whether a flag was given.
	resume  bool
	changed func(string) bool
}

// unkept are the flags given that a run's record keeps no value of, which a resume cannot give
// again: the payload flags, whose values may be secrets, and the flags that relax a delivery's
// checks.
func (f applyConfigFlags) unkept() []string {
	var flags []string
	for name, given := range map[string]bool{"--materials": f.materials, "--ignore-unit": len(f.ignoreUnits) > 0, "--ignore-readiness": f.ignoreReadiness, "--ignore-revoked": f.ignoreRevoked} {
		if given {
			flags = append(flags, name)
		}
	}
	slices.Sort(flags)
	return flags
}

// applyConfigCommand returns config apply, or with short its short form, chalkctl apply. Each call
// builds a command of its own with its own flags, so both can be in the tree.
func (a *app) applyConfigCommand(short bool) *cobra.Command {
	f := applyConfigFlags{node: nodeFlags{needs: "config apply"}, until: untilConfirm}
	cmd := &cobra.Command{
		Use:         "apply [<node>...]",
		Short:       "Deliver nodes' config from the cluster files",
		Long:        applyConfigLong,
		Example:     applyConfigExample,
		Args:        cobra.ArbitraryArgs,
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}
	if short {
		f.node.needs = "apply"
		cmd.Short = "Deliver nodes' config from the cluster files: short for config apply"
		cmd.Long = applyShortLong + "\n\n" + applyConfigLong
		cmd.Example = strings.ReplaceAll(applyConfigExample, "chalkctl config apply ", "chalkctl apply ")
	}
	cli.Details(cmd, applyConfigDetails)
	a.command(cmd, func(a *app, ctx context.Context, pos []string) error { return a.applyConfig(ctx, f, pos) })
	fs := cmd.Flags()
	f.node.Register(fs)
	f.node.RegisterRuns(fs)
	fs.Lookup("address").Usage = nodeAddressesUsage
	registerPasswordFile(fs, &f.passwordFile)
	fs.BoolVar(&f.materials, "materials", false, "deliver the nodes' materials, fresh leaves included, even when they hold them and their config is unchanged")
	fs.BoolVar(&f.ignoreRevoked, "ignore-revoked", false, "deliver to a node whose certificate its name's cutoff revokes; it stays revoked")
	fs.BoolVar(&f.ignoreReadiness, "ignore-readiness", false, "make failed runtime readiness checks of a delivery to the running image warnings, and let their effects continue")
	fs.BoolVar(&f.staged, "staged", false, "deliver the config to the image staged in the inactive slot, which checks it after chalkctl checks it against the node's image in the cluster files; without one, the node holds it pending for the next upgrade; with --dry-run, the staged image checks it and nothing is kept; without one, --dry-run says what the node would hold pending")
	fs.BoolVar(&f.diff, "diff", false, "print the diff against the node's config and change nothing; the node checks nothing")
	fs.BoolVar(&f.dryRun, "dry-run", false, "have the node check the config as for a delivery and print the diff and plan; changes nothing")
	fs.DurationVar(&f.try, "try", 0, "apply the config on trial for the duration, from 10s to 24h: the node rolls it back by itself unless chalkctl confirms it over a new connection once the node is healthy")
	fs.BoolVar(&f.noConfirm, "no-confirm", false, "with --try, leave the trial open for config confirm")
	fs.StringArrayVar(&f.ignoreUnits, "ignore-unit", nil, "with --try, leave the unit out of the health check the confirmation waits for, as the image's check leaves out the units it ignores")
	fs.Var(cli.Enum(&f.until, "step", untilDeliver, untilConfirm), "until", "how far the delivery goes: deliver delivers to the first node that does not run the config, on trial, and leaves the trial open for config confirm; confirm delivers to every node")
	f.options = a.registerOptions(fs, flavor.Options.ApplyOptions)
	f.run.register(fs)
	fs.BoolVar(&f.resume, "resume", false, "continue the cluster's unfinished delivery to the nodes with the inputs it recorded: their config versions, the flavor options, --until, --try, --no-confirm, --allow-disruption, --set, --allow-degraded and --max-pause")
	f.changed = fs.Changed
	// A trial delivers config alone to the running image and changes it; a dry run checks config
	// alone. applyConfig checks the flags that need another: --no-confirm and --ignore-unit.
	cmd.MarkFlagsMutuallyExclusive("dry-run", "diff")
	for _, other := range []string{"staged", "diff", "dry-run", "materials"} {
		cmd.MarkFlagsMutuallyExclusive("try", other)
	}
	cmd.MarkFlagsMutuallyExclusive("dry-run", "materials")
	return cmd
}

// errNoConfirmSeveral refuses --no-confirm for a delivery to several nodes.
var errNoConfirmSeveral = cli.Usagef("--no-confirm leaves one node's trial open; with several nodes, --until deliver does")

func (a *app) applyConfig(ctx context.Context, f applyConfigFlags, pos []string) error {
	if _, err := f.run.values(); err != nil {
		return err
	}
	// These deliver without a run, which alone follows a flavor's orchestration.
	if (f.staged || f.diff || f.dryRun) && f.run.given(f.changed) {
		return cli.Usagef("--set, --allow-disruption, --allow-degraded and --max-pause go with a run, not with --staged, --diff or --dry-run")
	}
	// A node named twice gets the config once, as upgrade upgrades it once.
	var names []string
	for _, name := range pos {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	pos = names
	if f.resume {
		return a.resumeDelivery(ctx, f, pos)
	}
	several := len(pos) > 1
	// The node checks the names of the units --ignore-unit leaves out.
	switch {
	case several && (f.staged || f.diff):
		return cli.Usagef("--staged and --diff take one node")
	case several && f.noConfirm:
		return errNoConfirmSeveral
	case f.until == untilDeliver && (f.dryRun || f.staged || f.diff || f.noConfirm):
		return cli.Usagef("--until deliver delivers the config on trial; it goes without --dry-run, --staged, --diff and --no-confirm")
	case f.noConfirm && f.try == 0:
		return cli.Usagef("--no-confirm goes with --try")
	case len(f.ignoreUnits) > 0 && f.try == 0:
		return cli.Usagef("--ignore-unit goes with --try")
	case f.try != 0 && (f.try < minTrial || f.try > maxTrial):
		return cli.Usagef("--try takes from %v to %v, not %v", minTrial, maxTrial, f.try)
	case f.materials && f.staged:
		return cli.Usagef("--materials and --staged: staged config carries no materials")
	case f.ignoreReadiness && (f.staged || f.diff || f.materials):
		return cli.Usagef("--ignore-readiness goes with config for the running image, not with --staged, --diff or --materials")
	}
	if len(pos) == 0 {
		switch {
		case f.staged:
			return cli.Usagef("--staged names the node to stage the config on")
		case f.diff:
			return cli.Usagef("--diff names the node to compare the config with")
		}
	}
	switch {
	case f.dryRun:
		return a.dryRunConfig(ctx, f, pos)
	case f.staged || f.diff:
		t, err := a.target(ctx, f.node, pos[0])
		if err != nil {
			return err
		}
		if err := deliver.RetiredListed(t.cluster.Cluster, t.secrets); err != nil {
			return err
		}
		// --diff sends nothing, so it takes no token.
		if f.staged && !f.diff {
			var fz *fencing
			if ctx, fz, err = a.oneOff(ctx, t.nodes, f.node.NodeFlags, "config apply --staged", t.name); err != nil {
				return err
			}
			defer fz.Close()
		}
		return a.deliverConfig(ctx, f, t)
	}
	if err := a.pickCluster(ctx, &f.node.ClusterFlags, pos); err != nil {
		return err
	}
	if f.noConfirm && len(pos) == 0 {
		// The run takes every unlocked node of the cluster, which may be several.
		n, err := a.unlockedNodes(ctx, f.node.ClusterFlags)
		if err != nil {
			return err
		}
		if n > 1 {
			return errNoConfirmSeveral
		}
	}
	nodes := pos
	c, err := a.nodeCluster(ctx, f.node, nodes...)
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		if err := c.RequireNodes("config apply without a node"); err != nil {
			return err
		}
		if nodes = a.unlocked(c, "apply its config"); len(nodes) == 0 {
			return nil
		}
	}
	if trial := c.rolloutTrial(nodes); trial != 0 && !f.changed("try") && !f.materials {
		if trial < minTrial || trial > maxTrial {
			return fmt.Errorf("the rollout's trial of %s is %v; --try takes from %v to %v", strings.Join(nodes, ", "), trial, minTrial, maxTrial)
		}
		f.try = trial
	}
	return a.deliverToNodes(ctx, f, nodes)
}

// applyStep is how far config apply takes the nodes, as --until names it.
type applyStep string

const (
	// untilDeliver delivers the config to the first node that does not run it, on trial, and leaves
	// the trial open for config confirm.
	untilDeliver applyStep = "deliver"
	// untilConfirm delivers the config to every node and confirms each trial.
	untilConfirm applyStep = "confirm"
)

// deliverToNodes delivers the cluster files' config to the nodes named, node by node, on the
// engine, stopping at the first failure. When the config changes what a flavor's constraint bounds,
// such as the Kubernetes API server's version, the constraint checks what the cluster's nodes run,
// and the coordinators go first, one at a time, each held and on trial until it serves. Nodes that
// run the config already are left alone, so a rerun continues. The plan reads the nodes under the
// run lock.
func (a *app) deliverToNodes(ctx context.Context, f applyConfigFlags, names []string) error {
	s, err := a.reach(ctx, f.node, soleNode(names), false)
	if err != nil {
		return err
	}
	// An unknown name stops the delivery before the plan reads any node.
	for _, name := range names {
		if err := s.cluster.Node(name); err != nil {
			return err
		}
	}
	store, err := a.openRun(s, f.node.NodeFlags, "config apply")
	if err != nil {
		return err
	}
	defer store.Close()
	if err := a.bringUp(ctx, f, s, store); err != nil {
		return err
	}
	return a.deliverRun(ctx, f, names, s, store, nil, f.options.get())
}

// bringUp bootstraps and joins the cluster s reaches, as bringup.Cluster does, under a fence of
// the run lock store holds: a cluster whose descriptor declares no bootstrap takes none. The
// bootstrap is recorded in the secrets file --secrets names, and the bring-up says its lines as
// the run setup's output does, on standard output.
func (a *app) bringUp(ctx context.Context, f applyConfigFlags, s nodeSet, store *engine.FileStore) error {
	st := a.setup(s, f.node.Secrets)
	err := bringup.Cluster{
		Setup: st, Poll: a.poll(),
		Record: func(ctx context.Context, id string) error {
			sec, err := a.updateSecrets(context.WithoutCancel(ctx), f.node.Secrets, func(sec *clustersecrets.Secrets) error { return sec.SetInitialized(id, time.Now()) })
			if err == nil {
				*st.Secrets = sec
			}
			return err
		},
	}.Run(ctx, store)
	// A cluster whose images chalkctl cannot read is not brought up: the delivery that follows
	// reads each node's image and names what is wrong with it.
	if errors.Is(err, bringup.ErrNoBundle) {
		return nil
	}
	return err
}

// resumeDelivery continues the cluster's unfinished delivery to the nodes named, which must be the
// nodes it recorded, with the inputs it recorded, as config apply --resume.
func (a *app) resumeDelivery(ctx context.Context, f applyConfigFlags, names []string) error {
	s, err := a.reach(ctx, f.node, soleNode(names), false)
	if err != nil {
		return err
	}
	refused := []string{"until", "try", "no-confirm", "ignore-unit", "staged", "diff", "dry-run", "ignore-revoked", "ignore-readiness", "materials"}
	store, rec, err := a.resumable(s, f.node.NodeFlags, "config apply", []engine.Kind{engine.KindDeliver}, f.changed, slices.Concat(refused, runFlagNames, f.options.names)...)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := sameNodes(rec, "config apply", names); err != nil {
		return err
	}
	in := rec.Inputs
	f.until, f.noConfirm, f.try = applyStep(in.Until), in.NoConfirm, 0
	if in.Try != "" {
		if f.try, err = time.ParseDuration(in.Try); err != nil {
			return fmt.Errorf("run %s recorded --try %s: %w", rec.ID, in.Try, err)
		}
	}
	return a.deliverRun(ctx, f, names, s, store, rec, in.Options)
}

// deliverRun plans and runs the delivery to the nodes s reaches, with the run lock store holds and
// the flavors' options: a new run, or with resumed the continuation of that unfinished run.
func (a *app) deliverRun(ctx context.Context, f applyConfigFlags, names []string, s nodeSet, store *engine.FileStore, resumed *engine.Record, options engine.Options) error {
	out := &printer{w: a.stdout}
	front := a.deliveryFront(f, s, out)
	front.One = len(names) == 1 && resumed == nil
	e := a.engine(s, front, out)
	if r, ok := e.Renewer.(nodeRenewer); ok {
		r.ignoreRevoked = f.ignoreRevoked
		e.Renewer = r
	}
	req := engine.Request{
		Kind: engine.KindDeliver, Nodes: names, Named: names, All: s.names(), Until: engine.Until(f.until),
		Try: f.try, NoConfirm: f.noConfirm, Options: options, Command: commandLine(), Resume: resumed, Flags: f.unkept(),
	}
	if err := f.run.apply(&req, resumed); err != nil {
		return err
	}
	if f.materials {
		req.RefuseOrdered = errors.New("the config changes versions the cluster orders its nodes by, so the nodes that act for the others get it on trial, which --materials does not go with; deliver it without --materials, and any materials before it from cluster files that keep the versions the nodes run")
	}
	rec, err := e.Plan(ctx, req)
	if err != nil {
		return disruptive(err)
	}
	front.Options.Ordered, front.Options.Patches = e.Ordered(), e.Patches
	if ctx, err = a.startRun(ctx, e, rec, s, f.node.Secrets, store, "config apply", resumed != nil); err == nil {
		err = e.Run(ctx)
	}
	return a.runEnded(err, e, s, f.node.NodeFlags, "config apply "+strings.Join(names, " "))
}

// deliveryFront is config apply's front end of a delivery to the nodes s reaches, with the flags
// f, saying what it does through out.
func (a *app) deliveryFront(f applyConfigFlags, s nodeSet, out *printer) *deliver.Front {
	var secrets *clustersecrets.Secrets
	if s.creds != nil {
		secrets = s.creds.secrets
	}
	return &deliver.Front{
		Cluster: s.cluster.Cluster, Secrets: secrets,
		Options: deliver.Options{
			Staged: f.staged, Diff: f.diff, DryRun: f.dryRun, Materials: f.materials,
			IgnoreRevoked: f.ignoreRevoked, IgnoreReadiness: f.ignoreReadiness,
			Try: f.try, IgnoreUnits: f.ignoreUnits,
		},
		Output:   a.deliveryOutput(out),
		Fallback: a.fallbackGiver(s, f.passwordFile),
	}
}

// deliveryOutput is what the SDK's front ends say, as chalkctl prints it: progress through out,
// warnings on standard error, the materials preflight's warnings once per command.
func (a *app) deliveryOutput(out *printer) deliver.Output {
	return deliver.Output{
		Say: out.say,
		Warn: func(format string, args ...any) {
			fmt.Fprintf(a.stderr, "chalkctl: warning: "+format+"\n", args...)
		},
		WarnOnce: a.warnOnce,
		Diff: func(_ string, c deliver.Changes) {
			out.mu.Lock()
			defer out.mu.Unlock()
			c.Write(out.w)
		},
		Applied: func(name string, resp *nodev1.ApplyConfigResponse) {
			printApplied(a.stdout, resp.Changes, resp.RestartedUnits)
			a.warnDelivery(name, resp)
		},
	}
}

// dryRunConfig has each node of names check the cluster files' config as its delivery, in turn,
// and prints what each delivery would change; without names, every node a delivery without names
// takes. A refusing node does not stop the others, and only a node named alone fails with its own
// error. It changes nothing, so it takes neither the run
// lock nor a token, and the nodes do not fence it.
func (a *app) dryRunConfig(ctx context.Context, f applyConfigFlags, names []string) error {
	s, err := a.reach(ctx, f.node, soleNode(names), false)
	if err != nil {
		return err
	}
	named := len(names) == 1
	if len(names) == 0 {
		if err := s.cluster.RequireNodes("config apply --dry-run without a node"); err != nil {
			return err
		}
		if names = a.unlocked(s.cluster, "check its config"); len(names) == 0 {
			return nil
		}
	}
	var refused, failed []string
	for _, name := range names {
		t, err := s.target(name)
		if err == nil {
			err = a.deliverConfig(ctx, f, t)
		}
		switch {
		case err != nil && named:
			return err
		case err != nil:
			fmt.Fprintf(a.stderr, "chalkctl: %s\n", flavor.Named(name, err))
			if refusesConfig(err) {
				refused = append(refused, name)
			} else {
				failed = append(failed, name)
			}
		}
	}
	var msgs []string
	if len(refused) > 0 {
		msgs = append(msgs, fmt.Sprintf("the config of %s is refused: %s", strs.Count(len(refused), "node"), strings.Join(refused, ", ")))
	}
	if len(failed) > 0 {
		msgs = append(msgs, fmt.Sprintf("the dry run failed on %s: %s", strs.Count(len(failed), "node"), strings.Join(failed, ", ")))
	}
	if len(msgs) > 0 {
		return errors.New(strings.Join(msgs, "; "))
	}
	return nil
}

// refusesConfig reports whether err refuses a node's config, which a dry run counts apart from
// other failures, such as a node missing from the cluster files, unreachable or on trial.
func refusesConfig(err error) bool {
	for e, ok := errors.AsType[*flavor.NodeError](err); ok; e, ok = errors.AsType[*flavor.NodeError](e.Err) {
		if e.Refused {
			return true
		}
	}
	return false
}

// refusedByNode reports whether the node's answer to a dry run refuses the config, rather than
// failing for the node's own reasons, such as a running upgrade.
func refusedByNode(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition:
		return client.FromNode(err)
	}
	return false
}

// deliverConfig delivers the cluster files' config to the node t with --staged, or with --dry-run
// has the node check it and prints what the delivery would change; with --diff it prints the
// diff.
func (a *app) deliverConfig(ctx context.Context, f applyConfigFlags, t *target) (err error) {
	conn, err := dialInstalled(t)
	if err != nil {
		return err
	}
	defer conn.Close()
	p, err := a.deliveryFront(f, t.nodes, &printer{w: a.stdout}).Prepare(ctx, conn, t.name)
	if err != nil || p == nil {
		return err
	}
	resp, err := client.ApplyConfigWaiting(client.Unbounded(ctx), conn, p.Request, func(why string, _ time.Duration) {
		fmt.Fprintf(a.stdout, "%s: waiting: %s\n", t.name, why)
	})
	if err != nil {
		if f.dryRun && refusedByNode(err) {
			return &flavor.NodeError{Node: t.name, Err: err, Refused: true}
		}
		return flavor.Named(t.name, err)
	}
	// The node answers by what it found: an image staged in between takes the config as any
	// --staged delivery, and a pending config is named whatever chalkctl expected.
	if pending := resp.Pending; pending != nil && f.staged {
		if f.dryRun {
			fmt.Fprintf(a.stdout, "%s: no image is staged; config %s would be held pending, unchecked, for the next upgrade, which checks it against its image\n", t.name, pending.Version)
		} else {
			fmt.Fprintf(a.stdout, "%s holds config %s pending, unchecked; the next upgrade checks it against its image\n", t.name, pending.Version)
		}
		return nil
	}
	if f.dryRun {
		writePlan(a.stdout, t.name, resp, f.staged)
		a.warnDelivery(t.name, resp)
		return nil
	}
	printApplied(a.stdout, resp.Changes, resp.RestartedUnits)
	a.warnDelivery(t.name, resp)
	fmt.Fprintf(a.stdout, "%s boots config %s with its staged image\n", t.name, p.Delivery.Version)
	return nil
}

// writePlan prints a dry run's plan: the config versions, outputs, effects with their actions and
// causes, and storage changes, each "none" when empty. A plan for the staged image has no outputs
// or effects; one for the running image ends with the staged or pending config.
func writePlan(w io.Writer, name string, resp *nodev1.ApplyConfigResponse, staged bool) {
	p := resp.GetPlan()
	which := "config"
	if staged {
		which = "staged image's config"
	}
	fmt.Fprintf(w, "%s: %s %s → %s\n", name, which, cmp.Or(p.GetReplaces(), "none"), cmp.Or(p.GetVersion(), "none"))
	section := func(label string, lines []string) {
		if len(lines) == 0 {
			lines = []string{"none"}
		}
		for i, l := range lines {
			if i > 0 {
				label = ""
			}
			fmt.Fprintf(w, "  %-10s%s\n", label, l)
		}
	}
	if !staged {
		var outputs []string
		if len(p.GetOutputs()) > 0 {
			outputs = []string{strings.Join(p.GetOutputs(), ", ")}
		}
		section("outputs:", outputs)
		var effects []string
		for _, e := range p.GetEffects() {
			effects = append(effects, fmt.Sprintf("%s: %s (%s)", e.Name, strings.Join(e.Actions, ", "), strings.Join(e.FiredBy, ", ")))
		}
		section("effects:", effects)
	}
	var storage []string
	for _, c := range resp.GetChanges() {
		storage = append(storage, fmt.Sprintf("volume %s: %s", c.Volume, c.Reason))
	}
	section("storage:", storage)
	if s := resp.GetStaged(); s != nil {
		fmt.Fprintf(w, "%s: staged image's config %s → %s\n", name, cmp.Or(s.GetReplaces(), "none"), s.GetVersion())
	}
	if p := resp.GetPending(); p != nil {
		fmt.Fprintf(w, "%s: pending config → %s, unchecked; the next upgrade checks it against its image\n", name, p.GetVersion())
	}
}

type rollbackConfigFlags struct {
	// node needs no cluster files: the node keeps the config it rolls back to.
	node nodeFlags
	diff bool
}

func (a *app) rollbackConfigCommand() *cobra.Command {
	var f rollbackConfigFlags
	cmd := a.command(&cobra.Command{
		Use:         "rollback <node>",
		Short:       "Deliver a node's previous config again",
		Long:        rollbackConfigLong,
		Example:     rollbackConfigExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.rollbackConfig(ctx, f, pos[0]) })
	f.node.Register(cmd.Flags())
	f.node.RegisterRuns(cmd.Flags())
	cmd.Flags().BoolVar(&f.diff, "diff", false, "print what the rollback changes in the node's config, document by document and field by field, and change nothing")
	return cmd
}

// rollbackConfig delivers the node's previous config again, as the node keeps it, and prints what
// it changes in the node's config; with --diff it prints the whole diff and changes nothing.
func (a *app) rollbackConfig(ctx context.Context, f rollbackConfigFlags, name string) error {
	t, err := a.target(ctx, f.node, name)
	if err != nil {
		return err
	}
	conn, err := dialInstalled(t)
	if err != nil {
		return err
	}
	defer conn.Close()
	st, err := conn.Status(ctx, &nodev1.StatusRequest{})
	if err != nil {
		return flavor.Named(t.name, err)
	}
	version, replaced := st.PreviousConfigVersion, st.ConfigVersion
	// During a trial, roll back to the config from before it; a node that runs it already, after
	// a failed rollback at the deadline, gets it again to finish that rollback, and the config on
	// trial stays its previous.
	tr := st.Trial
	if tr != nil {
		version = tr.PreviousVersion
		if replaced == version {
			replaced = tr.Version
		}
	}
	// An unreadable trial record names no earlier config: fall back to the previous config, which a
	// rollback at the deadline may have made the config on trial, so a second rollback undoes it;
	// without one, redeliver the running config, which removes the record.
	if e := st.TrialError; e != "" {
		if version != "" {
			fmt.Fprintf(a.stderr, "chalkctl: warning: %s: the record of a config's trial cannot be read: %s; the rollback delivers config %s, the node's previous config, which is the config on trial if a rollback at the trial's deadline replaced it already; if it is, a second config rollback undoes it\n", t.name, e, version)
		} else if version = st.ConfigVersion; version != "" {
			fmt.Fprintf(a.stderr, "chalkctl: warning: %s: the record of a config's trial cannot be read: %s; the node keeps no previous config, so the rollback delivers config %s, the config it runs, again\n", t.name, e, version)
		}
	}
	if version == "" {
		return fmt.Errorf("%s keeps no previous config of the image it runs; it keeps one once config apply replaced the config the image was installed or upgraded with", t.name)
	}
	running, err := slotConfig(ctx, conn, false)
	if err != nil {
		return flavor.Named(t.name, err)
	}
	previous := running
	if version != st.ConfigVersion {
		if previous, err = getConfig(ctx, conn, &nodev1.GetConfigRequest{Previous: true}); err != nil {
			return flavor.Named(t.name, err)
		}
	}
	changes := diffConfig(running, previous)
	fmt.Fprintf(a.stdout, "%s: %s\n", t.name, changes.summary())
	if f.diff {
		changes.writeRemoved(a.stdout, "in the running config, not in the previous one")
		return nil
	}
	ctx, fz, err := a.oneOff(ctx, t.nodes, f.node.NodeFlags, "config rollback", t.name)
	if err != nil {
		return err
	}
	defer fz.Close()
	resp, err := conn.RollbackConfig(client.Unbounded(ctx), &nodev1.RollbackConfigRequest{Version: version})
	if err != nil {
		return flavor.Named(t.name, err)
	}
	printApplied(a.stdout, resp.Changes, resp.RestartedUnits)
	a.warnDelivery(t.name, &nodev1.ApplyConfigResponse{Warnings: resp.Warnings})
	if version == replaced {
		fmt.Fprintf(a.stdout, "%s runs config %s, delivered again\n", t.name, version)
	} else {
		fmt.Fprintf(a.stdout, "%s runs config %s again; config %s is its previous one now\n", t.name, version, replaced)
	}
	if tr != nil {
		fmt.Fprintf(a.stdout, "%s: the trial of config %s ended\n", t.name, tr.Version)
		a.endTrial(ctx, fz, t.name, tr, false)
	}
	return nil
}

// printApplied prints the storage changes and the restarted units of a delivery.
func printApplied(w io.Writer, changes []*nodev1.StorageChange, units []string) {
	for _, c := range changes {
		fmt.Fprintf(w, "volume %s: %s\n", c.Volume, c.Reason)
	}
	for _, u := range units {
		fmt.Fprintf(w, "restarted %s\n", u)
	}
}

// warnDelivery prints delivery warnings, including effects whose rules or readiness checks failed.
func (a *app) warnDelivery(name string, resp *nodev1.ApplyConfigResponse) {
	for _, w := range resp.GetWarnings() {
		fmt.Fprintf(a.stderr, "chalkctl: warning: %s: %s\n", name, w)
	}
}

type resetVolumeFlags struct {
	node         nodeFlags
	passwordFile string
}

func (a *app) resetVolumeCommand() *cobra.Command {
	f := resetVolumeFlags{node: nodeFlags{needs: "storage reset"}}
	cmd := a.command(&cobra.Command{
		Use:         "reset <node> <volume>",
		Short:       "Wipe and recreate one volume",
		Long:        resetVolumeLong,
		Example:     resetVolumeExample,
		Args:        cli.ExactArgs(2),
		Annotations: flavor.Meta{Credentials: flavor.Admin, Confirms: resetVolumeConfirms}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.resetVolume(ctx, f, pos) })
	f.node.RegisterClient(cmd.Flags())
	f.node.RegisterRuns(cmd.Flags())
	registerPasswordFile(cmd.Flags(), &f.passwordFile)
	return cmd
}

func (a *app) resetVolume(ctx context.Context, f resetVolumeFlags, pos []string) error {
	t, err := a.clientTarget(ctx, f.node, pos[0])
	if err != nil {
		return err
	}
	// The contract and the delivery are read, and the reset confirmed, under the run lock.
	ctx, fz, err := a.oneOff(ctx, t.nodes, f.node.NodeFlags, "storage reset", t.name)
	if err != nil {
		return err
	}
	defer fz.Close()
	conn, err := dialInstalled(t)
	if err != nil {
		return err
	}
	defer conn.Close()
	c, err := sdk.NodeContract(ctx, conn, t.cluster.flavors, t.name)
	if err != nil {
		return err
	}
	d, _, err := t.cluster.Delivery(ctx, t.name, c)
	if err != nil {
		return err
	}
	if err := a.confirm(ctx, fmt.Sprintf("storage reset wipes the volume %s of %s at %s, and its data is lost", pos[1], t.name, t.addr), t.name); err != nil {
		return err
	}
	// Without a fallback the node is not asked for its volumes.
	var fallback string
	if d.Identity.Storage.Fallback != storage.FallbackNone {
		st, err := conn.Status(ctx, &nodev1.StatusRequest{})
		if err != nil {
			return fmt.Errorf("ask %s for its volumes: %w", t.name, err)
		}
		if fallback, err = a.fallbackOf(ctx, st, t, d.Identity.Storage, f.passwordFile, pos[1]); err != nil {
			return err
		}
	}
	if _, err := conn.ResetVolume(client.Unbounded(ctx), &nodev1.ResetVolumeRequest{Volume: pos[1], Config: d.Text, FallbackSecret: fallback}); err != nil {
		return flavor.Named(t.name, err)
	}
	fmt.Fprintf(a.stdout, "volume %s of %s was wiped and created again\n", pos[1], t.name)
	return nil
}

func (a *app) discardPendingCommand() *cobra.Command {
	// The node holds the config it drops, so no cluster files needs to give it.
	var n nodeFlags
	cmd := a.command(&cobra.Command{
		Use:         "discard <node>",
		Short:       "Drop the config a node holds pending for its next upgrade",
		Long:        discardPendingLong,
		Example:     discardPendingExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.discardPending(ctx, n, pos[0]) })
	n.Register(cmd.Flags())
	n.RegisterRuns(cmd.Flags())
	return cmd
}

// discardPending has the node drop the config it holds pending and says which it dropped.
func (a *app) discardPending(ctx context.Context, n nodeFlags, name string) error {
	t, err := a.target(ctx, n, name)
	if err != nil {
		return err
	}
	ctx, fz, err := a.oneOff(ctx, t.nodes, n.NodeFlags, "config discard", t.name)
	if err != nil {
		return err
	}
	defer fz.Close()
	conn, err := dialInstalled(t)
	if err != nil {
		return err
	}
	defer conn.Close()
	resp, err := conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Staged: true, DiscardPending: true})
	if err != nil {
		return flavor.Named(t.name, err)
	}
	if p := resp.Pending; p != nil {
		fmt.Fprintf(a.stdout, "%s dropped its pending config %s\n", t.name, p.Version)
		return nil
	}
	fmt.Fprintf(a.stdout, "%s holds no pending config\n", t.name)
	return nil
}
