package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// upgradeRun is chalkctl upgrade's front end of an engine run: it chooses the nodes and their
// images, decides whether the run delivers config, asks for fallback secrets and the
// confirmation, and prints what the config changes as the engine stages each node's image.
type upgradeRun struct {
	// live delivers config alone, as a stage of the run's plan gives it.
	live *deliver.Front
	a    *app
	// reach reaches the cluster's nodes, and out prints the run's lines.
	reach nodeSet
	out   *printer
	upgradeOptions
	flags flavor.NodeFlags
	e     *engine.Engine
	// images are the images the nodes get, by node, and groups the same nodes by the image.
	images map[string]*diskImage
	groups []*upgradeGroup
	// role is the credentials' role. Below admin a node accepts no config with an upgrade, so the
	// run withholds config and each node gives the image its pending config, else carries its own
	// over. A node that refuses to show its config makes the run withhold config too, in case the
	// role chalkctl read is wrong.
	role pki.Role
	// diffing is set for upgrade --diff, which changes nothing.
	diffing bool
	// rollback is set for upgrade --rollback, which boots the nodes' previous image.
	rollback bool
	// confirm asks before the run changes the first node, as a run that names no node takes every
	// node of the fleet documents.
	confirm bool
	// store holds the run lock already for upgrade --resume, which continues its run.
	store *engine.FileStore
	// poolImages are the images --pool names, by pool.
	poolImages map[string]*diskImage
}

var _ engine.FrontEnd = (*upgradeRun)(nil)

// BeforeStage prints what the node's config changes, as configChanges does.
func (r *upgradeRun) BeforeStage(ctx context.Context, conn *client.Conn, name string) error {
	_, err := r.configChanges(ctx, conn, name)
	return err
}

// Version, Delivery, Applied and Finish deliver config alone, as a stage of the run's plan gives
// it on the image a node runs, as config apply does.
func (r *upgradeRun) Version(ctx context.Context, conn *client.Conn, name string) (string, error) {
	return r.live.Version(ctx, conn, name)
}

func (r *upgradeRun) Delivery(ctx context.Context, conn *client.Conn, name string, try time.Duration) (*nodev1.ApplyConfigRequest, engine.DeliveredConfig, error) {
	return r.live.Delivery(ctx, conn, name, try)
}

func (r *upgradeRun) Applied(name string, resp *nodev1.ApplyConfigResponse) {
	r.live.Applied(name, resp)
}

func (r *upgradeRun) Finish(ctx context.Context, name string, err error) error {
	return r.live.Finish(ctx, name, err)
}

// Progress prints how much of an image chalkctl sent, on a terminal.
func (r *upgradeRun) Progress(name string, total uint64) func(uint64) {
	return r.a.sendProgress(r.out.say, name, total)
}

// upgradeStep is how far a run takes each node, as --until names it.
type upgradeStep string

const (
	// untilStage stops once the node's image is staged: its store written, its config checked by
	// the image's own checker and kept, its UKI on the ESP under a name the boot loader does not
	// boot.
	untilStage upgradeStep = "stage"
	// untilActivate stops once the image boots next.
	untilActivate upgradeStep = "activate"
	// untilReboot reboots the node into the image, held by its flavor, and waits until it is
	// healthy.
	untilReboot upgradeStep = "reboot"
)

// upgradeOptions are how a run upgrades, as its flags give it.
type upgradeOptions struct {
	until upgradeStep
	// recovery recovers named nodes without cluster rollout checks or flavor coordination.
	recovery bool
	// retryFailed installs the image again on nodes that fell back from it; each node is upgraded
	// once per run, so a second fall back stops the run.
	retryFailed    bool
	maxUnavailable int
	// passwordFile holds the password of nodes whose fallback is a password, which the config's new
	// encrypted volumes are enrolled with.
	passwordFile string
}

type upgradeFlags struct {
	upgradeOptions
	node  nodeFlags
	image string
	// pools are --pool's values, POOL=IMAGE.
	pools          []string
	diff, rollback bool
	options        optionFlags
	run            runFlags
	timeout        time.Duration
	// resume continues the cluster's unfinished run; changed reports whether a flag was given.
	resume  bool
	changed func(string) bool
}

func (a *app) upgradeCommand() *cobra.Command {
	f := upgradeFlags{upgradeOptions: upgradeOptions{until: untilReboot}}
	cmd := a.command(&cobra.Command{
		Use:         "upgrade [<node>...]",
		Short:       "Install new images on the cluster's nodes, or boot their previous ones again",
		Long:        upgradeLong,
		Example:     upgradeExample,
		Args:        cobra.ArbitraryArgs,
		Annotations: flavor.Meta{Credentials: flavor.Operator, Confirms: upgradeConfirms}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.upgrade(ctx, f, pos) })
	cli.Details(cmd, upgradeDetails)
	fs := cmd.Flags()
	f.node.RegisterClient(fs)
	f.node.RegisterRuns(fs)
	fs.Lookup("address").Usage = nodeAddressesUsage
	fs.StringVar(&f.image, "image", "", "image to install on the nodes running an image of its name, or on the nodes named whatever they run: a raw image with repart-output.json next to it, or an image directory (default the image each node's pool names)")
	fs.StringArrayVar(&f.pools, "pool", nil, "POOL=IMAGE: the image the nodes of a pool upgrade to, as --image takes one; may be repeated")
	fs.IntVar(&f.maxUnavailable, "max-unavailable", 1, "how many nodes upgrade at once after the nodes that act for the others, the coordinators, which upgrade one at a time")
	f.options = a.registerOptions(fs, flavor.Options.UpgradeOptions)
	f.run.register(fs)
	fs.Var(cli.Enum(&f.until, "step", untilStage, untilActivate, untilReboot), "until", "how far each node gets: stage installs its image and leaves it staged, which chalkctl node activate makes boot next, with the same --image when the run had one; activate makes it boot next, which chalkctl node reboot boots; reboot holds and reboots the node and waits until it is healthy")
	fs.BoolVar(&f.recovery, "recover", false, "recover explicitly named nodes without cluster version checks, quorum checks or flavor holds; still validate the image and config and wait for a healthy boot")
	fs.BoolVar(&f.retryFailed, "retry-failed", false, "install an image again, once, on nodes that fell back from it")
	fs.BoolVar(&f.rollback, "rollback", false, "boot the image the nodes ran before their last upgrade again, which their inactive slots still hold, instead of installing an image")
	fs.DurationVar(&f.timeout, "timeout", 30*time.Minute, "how long to wait for each node to come back healthy and for its flavor's hold")
	registerPasswordFile(fs, &f.passwordFile)
	fs.BoolVar(&f.diff, "diff", false, "print what each node's config changes against the config of the image it runs, document by document and field by field, and change nothing; needs the admin role")
	fs.BoolVar(&f.resume, "resume", false, "continue the cluster's unfinished upgrade or rollback with the inputs it recorded: its nodes, images, config versions, flavor options, --until, --max-unavailable, --allow-disruption, --set, --allow-degraded and --max-pause; --timeout may change")
	f.changed = fs.Changed
	return cmd
}

func (a *app) upgrade(ctx context.Context, f upgradeFlags, named []string) error {
	if _, err := f.run.values(); err != nil {
		return err
	}
	if f.resume && len(named) > 0 {
		return cli.Usagef("--resume takes no node: it continues the nodes the run recorded")
	}
	if f.recovery && len(named) == 0 {
		return cli.Usagef("--recover takes the nodes to recover by name")
	}
	if f.maxUnavailable < 1 {
		return cli.Usagef("--max-unavailable must be at least 1")
	}
	pools := map[string]string{}
	for _, v := range f.pools {
		pool, image, ok := strings.Cut(v, "=")
		if !ok || pool == "" || image == "" {
			return cli.Usagef("--pool %q: want POOL=IMAGE", v)
		}
		pools[pool] = image
	}
	if f.timeout <= 0 {
		return cli.Usagef("--timeout must be positive")
	}
	if f.rollback {
		switch {
		case f.image != "":
			return cli.Usagef("--rollback boots the image the nodes ran before; --image goes without it")
		case len(pools) > 0:
			return cli.Usagef("--rollback boots the image the nodes ran before; --pool goes without it")
		case f.diff:
			return cli.Usagef("--rollback delivers no config; --diff goes without it")
		case f.retryFailed:
			return cli.Usagef("--retry-failed goes without --rollback")
		case f.until == untilStage:
			return cli.Usagef("--rollback stages no image: it makes the image the nodes ran before boot next; --until activate stops there")
		}
	}
	if len(pools) > 0 {
		if err := a.poolsRun(ctx, f.node.ClusterFlags, named, pools); err != nil {
			return err
		}
	}
	return a.perCluster(ctx, &f.node.ClusterFlags, named, false, func(named []string) error {
		return a.upgradeCluster(ctx, f, named, pools)
	})
}

// poolsRun refuses a pool --pool names whose cluster the upgrade does not run.
func (a *app) poolsRun(ctx context.Context, f flavor.ClusterFlags, named []string, pools map[string]string) error {
	set, err := a.loadFleet(ctx, f)
	if err != nil || set == nil {
		return err
	}
	chosen, err := chosenClusters(set, f, named)
	if err != nil {
		return err
	}
	for _, pool := range slices.Sorted(maps.Keys(pools)) {
		for _, c := range set.Clusters {
			if slices.ContainsFunc(c.Pools, func(p *fleet.Pool) bool { return p.Name == pool }) && !slices.Contains(chosen, c) {
				return cli.Usagef("--pool %s=…: the pool %s is of cluster %s, which this upgrade does not run", pool, pool, c.Name())
			}
		}
	}
	return nil
}

// upgradeCluster upgrades, or rolls back, the nodes named of the cluster f names, or every node of
// it but the locked ones; pools are the images --pool names by pool.
func (a *app) upgradeCluster(ctx context.Context, f upgradeFlags, named []string, pools map[string]string) error {
	s, err := a.reach(ctx, f.node, soleNode(named), true)
	if err != nil {
		return err
	}
	c, creds := s.cluster, s.creds
	if len(pools) > 0 && c.Partial() {
		return cli.Usagef("--pool names a pool of the fleet documents; pass --fleet")
	}
	// The nodes refuse an upgrade below the operator role, but only once a node is drained.
	if role := creds.role(); !role.Allows(pki.RoleOperator) {
		return fmt.Errorf("upgrade needs the %s role; the %s role may not upgrade nodes", pki.RoleOperator, roleLabel(role))
	}
	// --resume runs the planning below with the inputs the run recorded, under the run lock.
	var (
		resumed *engine.Record
		store   *engine.FileStore
	)
	options := f.options.get()
	if f.resume {
		refused := slices.Concat([]string{"image", "pool", "max-unavailable", "until", "recover", "retry-failed", "rollback", "diff"}, runFlagNames, f.options.names)
		if store, resumed, err = a.resumable(s, f.node.NodeFlags, "upgrade", []engine.Kind{engine.KindUpgrade, engine.KindRollback}, f.changed, refused...); err != nil {
			return err
		}
		defer store.Close()
		in := resumed.Inputs
		named, f.image, f.until, f.maxUnavailable = in.Nodes, in.Image, upgradeStep(in.Until), max(in.MaxUnavailable, 1)
		f.recovery, f.retryFailed, f.rollback = in.Recover, in.RetryFailed, resumed.Kind == engine.KindRollback
		f.timeout, options = recordedTimeout(resumed, f.changed, f.timeout), in.Options
	}
	var img *diskImage
	if f.image != "" {
		if img, err = openImage(ctx, a.sdk, f.image, false, a.stderr); err != nil {
			return err
		}
		defer img.Close()
	} else if c.Partial() && !f.rollback {
		return errors.New("without --image each node gets the image its pool names, which needs fleet documents; pass --image, or --fleet")
	}
	poolImages := map[string]*diskImage{}
	for _, pool := range slices.Sorted(maps.Keys(pools)) {
		if !slices.ContainsFunc(c.fc.Pools, func(p *fleet.Pool) bool { return p.Name == pool }) {
			if slices.ContainsFunc(c.set.Clusters, func(o *fleet.Cluster) bool {
				return slices.ContainsFunc(o.Pools, func(p *fleet.Pool) bool { return p.Name == pool })
			}) {
				// A pool of another cluster of the run, as poolsRun checked, gets its image in
				// that cluster's run.
				continue
			}
			var names []string
			for _, p := range c.fc.Pools {
				names = append(names, p.Name)
			}
			return cli.Usagef("--pool %s=…: the cluster %s has no pool %s; its pools are %s", pool, c.name, pool, strs.And(names))
		}
		pimg, err := openImage(ctx, a.sdk, pools[pool], false, a.stderr)
		if err != nil {
			return err
		}
		defer pimg.Close()
		if err := c.sameImageFlavor("--pool "+pool+"="+pools[pool], pimg); err != nil {
			return err
		}
		poolImages[pool] = pimg
	}
	out := &printer{w: a.stdout}
	r := &upgradeRun{
		a: a, reach: s, out: out,
		upgradeOptions: f.upgradeOptions, flags: f.node.NodeFlags,
		images: map[string]*diskImage{}, role: creds.role(), rollback: f.rollback,
		confirm: len(named) == 0 && !c.Partial() && f.until != untilStage,
		store:   store, poolImages: poolImages,
	}
	r.live = a.deliveryFront(applyConfigFlags{node: f.node, passwordFile: f.passwordFile}, s, out)
	r.e = a.engine(s, r, out)
	r.live.Options.Patches = r.e.Patches
	if f.recovery {
		r.out.say("recover: skipping cluster version checks and flavor coordination; nodes are not held or released; image and config validation and boot health checks still apply")
	}
	req := engine.Request{
		Kind: engine.KindUpgrade, Until: engine.Until(f.until), MaxUnavailable: f.maxUnavailable,
		Recover: f.recovery, RetryFailed: f.retryFailed, Timeout: f.timeout, Options: options,
		All: s.names(), Named: named, Image: f.image, Command: commandLine(), Resume: resumed,
	}
	if err := f.run.apply(&req, resumed); err != nil {
		return err
	}
	if f.rollback {
		req.Kind, req.Nodes = engine.KindRollback, named
		rec, err := r.e.Plan(ctx, req)
		if err != nil {
			return err
		}
		return r.run(ctx, rec)
	}
	defer r.closeImages()
	if req.Nodes, req.Observed, err = r.find(ctx, named, img); err != nil {
		return err
	}
	// No node is drained or sent an image that declares a material the secrets file lacks.
	for _, name := range slices.Sorted(maps.Keys(r.images)) {
		target := r.images[name]
		if err := a.checkDeclared(c, creds.secrets, target.label(), *target.contract); err != nil {
			return err
		}
	}
	if !f.resume && !f.changed("max-unavailable") {
		req.MaxUnavailable = c.rolloutMaxUnavailable(req.Nodes)
	}
	req.Images = map[string]engine.Image{}
	for name, image := range r.images {
		req.Images[name] = image
	}
	rec, err := r.e.Plan(ctx, req)
	if err != nil {
		return err
	}
	if err := r.chooseConfig(ctx, f.diff); err != nil {
		return err
	}
	if f.diff {
		return r.diff(ctx)
	}
	if err := r.showsConfig(ctx); err != nil {
		return err
	}
	if err := r.checkChanges(ctx); err != nil {
		return err
	}
	if err := r.fallbacks(ctx); err != nil {
		return err
	}
	return r.run(ctx, rec)
}

// chooseConfig decides whether the run delivers the fleet documents' config with the images, which
// only an admin may, and checks it against them before any node is drained. upgrade --diff
// needs the admin role.
func (r *upgradeRun) chooseConfig(ctx context.Context, diff bool) error {
	switch {
	case !r.role.Allows(pki.RoleAdmin) && diff:
		return fmt.Errorf("upgrade --diff compares the config an upgrade delivers, which needs the admin role; the %s role cannot deliver config, so each node gives the image its pending config, else carries its own over", roleLabel(r.role))
	case !r.role.Allows(pki.RoleAdmin):
		// A partial cluster has no fleet documents, so there is no config to withhold, and each
		// node says what it gives the image.
		if !r.reach.cluster.Partial() {
			r.e.Withhold("config not delivered: the %s role cannot deliver config; each node gives the image its pending config, else carries its own over", roleLabel(r.role))
		}
		return nil
	}
	return r.checkConfig(ctx)
}

// withholdDenied withholds the run's config after the node refused to show its config to the
// credentials, which read as admin, so it would refuse config with the upgrade too.
func (r *upgradeRun) withholdDenied(name string) {
	r.e.Withhold("%s refuses to show its config to these credentials; config not delivered, each node gives the image its pending config, else carries its own over", name)
}

// showsConfig asks the first node to get the image for its config, before any password is asked or
// node drained. If it refuses admin-looking credentials, the run withholds config from the start;
// configChanges still withholds should a later node refuse.
func (r *upgradeRun) showsConfig(ctx context.Context) error {
	if r.e.Withheld() {
		return nil
	}
	for _, name := range r.e.Order() {
		if r.e.Delivery(name) == nil {
			continue
		}
		var asked, denied bool
		if err := r.reach.Call(ctx, name, func(conn *client.Conn) error {
			st, err := conn.Status(ctx, &nodev1.StatusRequest{})
			if err != nil {
				return err
			}
			if !r.e.Sends(name, st) {
				return nil
			}
			asked = true
			_, err = slotConfig(ctx, conn, false)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				denied = true
				return nil
			}
			return err
		}); err != nil {
			return err
		}
		if denied {
			r.withholdDenied(name)
		}
		if asked {
			return nil
		}
	}
	return nil
}

// roleLabel names a role in messages, as "the ... role".
func roleLabel(role pki.Role) string {
	if role == "" {
		return "client file's"
	}
	return string(role)
}

// diff prints, for every node to upgrade, what its config changes against the running image's,
// which the new image's slot replaces.
func (r *upgradeRun) diff(ctx context.Context) error {
	r.diffing = true
	for _, name := range slices.Sorted(maps.Keys(r.images)) {
		var denied bool
		if err := r.reach.Call(ctx, name, func(conn *client.Conn) error {
			changes, err := r.configChanges(ctx, conn, name)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				denied = true
				return nil
			}
			if err != nil || changes == nil {
				return err
			}
			r.out.mu.Lock()
			defer r.out.mu.Unlock()
			changes.Write(r.out.w)
			return nil
		}); err != nil {
			return err
		}
		// The credentials read as admin, so the node, not the role, refused.
		if denied {
			return fmt.Errorf("%s refuses to show its config to these credentials; upgrade --diff has nothing to compare the fleet documents' config with", name)
		}
	}
	return nil
}

// configChanges prints what the node's config changes against the running image's and returns the
// changes; none on a partial cluster or when the run withholds config. A node that refuses to show
// its config makes the run withhold it from then on; --diff stops instead.
func (r *upgradeRun) configChanges(ctx context.Context, conn *client.Conn, name string) (deliver.Changes, error) {
	if r.e.Withheld() {
		return nil, nil
	}
	d := r.e.Delivery(name)
	if d == nil {
		r.out.say("%s: no fleet documents to compare the config with; the node gives the image its pending config, else carries its own over", name)
		return nil, nil
	}
	nodeDocs, err := slotConfig(ctx, conn, false)
	if connect.CodeOf(err) == connect.CodePermissionDenied && !r.diffing {
		r.withholdDenied(name)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	changes := deliver.Compare(nodeDocs, config.Redact(d.Documents))
	r.out.say("%s: %s", name, changes.Summary())
	return changes, nil
}

// checkConfig checks each node's config in the fleet documents against its new image before any
// node is drained or sent its image, and keeps it for delivery. Nodes that run the image already
// are checked too. Each node checks the config again; on a partial cluster that is the only check.
func (r *upgradeRun) checkConfig(ctx context.Context) error {
	if r.reach.cluster.Partial() {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(r.images)) {
		ct := *r.images[name].contract
		nc, err := r.reach.cluster.DesiredConfig(name)
		if err != nil {
			return err
		}
		d, err := sdk.Check(ctx, ct, nc.Name, nc.Documents)
		if err != nil {
			return fmt.Errorf("the config of %s: %w", name, err)
		}
		r.a.warnUnpinned(name, d)
		if err := r.e.SetDelivery(name, &d, ""); err != nil {
			return err
		}
	}
	return nil
}

// run says what the run upgrades, asks for the confirmation when no node is named, and runs the
// engine under a new fence.
func (r *upgradeRun) run(ctx context.Context, rec *engine.Record) error {
	for _, g := range r.groups {
		r.out.say("upgrading %s on %s to %s: %s", g.name, g.platform, g.image.Name(), strings.Join(g.nodes, ", "))
	}
	order := r.e.Order()
	if r.rollback {
		r.out.say("rolling back %s to %s: %s", strs.Count(len(order), "node"), statusview.BootImageName(r.e.RollbackTo()), strings.Join(order, ", "))
	}
	if r.confirm && len(order) > 0 {
		if err := r.a.confirm(ctx, fmt.Sprintf("upgrade with no node named changes every node of %s, %s", r.reach.cluster.Name(), strs.Count(len(order), "node")), ""); err != nil {
			return err
		}
	}
	store := r.store
	if store == nil {
		var err error
		if store, err = r.a.openRun(r.reach, r.flags, "upgrade"); err != nil {
			return err
		}
		defer store.Close()
	}
	ctx, err := r.a.startRun(ctx, r.e, rec, r.reach, r.flags.Secrets, store, "upgrade", r.store != nil)
	if err == nil {
		err = r.e.Run(ctx)
	}
	return r.a.runEnded(err, r.e, r.reach, r.flags, "upgrade")
}

// fallbacks asks, before any node is drained, for the fallback secret of each node that gets its
// image, or its config without it, and whose config adds an encrypted volume, one node after the
// other, so passwords are not asked by a batch at once.
func (r *upgradeRun) fallbacks(ctx context.Context) error {
	for _, name := range slices.Sorted(maps.Keys(r.images)) {
		d := r.e.Delivery(name)
		if d == nil || d.Identity.Storage.Fallback == storage.FallbackNone {
			continue
		}
		if err := r.reach.Call(ctx, name, func(conn *client.Conn) error {
			st, err := conn.Status(ctx, &nodev1.StatusRequest{})
			if err != nil {
				return err
			}
			// A node that gets its config without its image needs the secret too.
			if !r.e.Sends(name, st) && !r.e.DeliversLive(name, st) {
				return nil
			}
			t, err := r.reach.target(name)
			if err != nil {
				return err
			}
			secret, err := r.a.fallbackOf(ctx, st, t, d.Identity.Storage, r.passwordFile, "")
			if err != nil {
				return err
			}
			return r.e.SetDelivery(name, d, secret)
		}); err != nil {
			return err
		}
	}
	return nil
}

// checkChanges refuses an upgrade whose config changes what a flavor's constraint bounds, against
// the config the node runs: config apply delivers such a change in the order the constraint
// needs, an upgrade does not. A run that withholds config delivers none, and a node that refuses
// to show its config has the run withhold it.
func (r *upgradeRun) checkChanges(ctx context.Context) error {
	if r.recovery || !r.e.Constrained() {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(r.images)) {
		if r.e.Delivery(name) == nil {
			continue
		}
		var running config.Redacted
		denied := false
		if err := r.reach.Call(ctx, name, func(conn *client.Conn) error {
			var err error
			running, err = slotConfig(ctx, conn, false)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				denied = true
				return nil
			}
			return err
		}); err != nil {
			return err
		}
		if denied {
			r.withholdDenied(name)
			return nil
		}
		change, err := r.e.ConfigChanges(name, running)
		if err != nil {
			return err
		}
		if change != "" {
			return fmt.Errorf("%s: the fleet documents' config changes %s, which an upgrade does not deliver; deliver the config with chalkctl config apply first, which orders the nodes for it, then upgrade", name, change)
		}
	}
	return nil
}
