package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/poll"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/strs"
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
		Use:         "rotate [<cluster>/]<kind>",
		Short:       "Rotate " + kindList(a.rotationKinds(), " or "),
		Long:        rotateLong,
		Example:     rotateExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.rotate(ctx, f, pos) })
	fs := cmd.Flags()
	f.node.Register(fs)
	f.node.RegisterRuns(fs)
	f.change.register(fs)
	address := fs.Lookup("address")
	address.Value, address.Usage = namedAddresses{&f.node.Address}, namedAddressesUsage
	fs.BoolVar(&f.resume, "resume", false, "continue the rotation the secrets file records")
	fs.BoolVar(&f.finish, "finish", false, "remove the old value from every node and the secrets file")
	fs.BoolVar(&f.now, "now", false, "with --finish, finish now although the kind asks to wait, as the service-account key does until the cluster's token lifetime has passed since its switch")
	fs.BoolVar(&f.ignoreRevoked, "ignore-revoked", false, "rotate every node of the cluster, revoked ones included, as while no flavor can say which are revoked, and refresh the revoked ones' revocations after each phase")
	fs.DurationVar(&f.timeout, "timeout", 10*time.Minute, "how long to wait for each node to apply a phase")
	return cmd
}

func (a *app) rotate(ctx context.Context, f rotateFlags, pos []string) (err error) {
	sf, change := f.node.Secrets, f.change
	switch {
	case f.resume && f.finish:
		return cli.Usagef("pass --resume or --finish, not both")
	case f.now && !f.finish:
		return cli.Usagef("--now goes with --finish")
	case f.timeout <= 0:
		return cli.Usagef("--timeout must be positive")
	}
	// <cluster>/<kind> names the cluster as --cluster does.
	prefix, name, prefixed := strings.Cut(pos[0], "/")
	if !prefixed {
		prefix, name = "", pos[0]
	}
	kind, kinds := clustersecrets.RotationKind(name), a.rotationKinds()
	if !slices.Contains(clustersecrets.RotationKinds, kind) {
		return cli.Usagef("unknown kind %q; rotate one of %s", kind, kindList(kinds, ", "))
	}
	if !slices.Contains(kinds, kind) {
		return cli.Usagef("no flavor of chalkctl rotates the %s", kind.Name())
	}
	switch {
	case prefixed && kind == clustersecrets.RotateOSCA:
		return cli.Usagef("os-ca rotates the OS CA every cluster shares; name no cluster")
	case prefixed && prefix == "":
		return cli.Usagef("%q names no cluster before the slash", pos[0])
	case prefixed && f.node.Cluster != "" && f.node.Cluster != prefix:
		return cli.Usagef("%s names the cluster %s, but --cluster names %s", pos[0], prefix, f.node.Cluster)
	case prefixed:
		f.node.Cluster = prefix
	}
	var changes string
	switch kind {
	case clustersecrets.RotateOSCA:
		// Every node of the fleet trusts the OS CA, whichever cluster it is of.
		changes = "every node of the fleet"
	case clustersecrets.RotateKubernetesCA:
		changes = "the Kubernetes CA of the secrets file, which every cluster of the fleet shares"
	}
	set, err := a.loadFleet(ctx, f.node.ClusterFlags)
	if err != nil {
		return err
	}
	several := set != nil && len(set.Clusters) > 1
	if changes != "" || kind == clustersecrets.RotateNodeCA {
		switch {
		case !several:
		case kind == clustersecrets.RotateNodeCA && f.node.Cluster == "":
			// Each cluster has a node CA of its own.
			return cli.Usagef("the fleet has the clusters %s; name the node CA to rotate as <cluster>/node-ca", strs.And(set.ClusterNames()))
		case changes != "":
			return fmt.Errorf("rotate %s changes %s, and this chalkctl rotates it only for a fleet of one cluster; the fleet has the clusters %s", kind, changes, strs.And(set.ClusterNames()))
		}
	}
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
		if _, err := c.config(name); err != nil {
			return err
		}
	}
	file, err := a.openSecrets(ctx, sf, change)
	if err != nil {
		return err
	}
	defer file.Close()
	r := &rotation{a: a, cluster: c, store: &fileStore{a: a, file: file}, addresses: addresses, timeout: f.timeout, poll: a.poll(), ignoreRevoked: f.ignoreRevoked}
	r.kind, r.arg = kind, clustersecrets.RotationArgument(kind, secretsCluster(c, file.secrets))
	// On a fleet of several clusters, the commands rotate names for a cluster's rotation name the
	// cluster, which the bare kind would leave to a --cluster the operator has to add.
	if several && kind != clustersecrets.RotateOSCA {
		r.arg = c.name + "/" + string(kind)
	}
	defer func() {
		if err != nil {
			err = qualified{err, r.qualify(err.Error())}
		}
	}()
	if f.ignoreRevoked {
		fmt.Fprintln(a.stderr, "chalkctl: warning: --ignore-revoked: rotate skips no revoked node, so a revoked node still in the fleet documents "+
			"receives the new value and certificates of it like any other, and each phase then refreshes its revocation; remove revoked nodes from the fleet documents first")
	}
	// The secrets file, locked since it was opened, permits the request before any node's fence is
	// raised.
	req, err := r.request(kind, f)
	if err != nil {
		return err
	}
	// The token reaches the nodes with the credentials the secrets file holds now; the driver's
	// calls, whatever credentials their phase takes, carry it.
	s, err := r.nodeSet(file.secrets)
	if err != nil {
		return err
	}
	ctx, fz, err := a.runFence(ctx, s, f.node.NodeFlags, "rotate "+string(kind))
	if err != nil {
		return err
	}
	defer fz.Close()
	// What an earlier run did not refresh is refreshed first, so the finish prunes after it.
	if err := r.refreshRevoked(ctx, nil); err != nil {
		fmt.Fprintf(a.stderr, "chalkctl: warning: %v\n", err)
	}
	return r.run(ctx, req)
}

// rotation runs a rotation on the nodes of the cluster through the SDK's driver, recording each
// phase in the secrets file.
type rotation struct {
	a       *app
	cluster *cluster
	// kind is what rotates; arg names the rotation as chalkctl rotate takes it: <cluster>/<kind>
	// for a node CA's and, on a fleet of several clusters, every kind but the OS CA's.
	kind  clustersecrets.RotationKind
	arg   string
	store *fileStore
	// addresses are the nodes' chalkd addresses that --address gives.
	addresses map[string]string
	// timeout bounds each wait for a node; poll is the time between two steps that wait.
	timeout, poll time.Duration
	// ignoreRevoked rotates every node of the fleet documents and refreshes the revoked ones'
	// revocations after each phase: pending are those the phase that runs handed something.
	ignoreRevoked bool
	pending       refreshes
	// unrefreshed is why the last refresh of the revocations failed, with --ignore-revoked.
	unrefreshed error
}

// Say prints a line of the rotation's progress, naming chalkctl node renew where no node holds the
// node CA.
func (r *rotation) Say(format string, args ...any) {
	line := r.qualify(fmt.Sprintf(format, args...))
	if strings.TrimSpace(line) == sdkrotation.NoNodeCAHolders {
		line = "  no node renews node certificates itself; chalkctl node renew issues them from the new node CA"
	}
	fmt.Fprintln(r.a.stdout, line)
}

// qualify has the chalkctl rotate commands of text, which the driver and the flavors word with the
// bare kind, name the rotation as arg does.
func (r *rotation) qualify(text string) string {
	if r.arg == "" || r.arg == string(r.kind) {
		return text
	}
	re := regexp.MustCompile(`chalkctl rotate ` + regexp.QuoteMeta(string(r.kind)) + `\b`)
	return re.ReplaceAllLiteralString(text, "chalkctl rotate "+r.arg)
}

// qualified is an error whose message names the rotation as rotation.qualify does.
type qualified struct {
	err error
	msg string
}

func (q qualified) Error() string { return q.msg }
func (q qualified) Unwrap() error { return q.err }

// rotationKinds are the kinds chalkctl rotate runs, in the order it names them.
func (a *app) rotationKinds() []clustersecrets.RotationKind {
	return sdkrotation.Kinds(a.sdk)
}

// kindList names kinds as chalkctl rotate takes them, separated by commas and the last by last,
// such as " or ".
func kindList(kinds []clustersecrets.RotationKind, last string) string {
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = string(k)
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + last + names[len(names)-1]
}

// running checks that the secrets file records a rotation of kind.
func (r *rotation) running(kind clustersecrets.RotationKind) error {
	file := r.store.file
	switch rot := file.secrets.Rotation; {
	case rot == nil:
		return fmt.Errorf("%s records no rotation; start one with chalkctl rotate %s", file.path, r.arg)
	case rot.Kind != kind:
		return fmt.Errorf("%s records a rotation of the %s, not of the %s", file.path, rot.Kind.Name(), kind.Name())
	}
	return nil
}

// request is what the flags ask of the rotation the secrets file records, checked before any node
// is sent anything: a start refuses a running rotation, --resume and --finish want one of the kind,
// and --finish one whose refresh is applied or whose finish runs.
func (r *rotation) request(kind clustersecrets.RotationKind, f rotateFlags) (sdkrotation.Request, error) {
	req := sdkrotation.Request{Kind: kind, Cluster: secretsCluster(r.cluster, r.store.file.secrets), IgnoreRevoked: r.ignoreRevoked}
	rot := r.store.file.secrets.Rotation
	switch {
	case f.finish:
		if err := r.running(kind); err != nil {
			return req, err
		}
		if rot.Phase != clustersecrets.PhaseFinish && (rot.Phase != clustersecrets.PhaseRefresh || !rot.Applied) {
			return req, fmt.Errorf("the rotation of the %s is in its %s phase; finish it once its refresh phase is applied, after chalkctl rotate %s --resume", kind.Name(), rot.Phase, r.arg)
		}
		req.Proceed, req.Now = sdkrotation.ProceedFinish, f.now
	case f.resume:
		if err := r.running(kind); err != nil {
			return req, err
		}
		// A resume goes past the pause it was called at, and stops at the next one.
		req.Proceed = sdkrotation.ProceedSwitch
		if rot.Phase == clustersecrets.PhaseAccept && !rot.Applied {
			req.Proceed = sdkrotation.ProceedAccept
		}
	default:
		if rot != nil {
			return req, &clustersecrets.ErrRotationRuns{Kind: rot.Kind, Phase: rot.Phase, Cluster: rot.Cluster}
		}
		req.Begin, req.Proceed = true, sdkrotation.ProceedAccept
	}
	return req, nil
}

// run steps the rotation until it pauses, a guard holds it, a node stops it or it ends. It fails
// while the last refresh of the revocations failed.
func (r *rotation) run(ctx context.Context, req sdkrotation.Request) error {
	nodes, err := r.rotationNodes()
	if err != nil {
		return err
	}
	d := &sdkrotation.Driver{Flavors: r.cluster.flavors, Timeout: r.timeout, Say: r.Say, Call: r.call, BeforePhase: r.beforePhase}
	err = r.steps(ctx, d, nodes, req)
	// A run that ends while a phase waits, as on Ctrl-C, handed out what the phase delivered too;
	// a refresh that fails, as with ctx ended, records the revocations as not refreshed.
	if r.pending != nil {
		r.unrefreshed = r.refreshRevoked(ctx, r.pending)
		r.pending = nil
	}
	return errors.Join(err, r.unrefreshed)
}

// steps is run but for the refresh of the revocations: it steps again at once while the rotation
// moves on, and after the poll while it waits for nodes.
func (r *rotation) steps(ctx context.Context, d *sdkrotation.Driver, nodes []sdkrotation.Node, req sdkrotation.Request) error {
	waits := nodeWaits{timeout: r.timeout, silence: min(10*r.poll, r.timeout), since: map[string]*waited{}}
	for {
		// The finish prunes no revoked node while the last refresh of the revocations failed.
		req.KeepRevoked = r.unrefreshed != nil
		p, err := d.Step(ctx, r.store, nodes, req)
		for _, w := range p.Warnings {
			fmt.Fprintf(r.a.stderr, "chalkctl: warning: %s\n", w)
		}
		var stop error
		if err == nil {
			stop = waits.stop(p.WaitingFor.Nodes)
		}
		// A phase handed out what it delivered to some nodes also when it stopped.
		if r.pending != nil && (p.Saved == sdkrotation.TransitionApplied || err != nil || stop != nil) {
			r.unrefreshed = r.refreshRevoked(ctx, r.pending)
			r.pending = nil
		}
		switch {
		case err != nil:
			return r.stepError(err, again(req))
		case stop != nil:
			return stopped(*p.Rotation, stop, again(req))
		case p.Saved == sdkrotation.TransitionBegin:
			r.Say("%s records the rotation of the %s; %s", r.store.file.out, req.Kind.Name(), r.store.file.written())
		case p.Finished != nil:
			r.finished(*p.Finished)
			return nil
		case p.WaitingFor.Proceed != nil:
			for _, line := range r.pauseLines(*p.WaitingFor.Proceed, *p.Rotation, nodes) {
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
			return stopped(*p.Rotation, context.Cause(ctx), again(req))
		case <-time.After(r.poll):
		}
	}
}

// finished says what the end of a rotation leaves, naming chalkctl's commands in its advice.
func (r *rotation) finished(f sdkrotation.Finished) {
	r.Say("the rotation of the %s is finished: %s; %s", f.Kind.Name(), f.State, r.store.file.written())
	advice := f.Advice
	if f.Kind == clustersecrets.RotateOSCA {
		advice = strings.TrimSuffix(advice, ".") + " with chalkctl client new."
	}
	for _, a := range hooks[flavor.RotationAdvice](r.a.flavors) {
		advice = a.FinishAdvice(f.Kind, advice)
	}
	if advice != "" {
		r.Say("%s", advice)
	}
	for _, w := range f.PruneFailed {
		fmt.Fprintf(r.a.stderr, "chalkctl: warning: %s; once that is fixed, prune them with chalkctl node prune-revoked\n", w)
	}
	for _, line := range f.Pruned {
		for _, a := range hooks[flavor.RotationAdvice](r.a.flavors) {
			line = a.PrunedLine(line)
		}
		r.Say("%s", line)
	}
}

// pauseLines are what the operator does at the pause g of the nodes, and with which command: the
// OS CA's pauses for client files, images and installer media, a plugin's for its kinds.
func (r *rotation) pauseLines(g sdkrotation.Gate, rot clustersecrets.Rotation, nodes []sdkrotation.Node) []string {
	switch {
	case g.Kind == clustersecrets.RotateOSCA && g.Phase == clustersecrets.PhaseAccept:
		return append([]string{fmt.Sprintf("Every node trusts the old and the new OS CA. Issue new client files now with chalkctl client new: they carry both OS CAs and work throughout the rotation and after it. Client files from before the rotation stop verifying the nodes from the switch on and are refused at the finish. Then continue with chalkctl rotate %s --resume, which makes the new OS CA issue.", g.Kind)}, g.Notes...)
	case g.Kind == clustersecrets.RotateOSCA:
		return append([]string{fmt.Sprintf("Every node serves a certificate of the new node CA and trusts the old and the new OS CA. Client files from before the rotation cannot verify the nodes any more and are refused after the finish: issue new ones with chalkctl client new. Build images and installer media again from %s; older ones trust the old OS CA alone, and installing from them fails. Then remove the old OS CA with chalkctl rotate %s --finish.", r.publicFile(), g.Kind)}, g.Notes...)
	}
	for _, a := range hooks[flavor.RotationAdvice](r.a.flavors) {
		if lines := a.PauseLines(g, rot, nodes); lines != nil {
			return lines
		}
	}
	next := fmt.Sprintf("Continue with chalkctl rotate %s --resume.", r.arg)
	if g.Next == sdkrotation.ProceedFinish {
		next = fmt.Sprintf("Remove the old value with chalkctl rotate %s --finish.", r.arg)
	}
	return append(slices.Clone(g.Notes), next)
}

// guardError refuses the finish a guard holds back, saying how to finish once it passes, as the
// plugin of its kind words it.
func (r *rotation) guardError(g sdkrotation.Guard) error {
	for _, a := range hooks[flavor.RotationAdvice](r.a.flavors) {
		if err := a.GuardError(g); err != nil {
			return err
		}
	}
	if g.Overridable {
		return fmt.Errorf("%s; finish then, or pass --now to finish now", g.Reason)
	}
	return fmt.Errorf("%s; once that is fixed, finish with chalkctl rotate %s --finish", g.Reason, r.arg)
}

// stepError is a failed Step's error with chalkctl's advice: a phase that stopped continues with
// --resume, and one that did not start with again, the command that repeats the Step, as a finish
// that --resume would stop short of.
func (r *rotation) stepError(err error, again string) error {
	pe, ok := errors.AsType[*sdkrotation.PhaseError](err)
	switch {
	case !ok:
		return r.advised(err, again)
	case !pe.Started:
		return fmt.Errorf("the %s phase of the rotation of the %s did not start: %w; continue with %s", pe.Rotation.Phase, pe.Rotation.Kind.Name(), r.advised(pe.Err, again), again)
	}
	return stopped(pe.Rotation, r.advised(pe.Err, again), again)
}

// advised is err with the advice chalkctl and its plugins give for it: a rotation refused for
// want of the revoked nodes also runs with --ignore-revoked. again is the command that repeats
// the Step.
func (r *rotation) advised(err error, again string) error {
	if re, ok := errors.AsType[*sdkrotation.RevokedError](err); ok {
		err = fmt.Errorf("%w; rotate runs only once one does, so it never hands a certificate to a revoked node, or with --ignore-revoked", re.Err)
	}
	for _, a := range hooks[flavor.RotationAdvice](r.a.flavors) {
		err = a.StepError(err, again)
	}
	return err
}

// again is the command that repeats a Step of req: --finish where it finishes, with --now where
// req goes past an overridable guard, else --resume.
func again(req sdkrotation.Request) string {
	arg := clustersecrets.RotationArgument(req.Kind, req.Cluster)
	switch {
	case req.Proceed == sdkrotation.ProceedFinish && req.Now:
		return fmt.Sprintf("chalkctl rotate %s --finish --now", arg)
	case req.Proceed == sdkrotation.ProceedFinish:
		return fmt.Sprintf("chalkctl rotate %s --finish", arg)
	}
	return fmt.Sprintf("chalkctl rotate %s --resume", arg)
}

// stopped is the error of a phase that stopped at err; again is the command that continues it,
// --finish where the run finishes, as --resume would stop short of the finish.
func stopped(rot clustersecrets.Rotation, err error, again string) error {
	return fmt.Errorf("the %s phase of the rotation of the %s stopped: %w; once that is fixed, continue with %s", rot.Phase, rot.Kind.Name(), err, again)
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

// rotationNodes are the fleet documents' nodes as the driver takes them: coordinators first, each
// with its documents and the declarations of its image in the fleet documents, which chalkctl reads
// itself. call finds a node's address only when the driver calls the node, so a node
// the flavors list as revoked, which the driver leaves out, needs none.
func (r *rotation) rotationNodes() ([]sdkrotation.Node, error) {
	var nodes []sdkrotation.Node
	for _, name := range r.allNodes() {
		docs, err := r.cluster.Documents(name)
		if err != nil {
			return nil, err
		}
		ct, err := r.cluster.imageContractOf(name)
		if err != nil {
			return nil, err
		}
		d, err := ct.Declarations()
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, sdkrotation.Node{Name: name, Documents: docs, Declarations: d})
	}
	return nodes, nil
}

// allNodes lists the fleet documents' nodes, the coordinators first, each group in name order. The
// driver leaves the revoked ones out.
func (r *rotation) allNodes() []string {
	return coordinatorsFirst(r.cluster.NodeNames(), func(name string) bool {
		// rotate read every node's config before it started, so no error is left to report.
		ok, _ := r.cluster.declaredCoordinator(name)
		return ok
	})
}

// nodeSet reaches the nodes with the secrets s: chalkctl's admin certificate comes from the OS CA
// that issues, and it trusts every OS CA accepted.
func (r *rotation) nodeSet(s clustersecrets.Secrets) (nodeSet, error) {
	creds, err := secretCredentials(s)
	if err != nil {
		return nodeSet{}, err
	}
	return nodeSet{cluster: r.cluster, creds: creds, addresses: r.addresses, release: r.a.releases}, nil
}

// call is the driver's call of a node: through chalkctl's node set, so --address, the errors'
// hints and the release check apply. It is safe for concurrent use: each call gets a node set of
// its own, and the cluster's configs were read before the rotation started.
func (r *rotation) call(ctx context.Context, s clustersecrets.Secrets, n sdkrotation.Node, fn func(conn *client.Conn) error) error {
	nodes, err := r.nodeSet(s)
	if err != nil {
		return err
	}
	return nodes.Call(ctx, n.Name, fn)
}

// beforePhase reads, with --ignore-revoked, which of the nodes that take part the flavors list as
// revoked, before a phase hands them what it delivers. It adds to those pending, which the refresh
// after the phase applied covers: an applied phase that hands a node added late something reads
// them again before it.
func (r *rotation) beforePhase(ctx context.Context, s clustersecrets.Secrets, names []string) {
	if !r.ignoreRevoked {
		return
	}
	nodes, err := r.nodeSet(s)
	if err != nil {
		// The refresh after the phase fails the same way, and the run with it.
		return
	}
	r.pending = r.pending.with(r.a.revokedBefore(ctx, nodes, names, false))
}

// refreshRevoked refreshes pending, the revocations of the revoked nodes the phase that ran last
// handed what it delivers, so that pruning keeps them listed while it is valid, and those the
// secrets file records as not refreshed; it records which are left. Its error, while one is left,
// is the run's when it follows a phase: the refresh covers what every earlier phase handed out
// too, so it is the last refresh's that counts.
func (r *rotation) refreshRevoked(ctx context.Context, pending refreshes) error {
	s := r.store.file.secrets
	rec := recordedIn(s, secretsCluster(r.cluster, s))
	if len(pending) == 0 && len(rec.list) == 0 {
		return nil
	}
	nodes, err := r.nodeSet(s)
	if err != nil {
		return err
	}
	tried, left, err := r.a.refreshRevocations(ctx, nodes, pending, rec)
	now := time.Now()
	if s.RecordRefreshes(rec.cluster, tried, left, now) {
		if serr := r.store.update(ctx, sdkrotation.TransitionNone, func(s *clustersecrets.Secrets) error { s.RecordRefreshes(rec.cluster, tried, left, now); return nil }); serr != nil {
			return errors.Join(err, serr)
		}
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, recordedNote)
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
