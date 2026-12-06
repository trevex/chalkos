package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	sdkrotation "github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
)

type rotateFlags struct {
	node                nodeFlags
	change              changeFlags
	resume, finish, now bool
	ignoreRevoked       bool
	timeout             time.Duration
}

func (a *app) rotateCommand() *cobra.Command {
	f := rotateFlags{node: nodeFlags{needs: "rotate"}}
	cmd := a.command(&cobra.Command{
		Use:         "rotate <target>",
		Short:       "Rotate the OS CA, a cluster's node CA, or a material or group of materials of a cluster",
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
	fs := cmd.Flags()
	f.node.Register(fs)
	f.node.RegisterRuns(fs)
	f.change.register(fs)
	address := fs.Lookup("address")
	address.Value, address.Usage = namedAddresses{&f.node.Address}, namedAddressesUsage
	fs.BoolVar(&f.resume, "resume", false, "continue the rotation the secrets file records")
	fs.BoolVar(&f.finish, "finish", false, "remove the old value from every node and the secrets file")
	fs.BoolVar(&f.now, "now", false, "with --finish, finish now although the target asks to wait, as the service-account key does until the cluster's token lifetime has passed since its switch")
	fs.BoolVar(&f.ignoreRevoked, "ignore-revoked", false, "rotate every node of the cluster, revoked and retired ones included")
	fs.DurationVar(&f.timeout, "timeout", 10*time.Minute, "how long to wait for each node to apply a phase")
	return cmd
}

// rotationTargets are the targets of the fleet documents f names, as rotate takes them: os-ca,
// then each cluster's node CA and the groups and materials of its images; those of --cluster's
// cluster alone, without the fleet's os-ca, when f names one.
func (a *app) rotationTargets(ctx context.Context, f flavor.ClusterFlags) ([]string, error) {
	set, err := a.loadFleet(ctx, f)
	if err != nil || set == nil {
		return []string{clustersecrets.TargetOSCA}, err
	}
	var targets []string
	if f.Cluster == "" {
		targets = append(targets, clustersecrets.TargetOSCA)
	}
	for _, fc := range set.Clusters {
		if f.Cluster != "" && fc.Name() != f.Cluster {
			continue
		}
		targets = append(targets, fc.Name()+"/"+clustersecrets.TargetNodeCA)
		cd, _, err := clusterDeclarations(set, fc, true)
		if err != nil {
			continue
		}
		for _, name := range clustersecrets.Targets(cd.Declarations) {
			targets = append(targets, fc.Name()+"/"+name)
		}
	}
	return targets, nil
}

func (a *app) rotate(ctx context.Context, f rotateFlags, pos []string) error {
	sf, change := f.node.Secrets, f.change
	switch {
	case f.resume && f.finish:
		return cli.Usagef("pass --resume or --finish, not both")
	case f.now && !f.finish:
		return cli.Usagef("--now goes with --finish")
	case f.timeout <= 0:
		return cli.Usagef("--timeout must be positive")
	}
	set, err := a.loadFleet(ctx, f.node.ClusterFlags)
	if err != nil {
		return err
	}
	if set == nil {
		return a.partialCluster().RequireNodes("rotate")
	}
	arg := pos[0]
	// A bare name takes --cluster's cluster.
	if !strings.Contains(arg, "/") && arg != clustersecrets.TargetOSCA && f.node.Cluster != "" {
		arg = f.node.Cluster + "/" + arg
	}
	t, err := clustersecrets.ParseTarget(arg, set.ClusterNames())
	if err != nil {
		return cli.Usagef("%v", err)
	}
	switch {
	case t.IsOSCA() && f.node.Cluster != "":
		return cli.Usagef("os-ca rotates the OS CA of every cluster; name no cluster with --cluster")
	case !t.IsOSCA() && f.node.Cluster != "" && f.node.Cluster != t.Cluster:
		return cli.Usagef("%s names the cluster %s, but --cluster names %s", pos[0], t.Cluster, f.node.Cluster)
	case !t.IsOSCA():
		f.node.Cluster = t.Cluster
	}
	r := &rotation{a: a, target: t, timeout: f.timeout, poll: a.poll(), ignoreRevoked: f.ignoreRevoked}
	for _, fc := range set.Clusters {
		if !t.IsOSCA() && fc.Name() != t.Cluster {
			continue
		}
		flags := f.node
		flags.Cluster, flags.Picked = fc.Name(), t.IsOSCA()
		c, err := a.nodeCluster(ctx, flags)
		if err != nil {
			return err
		}
		addresses, err := flags.addresses(c, "")
		if err != nil {
			return err
		}
		// Every node's config is read before any node is sent anything, so the nodes' calls, which
		// the driver makes side by side, only read the configs.
		for _, name := range c.NodeNames() {
			if _, err := c.config(name); err != nil {
				return err
			}
		}
		p := &rotationPart{cluster: c, addresses: addresses}
		// A rotation of materials generates them from the declarations of the cluster's images,
		// as chalkctl reads them from the images the fleet documents name.
		if !t.IsOSCA() && !t.IsNodeCA() {
			cd, _, err := clusterDeclarations(set, fc, false)
			if err != nil {
				return err
			}
			p.declarations = cd.Declarations
			if p.bundle, err = clusterBundle(c); err != nil {
				return err
			}
		}
		r.parts = append(r.parts, p)
	}
	file, err := a.openSecretsPerWrite(ctx, sf, change)
	if err != nil {
		return err
	}
	defer file.Close()
	r.store = &fileStore{a: a, ctx: ctx, file: file, cluster: t.Cluster, resume: "chalkctl rotate " + t.String() + " --resume"}
	if f.ignoreRevoked {
		fmt.Fprintln(a.stderr, "chalkctl: warning: --ignore-revoked: rotate skips no revoked or retired node, so one still in the fleet documents "+
			"receives the new value and certificates of it like any other; remove them from the fleet documents first")
	}
	// A new rotation of materials names a material or group the cluster's images declare, before
	// any node's fence is raised; a resume or a finish goes by the materials the record names.
	if !f.resume && !f.finish && !t.IsOSCA() && !t.IsNodeCA() {
		if _, err := t.Materials(r.parts[0].declarations); err != nil {
			return err
		}
	}
	// The secrets file permits the request before any node's fence is raised. It is checked again
	// once the run locks are taken, each cluster's in dependsOn order: another command's run may have
	// moved the rotation on meanwhile.
	if _, err := r.request(f); err != nil {
		return err
	}
	ctx, closeFences, err := r.fence(ctx, f.node.NodeFlags)
	if err != nil {
		return err
	}
	defer closeFences()
	if _, _, err := r.store.Load(ctx); err != nil {
		return err
	}
	req, err := r.request(f)
	if err != nil {
		return err
	}
	// Each cluster's pending revocations run first.
	if err := r.runPending(ctx); err != nil {
		return err
	}
	return r.run(ctx, req)
}

// rotation runs a rotation on the nodes of its clusters through the SDK's driver, recording each
// phase in the secrets file.
type rotation struct {
	a      *app
	target clustersecrets.Target
	// parts are the clusters whose nodes take part: the target's, or every cluster of the fleet
	// for the OS CA.
	parts []*rotationPart
	store *fileStore
	// timeout bounds each wait for a node; poll is the time between two steps that wait.
	timeout, poll time.Duration
	// ignoreRevoked rotates every node of the fleet documents, the revoked and retired ones too.
	ignoreRevoked bool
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
	// fence is the token the cluster's run took, which the calls to its nodes carry while the OS
	// CA's rotation runs over several clusters.
	fence client.Fence
}

// fence takes the run lock of each cluster of the rotation and a token newer than every fence its
// nodes hold, and raises them to it. A cluster's rotation fails while another command holds the
// lock; the OS CA's takes them in the clusters' dependsOn order and waits for each, naming the
// holder, unless it holds the secrets file's lock for its life. It returns ctx carrying the token of a
// cluster's rotation, and what releases the locks.
func (r *rotation) fence(ctx context.Context, f flavor.NodeFlags) (context.Context, func(), error) {
	var held []*fencing
	release := func() {
		for _, fz := range held {
			fz.Close()
		}
	}
	what := "rotate " + r.target.String()
	for _, p := range r.parts {
		s, err := r.nodeSet(p, r.store.file.secrets)
		if err != nil {
			release()
			return ctx, nil, err
		}
		if !r.target.IsOSCA() {
			fctx, fz, err := r.a.runFence(ctx, s, f, what)
			if err != nil {
				return ctx, nil, err
			}
			return fctx, func() { fz.Close() }, nil
		}
		// A rotation that holds the secrets file's lock for its life, as with --out, cannot wait
		// for a run lock: the rotation of the cluster that holds it waits for the secrets file's
		// lock at its next save. It fails as a cluster's rotation does.
		name := runsName(p.cluster)
		var store *engine.FileStore
		if r.store.file.perWrite {
			store, err = r.a.openRunsWait(ctx, f, name, runsHolder(what), func(holder string) {
				fmt.Fprintf(r.a.stdout, "waiting for the run of %s (%s)\n", name, holder)
			})
		} else {
			store, err = r.a.openRuns(f, name, runsHolder(what))
		}
		if err != nil {
			release()
			return ctx, nil, err
		}
		all := s.names()
		fctx, fz, err := r.a.fenceWith(ctx, store, s, all, all)
		if err != nil {
			release()
			return ctx, nil, err
		}
		held = append(held, fz)
		p.fence, _ = client.FenceOf(fctx)
	}
	return ctx, release, nil
}

// partOf is the part of the cluster; the only one when the rotation has one.
func (r *rotation) partOf(cluster string) *rotationPart {
	for _, p := range r.parts {
		if p.cluster.name == cluster {
			return p
		}
	}
	return r.parts[0]
}

// Say prints a line of the rotation's progress, naming chalkctl node renew where no node holds the
// node CA.
func (r *rotation) Say(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if strings.TrimSpace(line) == sdkrotation.NoNodeCAHolders {
		line = "  no node renews node certificates itself; chalkctl node renew issues them from the new node CA"
	}
	fmt.Fprintln(r.a.stdout, line)
}

// running checks that the secrets file records a rotation of the target.
func (r *rotation) running() (*clustersecrets.Rotation, error) {
	file := r.store.file
	switch rot := file.secrets.RotationOf(r.target.Cluster); {
	case rot == nil:
		return nil, fmt.Errorf("%s records no rotation of %s; start one with chalkctl rotate %s", file.path, r.target, r.target)
	case rot.Target != r.target.Name:
		return nil, fmt.Errorf("%s records rotation %s, not %s", file.path, clustersecrets.TargetOf(r.target.Cluster, rot), r.target)
	default:
		return rot, nil
	}
}

// request is what the flags ask of the rotation the secrets file records, checked before any node
// is sent anything: a start refuses a running rotation of the cluster, --resume and --finish want
// one of the target, and --finish one whose refresh is applied or whose finish runs.
func (r *rotation) request(f rotateFlags) (sdkrotation.Request, error) {
	req := sdkrotation.Request{Target: r.target, IgnoreRevoked: r.ignoreRevoked}
	switch {
	case f.finish:
		rot, err := r.running()
		if err != nil {
			return req, err
		}
		if rot.Phase != clustersecrets.PhaseFinish && (rot.Phase != clustersecrets.PhaseRefresh || !rot.Applied) {
			return req, fmt.Errorf("rotation %s is in its %s phase; finish it once its refresh phase is applied, after chalkctl rotate %s --resume", r.target, rot.Phase, r.target)
		}
		req.Proceed, req.Now = sdkrotation.ProceedFinish, f.now
	case f.resume:
		rot, err := r.running()
		if err != nil {
			return req, err
		}
		// A resume goes past the pause it was called at, and stops at the next one.
		req.Proceed = sdkrotation.ProceedSwitch
		if rot.Phase == clustersecrets.PhaseAccept && !rot.Applied {
			req.Proceed = sdkrotation.ProceedAccept
		}
	default:
		if rot := r.store.file.secrets.RotationOf(r.target.Cluster); rot != nil {
			return req, &clustersecrets.ErrRotationRuns{Target: clustersecrets.TargetOf(r.target.Cluster, rot), Phase: rot.Phase}
		}
		req.Begin, req.Proceed = true, sdkrotation.ProceedAccept
	}
	return req, nil
}

// run steps the rotation until it pauses, a guard holds it, a node stops it or it ends.
func (r *rotation) run(ctx context.Context, req sdkrotation.Request) error {
	nodes, err := r.rotationNodes()
	if err != nil {
		return err
	}
	req.Declarations, req.Bundle = r.parts[0].declarations, r.parts[0].bundle
	d := &sdkrotation.Driver{Flavors: r.parts[0].cluster.flavors, Timeout: r.timeout, Say: r.Say, Call: r.call}
	return r.steps(ctx, d, nodes, req)
}

// steps steps again at once while the rotation moves on, and after the poll while it waits for
// nodes.
func (r *rotation) steps(ctx context.Context, d *sdkrotation.Driver, nodes []sdkrotation.Node, req sdkrotation.Request) error {
	waits := nodeWaits{timeout: r.timeout, silence: min(10*r.poll, r.timeout), since: map[string]*waited{}}
	for {
		p, err := d.Step(ctx, r.store, nodes, req)
		for _, w := range p.Warnings {
			fmt.Fprintf(r.a.stderr, "chalkctl: warning: %s\n", w)
		}
		var stop error
		if err == nil {
			stop = waits.stop(p.WaitingFor.Nodes)
		}
		switch {
		case err != nil:
			return stepError(err, again(req))
		case stop != nil:
			return stopped(r.target, *p.Rotation, stop, again(req))
		case p.Saved == sdkrotation.TransitionBegin:
			r.Say("%s records rotation %s; %s", r.store.file.out, r.target, r.store.file.written())
		case p.Finished != nil:
			r.finished(*p.Finished)
			return nil
		case p.WaitingFor.Proceed != nil:
			for _, line := range r.pauseLines(*p.WaitingFor.Proceed) {
				r.Say("%s", line)
			}
			return nil
		case p.WaitingFor.Guard != nil:
			return r.guardError(*p.WaitingFor.Guard)
		}
		if len(p.WaitingFor.Nodes) == 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return stopped(r.target, *p.Rotation, context.Cause(ctx), again(req))
		case <-time.After(r.poll):
		}
	}
}

// finished says what the end of a rotation leaves, naming chalkctl's commands in its advice.
func (r *rotation) finished(f sdkrotation.Finished) {
	r.Say("rotation %s is finished: %s; %s", f.Target, f.State, r.store.file.written())
	advice := f.Advice
	if f.Target.IsOSCA() {
		advice = strings.TrimSuffix(advice, ".") + " with chalkctl client new."
	}
	if advice != "" {
		r.Say("%s", advice)
	}
}

// pauseLines are what the operator does at the pause g, and with which command: the OS CA's
// pauses for client files, images and installer media, another's the notes of its flavor's
// descriptor.
func (r *rotation) pauseLines(g sdkrotation.Gate) []string {
	switch {
	case g.Target.IsOSCA() && g.Phase == clustersecrets.PhaseAccept:
		return append([]string{fmt.Sprintf("Every node trusts the old and the new OS CA. Issue new client files now with chalkctl client new: they carry both OS CAs and work throughout the rotation and after it. Client files from before the rotation stop verifying the nodes from the switch on and are refused at the finish. Then continue with chalkctl rotate %s --resume, which makes the new OS CA issue.", g.Target)}, g.Notes...)
	case g.Target.IsOSCA():
		return append([]string{fmt.Sprintf("Every node serves a certificate of the new node CA and trusts the old and the new OS CA. Client files from before the rotation cannot verify the nodes any more and are refused after the finish: issue new ones with chalkctl client new. Build images and installer media again from %s; older ones trust the old OS CA alone, and installing from them fails. Then remove the old OS CA with chalkctl rotate %s --finish.", r.publicFile(), g.Target)}, g.Notes...)
	}
	next := fmt.Sprintf("Continue with chalkctl rotate %s --resume.", r.target)
	if g.Next == sdkrotation.ProceedFinish {
		next = fmt.Sprintf("Remove the old value with chalkctl rotate %s --finish.", r.target)
	}
	return append(slices.Clone(g.Notes), next)
}

// guardError refuses the finish a guard holds back, saying how to finish once it passes.
func (r *rotation) guardError(g sdkrotation.Guard) error {
	if g.Overridable {
		return fmt.Errorf("%s; finish then, or pass --now to finish now", g.Reason)
	}
	return fmt.Errorf("%s; once that is fixed, finish with chalkctl rotate %s --finish", g.Reason, r.target)
}

// stepError is a failed Step's error with chalkctl's advice: a phase that stopped continues with
// --resume, and one that did not start with again, the command that repeats the Step, as a finish
// that --resume would stop short of.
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

// again is the command that repeats a Step of req: --finish where it finishes, with --now where
// req goes past an overridable guard, else --resume.
func again(req sdkrotation.Request) string {
	switch {
	case req.Proceed == sdkrotation.ProceedFinish && req.Now:
		return fmt.Sprintf("chalkctl rotate %s --finish --now", req.Target)
	case req.Proceed == sdkrotation.ProceedFinish:
		return fmt.Sprintf("chalkctl rotate %s --finish", req.Target)
	}
	return fmt.Sprintf("chalkctl rotate %s --resume", req.Target)
}

// stopped is the error of a phase that stopped at err; again is the command that continues it,
// --finish where the run finishes, as --resume would stop short of the finish.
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

// rotationNodes are the fleet documents' nodes of every part as the driver takes them: cluster by
// cluster, coordinators first, each with its cluster, its documents and the declarations of its
// image in the fleet documents, which chalkctl reads itself. call finds a node's address only when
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
			ct, err := c.imageContractOf(name)
			if err != nil {
				return nil, err
			}
			d, err := ct.Declarations()
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, sdkrotation.Node{Name: name, Cluster: c.name, Documents: docs, Declarations: d})
		}
	}
	return nodes, nil
}

// clusterBundle is the orchestration descriptor and hook table the images of the cluster's nodes
// carry, which a rotation of materials runs the flavor's hooks by; nil without one. The images
// carry the same, or the rotation waits until an upgrade ends.
func clusterBundle(c *cluster) (*orchestration.Bundle, error) {
	var b *orchestration.Bundle
	first, digest := "", ""
	for _, name := range c.NodeNames() {
		ct, err := c.imageContractOf(name)
		if err != nil {
			return nil, err
		}
		switch d := orchestration.Digest(ct.Orchestration, ct.Hooks); {
		case first == "":
			if b, err = orchestration.Load(ct.Orchestration, ct.Hooks); err != nil {
				return nil, fmt.Errorf("the image of %s: %w", name, err)
			}
			first, digest = name, d
		case d != digest:
			return nil, fmt.Errorf("the images of %s and %s carry different orchestration descriptors; rotate once every node of cluster %s runs one image", first, name, c.name)
		}
	}
	return b, nil
}

// nodesInOrder lists the fleet documents' nodes of the cluster, the coordinators first, each group
// in name order. The driver leaves the revoked ones out.
func nodesInOrder(c *cluster) []string {
	return coordinatorsFirst(c.NodeNames(), func(name string) bool {
		// rotate read every node's config before it started, so no error is left to report.
		ok, _ := c.declaredCoordinator(name)
		return ok
	})
}

// nodeSet reaches the nodes of the part with the secrets s: chalkctl's admin certificate comes from
// the OS CA that issues, and it trusts every OS CA accepted.
func (r *rotation) nodeSet(p *rotationPart, s clustersecrets.Secrets) (nodeSet, error) {
	creds, err := secretCredentials(s)
	if err != nil {
		return nodeSet{}, err
	}
	return nodeSet{cluster: p.cluster, creds: creds, addresses: p.addresses, release: r.a.releases}, nil
}

// call is the driver's call of a node: through chalkctl's node set of its cluster, so --address,
// the errors' hints and the release check apply, carrying the token of the node's cluster. It is
// safe for concurrent use: each call gets a node set of its own, and the clusters' configs were
// read before the rotation started.
func (r *rotation) call(ctx context.Context, s clustersecrets.Secrets, n sdkrotation.Node, fn func(conn *client.Conn) error) error {
	p := r.partOf(n.Cluster)
	nodes, err := r.nodeSet(p, s)
	if err != nil {
		return err
	}
	if r.target.IsOSCA() {
		// The driver's calls carry no token: each node's are its cluster's.
		inner := fn
		fn = func(conn *client.Conn) error {
			conn.SetFence(p.fence)
			return inner(conn)
		}
	}
	return nodes.Call(ctx, n.Name, fn)
}

// ctxOf is ctx with the token of the part's cluster for the OS CA's rotation.
func (r *rotation) ctxOf(ctx context.Context, p *rotationPart) context.Context {
	if r.target.IsOSCA() {
		return client.WithFence(ctx, p.fence)
	}
	return ctx
}

// runPending runs each cluster's pending revocations under its fence, and clears from the secrets
// file those that succeed.
func (r *rotation) runPending(ctx context.Context) error {
	for _, p := range r.parts {
		s, err := r.nodeSet(p, r.store.file.secrets)
		if err != nil {
			return err
		}
		r.a.runPending(r.ctxOf(ctx, p), s, func(names []string) error {
			return r.store.update(ctx, sdkrotation.TransitionNone, func(s *clustersecrets.Secrets) error {
				for _, name := range names {
					s.ClearPending(p.cluster.name, name)
				}
				return nil
			})
		})
	}
	return nil
}

// publicFile names the public half of the secrets file.
func (r *rotation) publicFile() string {
	if out := r.store.file.publicOut; out != "" {
		return out
	}
	return "secrets.pub.json"
}
