package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/operation"
	sdkrotation "github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

type rotateFlags struct {
	node              nodeFlags
	change            changeFlags
	resume, finishNow bool
	ignoreRevoked     bool
	timeout           time.Duration
}

func (a *app) rotateCommand() *cobra.Command {
	f := rotateFlags{node: nodeFlags{needs: "rotate"}}
	cmd := a.command(&cobra.Command{
		Use:         "rotate <target>",
		Short:       "Rotate a cluster's CA, its node issuer, or a material or group of materials of it",
		Long:        rotateLong,
		Example:     rotateExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.rotate(ctx, f, pos) })
	cmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		targets, _ := a.rotationTargets(cmd.Context(), f.node.ClusterFlags)
		return targets, cobra.ShellCompDirectiveNoFileComp
	}
	// A target that names its cluster gives the command its cluster before the secrets file is
	// chosen by it; $CHALKOSCLUSTER gives the cluster of a bare target alone. Without cluster
	// files, rotate says it needs them.
	cmd.PreRunE = func(_ *cobra.Command, args []string) error {
		cluster, _, ok := strings.Cut(args[0], "/")
		if !ok || f.node.Cluster != "" {
			return nil
		}
		if _, err := os.Stat(fleet.DefaultFile); f.node.Path() != "" || err == nil {
			f.node.Cluster = cluster
		}
		return nil
	}
	fs := cmd.Flags()
	f.node.Register(fs)
	f.node.RegisterRuns(fs)
	f.change.register(fs)
	address := fs.Lookup("address")
	address.Value, address.Usage = namedAddresses{&f.node.Address}, namedAddressesUsage
	fs.BoolVar(&f.resume, "resume", false, "continue the rotation the secrets file records")
	fs.BoolVar(&f.finishNow, "finish-now", false, "finish without waiting for the guards that allow it, as the cluster CA's old client certificates after a leak of its key; begins the rotation or continues the one the secrets file records")
	fs.BoolVar(&f.ignoreRevoked, "ignore-revoked", false, "rotate every node of the cluster, revoked and retired ones included")
	fs.DurationVar(&f.timeout, "timeout", 10*time.Minute, "how long to wait for each node to apply a phase")
	return cmd
}

// rotationTargets are the targets of the cluster files f names, as rotate takes them: each
// cluster's CA, its node issuer and the groups and materials of its images; those of the cluster
// --cluster or $CHALKOSCLUSTER names alone when one is named. A target that names its cluster picks it, so each cluster's are
// offered without --cluster.
func (a *app) rotationTargets(ctx context.Context, f flavor.ClusterFlags) ([]string, error) {
	var targets []string
	docs, err := a.loadDocuments(ctx, f)
	if err != nil || docs == nil {
		return targets, err
	}
	named, _ := clusterName(docs, f)
	for _, name := range docs.ClusterNames() {
		if named != "" && name != named {
			continue
		}
		fc, _ := docs.Cluster(name)
		targets = append(targets, fc.Name()+"/"+clustersecrets.TargetCA, fc.Name()+"/"+clustersecrets.TargetNodeIssuer)
		d, _, err := deliver.ClusterDeclarations(fc, true)
		if err != nil {
			continue
		}
		for _, name := range clustersecrets.Targets(d) {
			targets = append(targets, fc.Name()+"/"+name)
		}
	}
	return targets, nil
}

func (a *app) rotate(ctx context.Context, f rotateFlags, pos []string) error {
	sf, change := f.node.Secrets, f.change
	if f.timeout <= 0 {
		return cli.Usagef("--timeout must be positive")
	}
	docs, err := a.loadDocuments(ctx, f.node.ClusterFlags)
	if err != nil {
		return err
	}
	if docs == nil {
		return a.partialCluster().RequireNodes("rotate")
	}
	arg := pos[0]
	// A bare name takes the cluster --cluster or $CHALKOSCLUSTER names.
	if !strings.Contains(arg, "/") {
		named, err := clusterName(docs, f.node.ClusterFlags)
		if err != nil {
			return err
		}
		if named != "" {
			arg = named + "/" + arg
		}
	}
	t, err := clustersecrets.ParseTarget(arg, docs.ClusterNames())
	if err != nil {
		return cli.Usagef("%v", err)
	}
	if f.node.Cluster != "" && f.node.Cluster != t.Cluster {
		return cli.Usagef("%s names the cluster %s, but --cluster names %s", pos[0], t.Cluster, f.node.Cluster)
	}
	f.node.Cluster = t.Cluster
	r := &rotation{a: a, target: t, timeout: f.timeout, poll: a.poll(), ignoreRevoked: f.ignoreRevoked}
	c, err := a.nodeCluster(ctx, f.node)
	if err != nil {
		return err
	}
	addresses, err := f.node.addresses(c, "")
	if err != nil {
		return err
	}
	// Every node's config is read before any node is sent anything, so the nodes' calls, which
	// the driver makes side by side, only read the configs.
	for _, name := range c.NodeNames() {
		if _, err := c.Config(name); err != nil {
			return err
		}
	}
	p := &rotationPart{cluster: c, addresses: addresses}
	// A rotation of materials generates them from the declarations of the cluster's images,
	// as chalkctl reads them from the images the cluster files name.
	if !t.IsCA() && !t.IsNodeIssuer() {
		d, _, err := deliver.ClusterDeclarations(c.Fleet(), false)
		if err != nil {
			return err
		}
		p.declarations = d
		if p.bundle, err = c.Bundle(); err != nil {
			return err
		}
	}
	r.parts = append(r.parts, p)
	file, err := a.openSecretsPerWrite(ctx, sf, change)
	if err != nil {
		return err
	}
	defer file.Close()
	r.store = &fileStore{a: a, ctx: ctx, file: file, resume: "chalkctl rotate " + t.String() + " --resume"}
	if f.ignoreRevoked {
		fmt.Fprintln(a.stderr, "chalkctl: warning: --ignore-revoked: rotate skips no revoked or retired node, so one still in the cluster files "+
			"receives the new value and certificates of it like any other; remove them from the cluster files first")
	}
	// A new rotation of materials names a material or group the cluster's images declare, before
	// any node's fence is raised; one the secrets file records goes by the materials it names.
	if !f.resume && r.store.file.secrets.Rotation == nil && !t.IsCA() && !t.IsNodeIssuer() {
		if _, err := t.Materials(r.parts[0].declarations); err != nil {
			return err
		}
	}
	// The secrets file permits the request before any node's fence is raised. It is checked again
	// once the run lock is taken: another command's run may have moved the rotation on meanwhile.
	if _, err := r.request(f); err != nil {
		return err
	}
	ctx, closeFences, dir, err := r.fence(ctx, f.node.NodeFlags)
	if err != nil {
		return err
	}
	defer closeFences()
	// The outputs record is read under the run lock the fence holds.
	if r.outputs, err = readOutputs(dir, runsName(r.parts[0].cluster)); err != nil {
		return err
	}
	if r.outputs.dropGone(r.Say) {
		if err := r.outputs.save(); err != nil {
			return err
		}
	}
	r.secretsFlag = sf.Path
	if _, _, err := r.store.Load(ctx); err != nil {
		return err
	}
	req, err := r.request(f)
	if err != nil {
		return err
	}
	// The cluster's pending revocations run first.
	if err := r.runPending(ctx); err != nil {
		return err
	}
	return r.run(ctx, req)
}

// rotation runs a rotation on the nodes of its cluster through the SDK's driver, recording each
// phase in the secrets file.
type rotation struct {
	a      *app
	target clustersecrets.Target
	// parts are the clusters whose nodes take part: the command's cluster alone.
	parts []*rotationPart
	store *fileStore
	// timeout bounds each wait for a node; poll is the time between two steps that wait.
	timeout, poll time.Duration
	// ignoreRevoked rotates every node of the cluster files, the revoked and retired ones too.
	ignoreRevoked bool
	// outputs is the cluster's outputs record, which the finish waits for; secretsFlag is
	// --secrets, which the commands that refresh them repeat.
	outputs     *outputsRecord
	secretsFlag string
}

// rotationPart is a cluster whose nodes take part in a rotation.
type rotationPart struct {
	cluster *cluster
	// addresses are the nodes' chalkd addresses that --address gives.
	addresses map[string]string
	// declarations are what the cluster's images declare, and bundle their orchestration
	// descriptor and hooks, for a rotation of materials.
	declarations *materials.Declarations
	bundle       *orchestration.Bundle
}

// fence takes the run lock of the rotation's cluster and a token newer than every fence its nodes
// hold, and raises them to it; it fails while another command holds the lock. It returns ctx
// carrying the token, what releases the lock, and the run directory the lock is in.
func (r *rotation) fence(ctx context.Context, f flavor.NodeFlags) (context.Context, func(), string, error) {
	s, err := r.nodeSet(r.parts[0], r.store.file.secrets)
	if err != nil {
		return ctx, nil, "", err
	}
	fctx, fz, err := r.a.runFence(ctx, s, f, "rotate "+r.target.String())
	if err != nil {
		return ctx, nil, "", err
	}
	return fctx, func() { fz.Close() }, fz.store.Dir(), nil
}

// Say prints a line of the rotation's progress, naming chalkctl node renew where no node holds the
// node issuer.
func (r *rotation) Say(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if strings.TrimSpace(line) == sdkrotation.NoNodeIssuerHolders {
		line = "  no node renews node certificates itself; chalkctl node renew issues them from the new node issuer"
	}
	fmt.Fprintln(r.a.stdout, line)
}

// running checks that the secrets file records a rotation of the target.
func (r *rotation) running() (*clustersecrets.Rotation, error) {
	file := r.store.file
	switch rot := file.secrets.Rotation; {
	case rot == nil:
		return nil, fmt.Errorf("%s records no rotation of %s; start one with chalkctl rotate %s", file.path, r.target, r.target)
	case rot.Target != r.target.Name:
		return nil, fmt.Errorf("%s records rotation %s, not %s", file.path, file.secrets.RotationTarget(), r.target)
	default:
		return rot, nil
	}
}

// request is what the flags ask of the rotation the secrets file records, checked before any node
// is sent anything: --resume wants a rotation of the target; --finish-now continues one, or begins
// one where none runs; without either a rotation begins, and one of the cluster that runs is
// refused.
func (r *rotation) request(f rotateFlags) (sdkrotation.Request, error) {
	req := sdkrotation.Request{Target: r.target, IgnoreRevoked: r.ignoreRevoked, FinishNow: f.finishNow}
	switch rot := r.store.file.secrets.Rotation; {
	case f.resume || rot != nil && f.finishNow:
		if _, err := r.running(); err != nil {
			return req, err
		}
	case rot != nil:
		return req, &clustersecrets.ErrRotationRuns{Target: r.store.file.secrets.RotationTarget(), Phase: rot.Phase}
	default:
		req.Begin = true
	}
	return req, nil
}

// run steps the rotation until it ends, its finish waits at guards, or a node stops it.
func (r *rotation) run(ctx context.Context, req sdkrotation.Request) error {
	nodes, err := r.rotationNodes()
	if err != nil {
		return err
	}
	req.Declarations, req.Bundle = r.parts[0].declarations, r.parts[0].bundle
	req.Outputs = recordOutputs{rec: r.outputs, secrets: r.secretsFlag}
	d := &sdkrotation.Driver{Flavors: r.parts[0].cluster.flavors, Timeout: r.timeout, Say: r.Say, Call: r.call}
	return r.steps(ctx, d, nodes, req)
}

// steps steps again at once while the rotation moves on, after the poll while it waits for
// nodes, and at the guards' RequeueAfter while every guard that holds may pass on its own within
// --timeout of the first Step at them; otherwise it prints the guards and returns.
func (r *rotation) steps(ctx context.Context, d *sdkrotation.Driver, nodes []sdkrotation.Node, req sdkrotation.Request) error {
	waits := nodeWaits{timeout: r.timeout, silence: min(10*r.poll, r.timeout), since: map[string]*waited{}}
	var guardsSince time.Time
	var materials []string
	for {
		p, err := d.Step(ctx, r.store, nodes, req)
		if p.Rotation != nil {
			materials = p.Rotation.Materials
		}
		for _, w := range p.Warnings {
			fmt.Fprintf(r.a.stderr, "chalkctl: warning: %s\n", w)
		}
		var stop error
		if err == nil {
			stop = waits.stop(p.WaitingFor.Nodes)
		}
		wait := r.poll
		switch {
		case err != nil:
			return stepError(err, again(req))
		case stop != nil:
			return stopped(r.target, *p.Rotation, stop, again(req))
		case p.Saved == sdkrotation.TransitionBegin:
			r.Say("%s records rotation %s; %s", r.store.file.out, r.target, r.store.file.written())
		case p.Saved == sdkrotation.TransitionApplied && p.Rotation.Phase == clustersecrets.PhaseAccept:
			r.staleLines(materials, false)
		case p.Saved == sdkrotation.TransitionFinish && len(p.Passed) > 0:
			r.passedLines(p.Passed)
		case p.Finished != nil:
			r.finished(*p.Finished)
			r.staleLines(materials, true)
			return nil
		case len(p.WaitingFor.Guards) > 0:
			if guardsSince.IsZero() {
				guardsSince = time.Now()
			}
			deadline := guardsSince.Add(r.timeout)
			if !passOnTheirOwn(p.WaitingFor.Guards, deadline) || !time.Now().Add(p.RequeueAfter).Before(deadline) {
				r.guardLines(p.WaitingFor.Guards)
				return nil
			}
			wait = p.RequeueAfter
		}
		if len(p.WaitingFor.Nodes) == 0 && len(p.WaitingFor.Guards) == 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return stopped(r.target, *p.Rotation, context.Cause(ctx), again(req))
		case <-time.After(wait):
		}
	}
}

// passOnTheirOwn reports whether every guard that holds may pass before deadline without anyone
// acting: a hook guard that answered RETRY, or a Time guard whose Until comes before it.
func passOnTheirOwn(guards []sdkrotation.Guard, deadline time.Time) bool {
	for _, g := range guards {
		switch {
		case g.Kind == sdkrotation.GuardHook && g.Hook != nil && g.Hook.Answer == "RETRY":
		case g.Kind == sdkrotation.GuardTime && g.Until.Before(deadline):
		default:
			return false
		}
	}
	return true
}

// guardLines say what the finish waits for, a line a guard, and how to go on.
func (r *rotation) guardLines(guards []sdkrotation.Guard) {
	r.Say("rotation %s: the finish waits for %s:", r.target, strs.Count(len(guards), "guard"))
	var fixed []string
	for _, g := range guards {
		r.Say("  %s", guardLine(g))
		if !g.Overridable {
			fixed = append(fixed, g.Name)
		}
	}
	if len(fixed) == len(guards) {
		r.Say("%s cannot be overridden. chalkctl rotate %s --resume finishes the rotation once they pass.", strs.And(fixed), r.target)
		return
	}
	r.Say("chalkctl rotate %s --resume finishes the rotation once they pass; --finish-now finishes it now.", r.target)
}

// guardLine is a guard as chalkctl prints it: its name, the hook and node of a hook guard, and
// what it waits for; an Outputs guard's commands that refresh the outputs follow on lines of
// their own.
func guardLine(g sdkrotation.Guard) string {
	switch {
	case g.Kind == sdkrotation.GuardOutputs:
		return commandLines(fmt.Sprintf("%s: %s; refresh %s:", g.Name, g.Reason, itThem(len(g.Outputs))), "    ", refreshes(g.Outputs))
	case g.Hook != nil && g.Hook.Answer == "UNANSWERED":
		return fmt.Sprintf("%s (%s on %s): UNANSWERED: %s", g.Name, g.Hook.Hook, g.Hook.Node, g.Hook.Message)
	case g.Hook != nil:
		return fmt.Sprintf("%s (%s on %s): %s %q", g.Name, g.Hook.Hook, g.Hook.Node, g.Hook.Answer, g.Hook.Message)
	}
	return g.Name + ": " + g.Reason
}

// passedLines say which guards --finish-now passed.
func (r *rotation) passedLines(passed []sdkrotation.Guard) {
	them := "them"
	if len(passed) == 1 {
		them = "it"
	}
	r.Say("rotation %s: --finish-now passes %s without waiting for %s:", r.target, strs.Count(len(passed), "guard"), them)
	for _, g := range passed {
		if g.Kind == sdkrotation.GuardOutputs {
			n := len(g.Outputs)
			r.Say("  %s", commandLines(fmt.Sprintf("%s: %s derived from %s %s working at the finish; refresh %s afterwards:",
				g.Name, strs.Count(n, "output"), strings.Join(changedOf(g.Outputs), ", "), verbS(n, "stop"), itThem(n)), "    ", refreshes(g.Outputs)))
			continue
		}
		r.Say("  %s", guardLine(g))
	}
}

// commandLines are head and, a line each after indent, the commands.
func commandLines(head, indent string, commands []string) string {
	lines := []string{head}
	for _, c := range commands {
		lines = append(lines, indent+c)
	}
	return strings.Join(lines, "\n")
}

// refreshes are the commands that refresh the outputs.
func refreshes(outputs []sdkrotation.StaleOutput) []string {
	var out []string
	for _, o := range outputs {
		out = append(out, o.Refresh)
	}
	return out
}

// changedOf are the materials the outputs are stale for, sorted, each once.
func changedOf(outputs []sdkrotation.StaleOutput) []string {
	var changed []string
	for _, o := range outputs {
		changed = append(changed, o.Changed...)
	}
	slices.Sort(changed)
	return slices.Compact(changed)
}

// staleLines say which recorded outputs derived from the rotation's materials are stale against
// the secrets file now, and the command that refreshes each; nothing when none is. Once the accept
// phase is applied they were issued by the old value, which the finish stops trusting; after the
// end, ended, they name those refreshed during the rotation, which still trust the old value
// besides the new one; the guard or --finish-now named the others.
func (r *rotation) staleLines(materials []string, ended bool) {
	if len(materials) == 0 || r.outputs == nil {
		return
	}
	var commands, changed []string
	for _, e := range r.outputs.Outputs {
		mine := slices.DeleteFunc(slices.Clone(e.Materials), func(v operation.MaterialVersion) bool { return !slices.Contains(materials, v.Name) })
		if len(mine) == 0 {
			continue
		}
		names := make([]string, len(mine))
		for i, v := range mine {
			names[i] = v.Name
		}
		// The secrets file the rotation saved holds every material an entry recorded.
		now, err := operation.Versions(r.store.file.secrets, names)
		if err != nil {
			continue
		}
		c := operation.Changed(mine, now)
		if len(c) == 0 || ended && !sameIssuers(mine, now) {
			continue
		}
		commands = append(commands, e.refresh(r.target.Cluster, r.secretsFlag))
		changed = append(changed, c...)
	}
	if len(commands) == 0 {
		return
	}
	slices.Sort(changed)
	n, names := len(commands), strings.Join(slices.Compact(changed), ", ")
	head := fmt.Sprintf("%s: %s %s from %s, which issues from its new value now; refresh %s before the finish:",
		r.target, strs.Count(n, "output"), verbS(n, "derive"), names, itThem(n))
	if ended {
		head = fmt.Sprintf("%s still %s the old value of %s besides the new one; refresh %s to drop it:",
			strs.Count(n, "output"), verbS(n, "trust"), names, itThem(n))
	}
	r.Say("%s", commandLines(head, "  ", commands))
}

// sameIssuers reports whether each version of recorded issues from the value now's does.
func sameIssuers(recorded, now []operation.MaterialVersion) bool {
	for _, v := range recorded {
		i := slices.IndexFunc(now, func(n operation.MaterialVersion) bool { return n.Name == v.Name })
		if i < 0 || now[i].Issuer != v.Issuer {
			return false
		}
	}
	return true
}

// itThem is "it" for one, "them" for more.
func itThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// verbS is verb for more than one, with an s for one.
func verbS(n int, verb string) string {
	if n == 1 {
		return verb + "s"
	}
	return verb
}

// finished says what the end of a rotation leaves, naming chalkctl's commands in its advice.
func (r *rotation) finished(f sdkrotation.Finished) {
	r.Say("rotation %s is finished: %s; %s", f.Target, f.State, r.store.file.written())
	advice := f.Advice
	if f.Target.IsCA() {
		advice = strings.TrimSuffix(advice, ".") + " with chalkctl client new --cluster " + f.Target.Cluster + "."
	}
	if advice != "" {
		r.Say("%s", advice)
	}
}

// stepError is a failed Step's error with chalkctl's advice: a phase that stopped continues with
// --resume, and one that did not start with again, the command that repeats the Step, as one with
// --finish-now.
func stepError(err error, again string) error {
	pe, ok := errors.AsType[*sdkrotation.PhaseError](err)
	switch {
	case !ok:
		return err
	case !pe.Started:
		return fmt.Errorf("the %s phase of rotation %s did not start: %w; continue with %s", pe.Rotation.Phase, pe.Target, pe.Err, again)
	}
	return stopped(pe.Target, pe.Rotation, pe.Err, again)
}

// again is the command that repeats a Step of req: --finish-now where req goes past the
// overridable guards, else --resume.
func again(req sdkrotation.Request) string {
	if req.FinishNow {
		return fmt.Sprintf("chalkctl rotate %s --finish-now", req.Target)
	}
	return fmt.Sprintf("chalkctl rotate %s --resume", req.Target)
}

// stopped is the error of a phase that stopped at err; again is the command that continues it.
func stopped(t clustersecrets.Target, rot clustersecrets.Rotation, err error, again string) error {
	return fmt.Errorf("the %s phase of rotation %s stopped: %w; once that is fixed, continue with %s", rot.Phase, t, err, again)
}

// nodeWaits are the nodes a run waits for, each since it was first waited for the same thing.
type nodeWaits struct {
	// timeout is --timeout; silence is how long a node may not answer where the driver needs an
	// answer before it sends the node anything.
	timeout, silence time.Duration
	since            map[string]*waited
}

type waited struct {
	what   string
	at     time.Time
	silent poll.Sustained
}

// stop is the error that ends the run at waits: a delivery that failed, a node waited for
// --timeout, or one that did not answer for the silence; nil while the run waits on. It names
// every node that ends it. A failed delivery ends the run after the Step that tried every node,
// without waiting for the nodes it delivered to to confirm: --resume looks at them again.
func (w *nodeWaits) stop(waits []sdkrotation.NodeWait) error {
	now := time.Now()
	seen := map[string]bool{}
	var failed []string
	for _, n := range waits {
		seen[n.Node] = true
		if n.Failed {
			failed = append(failed, sdkflavor.Named(n.Node, n.Err).Error())
			continue
		}
		s := w.since[n.Node]
		if s == nil || s.what != n.What {
			s = &waited{what: n.What, at: now, silent: poll.Sustained{Window: w.silence}}
			w.since[n.Node] = s
		}
		if !n.Unanswered {
			s.silent.Reset()
		}
		switch {
		case n.Unanswered && s.silent.Holds():
			// The sentence names the node, so the error goes without its name.
			failed = append(failed, sdkflavor.Named(n.Node, fmt.Errorf("%s does not answer: %w", n.Node, sdkflavor.Unnamed(n.Node, n.Err))).Error())
		case now.Sub(s.at) >= w.timeout:
			failed = append(failed, sdkflavor.Named(n.Node, fmt.Errorf("waiting for %s: %w", n.What, n.Err)).Error())
		}
	}
	for name := range w.since {
		if !seen[name] {
			delete(w.since, name)
		}
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

// rotationNodes are the cluster files' nodes of the cluster as the driver takes them: coordinators
// first, each with its documents and the declarations of its
// image in the cluster files, which chalkctl reads itself. call finds a node's address only when
// the driver calls the node, so a node the flavors list as revoked, which the driver leaves out,
// needs none.
func (r *rotation) rotationNodes() ([]sdkrotation.Node, error) {
	var nodes []sdkrotation.Node
	for _, p := range r.parts {
		c := p.cluster
		for _, name := range nodesInOrder(c) {
			docs, err := c.Documents(name)
			if err != nil {
				return nil, err
			}
			ct, err := c.ImageContract(name)
			if err != nil {
				return nil, err
			}
			d, err := ct.Declarations()
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, sdkrotation.Node{Name: name, Documents: docs, Declarations: d})
		}
	}
	return nodes, nil
}

// nodesInOrder lists the cluster files' nodes of the cluster, the coordinators first, each group
// in name order. The driver leaves the revoked ones out.
func nodesInOrder(c *cluster) []string {
	return coordinatorsFirst(c.NodeNames(), func(name string) bool {
		// rotate read every node's config before it started, so no error is left to report.
		ok, _ := c.declaredCoordinator(name)
		return ok
	})
}

// nodeSet reaches the nodes of the part with the secrets s: chalkctl's admin certificate comes from
// the cluster CA that issues, and it trusts every cluster CA accepted.
func (r *rotation) nodeSet(p *rotationPart, s clustersecrets.Secrets) (nodeSet, error) {
	creds, err := secretCredentials(s)
	if err != nil {
		return nodeSet{}, err
	}
	return nodeSet{cluster: p.cluster, creds: creds, addresses: p.addresses, release: r.a.releases}, nil
}

// call is the driver's call of a node: through chalkctl's node set of the cluster, so --address,
// the errors' hints and the release check apply. It is safe for concurrent use: each call gets a
// node set of its own, and the cluster's configs were read before the rotation started.
func (r *rotation) call(ctx context.Context, s clustersecrets.Secrets, n sdkrotation.Node, fn func(conn *client.Conn) error) error {
	nodes, err := r.nodeSet(r.parts[0], s)
	if err != nil {
		return err
	}
	return nodes.Call(ctx, n.Name, fn)
}

// runPending runs the cluster's pending revocations under its fence, and clears from the secrets
// file those that succeed.
func (r *rotation) runPending(ctx context.Context) error {
	for _, p := range r.parts {
		s, err := r.nodeSet(p, r.store.file.secrets)
		if err != nil {
			return err
		}
		st := r.a.setup(s, flavor.SecretsFlags{})
		st.ClearPending = func(_ context.Context, names []string) error {
			return r.store.update(ctx, sdkrotation.TransitionNone, func(s *clustersecrets.Secrets) error {
				for _, name := range names {
					s.ClearPending(name)
				}
				return nil
			})
		}
		st.RunPending(ctx)
	}
	return nil
}
