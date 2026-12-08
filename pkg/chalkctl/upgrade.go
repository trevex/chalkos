package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// upgradeRun is chalkctl upgrade's run of deliver.Upgrade: it says what the run upgrades, asks
// for the confirmation and runs the engine under a new fence.
type upgradeRun struct {
	a *app
	// reach reaches the cluster's nodes, and out prints the run's lines.
	reach nodeSet
	out   *printer
	u     *deliver.Upgrade
	e     *engine.Engine
	flags flavor.NodeFlags
	// rollback is set for upgrade --rollback, which boots the nodes' previous image.
	rollback bool
	// confirm asks before the run changes the first node, as a run that names no node takes every
	// node of the fleet documents.
	confirm bool
	// store holds the run lock already for upgrade --resume, which continues its run.
	store *engine.FileStore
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
		return fmt.Errorf("upgrade needs the %s role; the %s role may not upgrade nodes", pki.RoleOperator, deliver.RoleLabel(role))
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
	poolImages := map[string]deliver.Given{}
	for _, pool := range slices.Sorted(maps.Keys(pools)) {
		if !slices.ContainsFunc(c.Fleet().Pools, func(p *fleet.Pool) bool { return p.Name == pool }) {
			if slices.ContainsFunc(c.set.Clusters, func(o *fleet.Cluster) bool {
				return slices.ContainsFunc(o.Pools, func(p *fleet.Pool) bool { return p.Name == pool })
			}) {
				// A pool of another cluster of the run, as poolsRun checked, gets its image in
				// that cluster's run.
				continue
			}
			var names []string
			for _, p := range c.Fleet().Pools {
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
	u := &deliver.Upgrade{
		Live:    a.deliveryFront(applyConfigFlags{node: f.node, passwordFile: f.passwordFile}, s, out),
		Cluster: c.Cluster, Nodes: s, Output: a.deliveryOutput(out),
		Sent: func(name string, total uint64) func(uint64) {
			return a.sendProgress(out.say, name, total)
		},
		Fallback: a.fallbackGiver(s, f.passwordFile),
		Role:     creds.role(), Recovery: f.recovery, Pools: poolImages,
		CheckGiven: func(g deliver.Given) error {
			img, ok := g.(*diskImage)
			if !ok {
				// chalkctl gives only the disk images --image opens, whose metadata.json names
				// their flavor.
				return fmt.Errorf("--image: %s is no image directory; chalkctl checks the flavor of an image directory only", g.Label())
			}
			return c.sameImageFlavor("--image "+img.path, img)
		},
		Open: func(ctx context.Context, node, dir string) (deliver.Image, error) {
			img, err := openImage(ctx, c.flavors, dir, false, a.stderr)
			if err != nil {
				return nil, err
			}
			if err := c.sameBuild(node, img); err != nil {
				img.Close()
				return nil, err
			}
			return img, nil
		},
	}
	if img != nil {
		u.Given = img
	}
	r := &upgradeRun{
		a: a, reach: s, out: out, u: u, flags: f.node.NodeFlags, rollback: f.rollback,
		confirm: len(named) == 0 && !c.Partial() && f.until != untilStage, store: store,
	}
	r.e = a.engine(s, u, out)
	u.Engine, u.Live.Options.Patches = r.e, r.e.Patches
	if f.recovery {
		out.say("recover: skipping cluster version checks and flavor coordination; nodes are not held or released; image and config validation and boot health checks still apply")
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
	defer u.Close()
	candidates := named
	if len(candidates) == 0 {
		if c.Partial() {
			candidates = s.names()
		} else {
			candidates = a.unlocked(c, "upgrade it")
		}
	}
	if req.Nodes, req.Observed, err = u.Find(ctx, named, candidates); err != nil {
		return err
	}
	// No node is drained or sent an image that declares a material the secrets file lacks.
	images := u.Images()
	for _, name := range slices.Sorted(maps.Keys(images)) {
		target := images[name]
		if err := a.checkDeclared(c, creds.secrets, target.Label(), target.Contract()); err != nil {
			return err
		}
	}
	if !f.resume && !f.changed("max-unavailable") {
		req.MaxUnavailable = c.rolloutMaxUnavailable(req.Nodes)
	}
	req.Images = map[string]engine.Image{}
	for name, image := range images {
		req.Images[name] = image
	}
	rec, err := r.e.Plan(ctx, req)
	if err != nil {
		return err
	}
	if err := u.ChooseConfig(ctx, f.diff); err != nil {
		return err
	}
	if f.diff {
		return u.Diff(ctx)
	}
	if err := u.ShowsConfig(ctx); err != nil {
		return err
	}
	if err := u.CheckChanges(ctx); err != nil {
		return err
	}
	if err := u.Fallbacks(ctx); err != nil {
		return err
	}
	return r.run(ctx, rec)
}

// run says what the run upgrades, asks for the confirmation when no node is named, and runs the
// engine under a new fence.
func (r *upgradeRun) run(ctx context.Context, rec *engine.Record) error {
	for _, g := range r.u.Groups() {
		r.out.say("upgrading %s on %s to %s: %s", g.Name, g.Platform, g.Image.Name(), strings.Join(g.Nodes, ", "))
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
