package deliver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// Upgrade is the front end of an engine upgrade of a cluster's nodes to the fleet documents'
// images, chalkctl upgrade's: it chooses the nodes and the image each gets, decides whether the
// run delivers config, gets fallback secrets, and says what the config changes as the engine
// stages each node's image. Set its fields before Find; Engine is the engine whose front end it
// is.
type Upgrade struct {
	// Live delivers config alone to the image a node runs, as a stage of the run's plan gives it.
	Live    *Front
	Cluster *Cluster
	Engine  *engine.Engine
	// Nodes reaches the cluster's nodes.
	Nodes  flavor.Nodes
	Output Output
	// Sent reports how much of an image the engine sent a node; nil reports nothing.
	Sent func(node string, total uint64) func(sent uint64)
	// Fallback gives the fallback secret of a node whose config adds an encrypted volume.
	Fallback Fallback
	// Role is the role of the credentials the run calls with. Below admin a node accepts no
	// config with an upgrade, so the run withholds config, and each node gives the image its
	// pending config, else carries its own over.
	Role pki.Role
	// Recovery recovers the nodes named without the cluster's rollout checks or flavor
	// coordination.
	Recovery bool
	// Given is the image every node gets, nil for each its pool's; Pools are the images the nodes
	// of a pool get, by pool, in place of Given.
	Given Given
	Pools map[string]Given
	// CheckGiven refuses Given for the cluster, as an image of another flavor; nil refuses none.
	CheckGiven func(img Given) error
	// Open opens the image directory dir of the fleet documents, the image of node's pool, and
	// refuses one whose build is not the one the directory names. Nil refuses image directories,
	// which a controller does not read.
	Open func(ctx context.Context, node, dir string) (Image, error)

	// images are the images the nodes get, by node, and groups the same nodes by the image.
	images map[string]Image
	groups []*Group
	// diffing is set for Diff, which changes nothing.
	diffing bool
}

var _ engine.FrontEnd = (*Upgrade)(nil)

// Group is the nodes that get one image: Given, an image of Pools, or the image the fleet
// documents give their pool.
type Group struct {
	Name, Platform string
	Nodes          []string
	Image          Image
	// key tells groups apart: the image directory, the reference of an image in a registry, the
	// pool of an image of Pools, or empty for Given; dir is the image directory Open opens.
	key, dir string
}

// BeforeStage says what the node's config changes, as configChanges does.
func (u *Upgrade) BeforeStage(ctx context.Context, conn *client.Conn, name string) error {
	_, err := u.configChanges(ctx, conn, name)
	return err
}

// Version is Live's: Version, Delivery, Applied and Finish deliver config alone, as a stage of the
// run's plan gives it on the image a node runs, as Live does.
func (u *Upgrade) Version(ctx context.Context, conn *client.Conn, name string) (string, error) {
	return u.Live.Version(ctx, conn, name)
}

func (u *Upgrade) Delivery(ctx context.Context, conn *client.Conn, name string, try time.Duration) (*nodev1.ApplyConfigRequest, engine.DeliveredConfig, error) {
	return u.Live.Delivery(ctx, conn, name, try)
}

func (u *Upgrade) Applied(name string, resp *nodev1.ApplyConfigResponse) { u.Live.Applied(name, resp) }

func (u *Upgrade) Finish(ctx context.Context, name string, err error) error {
	return u.Live.Finish(ctx, name, err)
}

// Progress reports how much of an image the engine sent, through Sent.
func (u *Upgrade) Progress(name string, total uint64) func(uint64) {
	if u.Sent == nil {
		return nil
	}
	return u.Sent(name, total)
}

// Images are the images Find chose, by node.
func (u *Upgrade) Images() map[string]Image { return u.images }

// Groups are the nodes Find chose, grouped by the image they get, in key order.
func (u *Upgrade) Groups() []*Group { return u.groups }

// Close closes the images Find opened from the fleet documents' image directories.
func (u *Upgrade) Close() {
	for _, g := range u.groups {
		if g.dir != "" && g.Image != nil {
			g.Image.Close()
		}
	}
}

// Find picks the nodes to upgrade of candidates, which are the nodes named, or every node to
// upgrade when none is named, and groups them by the image they get. It asks every candidate what
// it runs before any node is sent anything.
//   - With Given and no node named, only the nodes running an image of its name, and the nodes
//     of the pools Pools names.
//   - A node of a pool of Pools gets that image. Without Given each node gets its pool's. A node
//     whose platform differs from its pool's image stops the run.
//   - With Given, a node on another platform is skipped and named, or stops the run when named.
//   - A node may get an image of another name than the one it runs, which Find says. The node
//     checks its config against the image before the image becomes the next boot.
//
// It opens the image of each group from its directory with Open, and returns the nodes to
// upgrade and what it read of every node it asked. Called again, it closes the images it opened
// and chooses afresh.
func (u *Upgrade) Find(ctx context.Context, named, candidates []string) (nodes []string, observed map[string]engine.Observation, err error) {
	c := u.Cluster
	if len(candidates) == 0 && c.Partial() {
		return nil, nil, errors.New("without fleet documents, give each node's address with --address NODE=ADDR")
	}
	// A Find again starts over: it closes what the last opened and chooses afresh.
	u.Close()
	u.images, u.groups = map[string]Image{}, nil
	groups := map[string]*Group{}
	// built is the platform the skipped nodes' image is built for: Given's, else that of the
	// image of Pools that skipped them.
	var skipped []string
	var built string
	skip := func(name, platform string, img Given) error {
		if len(named) > 0 {
			return fmt.Errorf("%s runs on %s; the image is built for %s", name, platform, img.Platform())
		}
		skipped = append(skipped, fmt.Sprintf("%s (%s)", name, platform))
		if u.Given != nil {
			built = u.Given.Platform()
		} else {
			built = img.Platform()
		}
		return nil
	}
	// The coordinators a partial cluster has are known by asking them.
	observed = map[string]engine.Observation{}
	for _, name := range candidates {
		if err := c.Node(name); err != nil {
			return nil, nil, err
		}
		o, err := u.Engine.Observe(ctx, name, !u.Recovery)
		if err != nil {
			return nil, nil, err
		}
		info, st := o.Info, o.Status
		observed[name] = o
		// Without Given a node gets its pool's image, which must be built for the platform it
		// runs.
		if u.Given == nil {
			if err := c.SamePlatform(name, info.Platform); err != nil {
				return nil, nil, err
			}
		}
		img, pool := u.imageOf(name)
		if img != nil && len(named) == 0 && pool == "" && info.Image != img.ImageName() {
			continue
		}
		if img != nil && info.Platform != img.Platform() {
			if err := skip(name, info.Platform, img); err != nil {
				return nil, nil, err
			}
			continue
		}
		g, err := u.groupOf(name, img, pool)
		if err != nil {
			return nil, nil, err
		}
		if groups[g.key] == nil {
			groups[g.key] = g
		}
		g = groups[g.key]
		// The node refuses an upgrade while a config is on trial.
		if err := engine.TrialOpen(name, st); err != nil {
			return nil, nil, err
		}
		nodes = append(nodes, name)
		if info.Image != "" && info.Image != g.Name {
			u.Output.say("%s runs the image %s; it gets %s", name, info.Image, g.Name)
		}
		g.Nodes = append(g.Nodes, name)
	}
	if len(skipped) > 0 {
		u.Output.say("skipping %s: the image is built for %s", strings.Join(skipped, ", "), built)
	}
	if len(nodes) == 0 {
		if u.Given != nil {
			return nil, nil, fmt.Errorf("the cluster has no node running the image %s", u.Given.ImageName())
		}
		return nil, nil, errors.New("the cluster has no node to upgrade")
	}
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		u.groups = append(u.groups, groups[key])
	}
	for _, g := range u.groups {
		if g.Image == nil {
			if u.Open == nil {
				return nil, nil, fmt.Errorf("the image %s of %s is the directory %s, which only chalkctl reads; push it to a registry", g.Name, g.Nodes[0], g.dir)
			}
			if g.Image, err = u.Open(ctx, g.Nodes[0], g.dir); err != nil {
				return nil, nil, err
			}
		}
		for _, name := range g.Nodes {
			u.images[name] = g.Image
		}
	}
	return nodes, observed, nil
}

// imageOf is the image the node gets when it is given one: that of Pools for its pool, and the
// pool, else Given.
func (u *Upgrade) imageOf(name string) (Given, string) {
	if u.Cluster.Partial() {
		return u.Given, ""
	}
	if p := u.Cluster.Fleet().Pool(name); p != nil && u.Pools[p.Name] != nil {
		return u.Pools[p.Name], p.Name
	}
	return u.Given, ""
}

// groupOf is the group of the image a node gets: the image given, of Pools for the pool when pool
// is set, or the one its pool names: from its directory, or from a registry, which the node
// pulls.
func (u *Upgrade) groupOf(name string, img Given, pool string) (*Group, error) {
	if img != nil {
		// An image of Pools was checked when it was opened.
		if pool == "" && u.CheckGiven != nil {
			if err := u.CheckGiven(img); err != nil {
				return nil, err
			}
		}
		return &Group{key: pool, Name: img.ImageName(), Platform: img.Platform(), Image: img}, nil
	}
	nc, md, err := u.Cluster.Image(name)
	if err != nil {
		return nil, err
	}
	if err := u.Cluster.SameFlavor(nc, md); err != nil {
		return nil, err
	}
	if nc.ImageOCI != "" {
		img, err := OpenRegistryImage(u.Cluster.Flavors(), nc, false)
		if err != nil {
			return nil, err
		}
		return &Group{key: img.reference, Name: md.Name, Platform: md.Platform, Image: img}, nil
	}
	return &Group{key: nc.ImageDir, dir: nc.ImageDir, Name: md.Name, Platform: md.Platform}, nil
}

// ChooseConfig decides whether the run delivers the fleet documents' config with the images,
// which only an admin may, and checks it against them before any node is drained. A diff needs
// the admin role.
func (u *Upgrade) ChooseConfig(ctx context.Context, diff bool) error {
	switch {
	case !u.Role.Allows(pki.RoleAdmin) && diff:
		return fmt.Errorf("upgrade --diff compares the config an upgrade delivers, which needs the admin role; the %s role cannot deliver config, so each node gives the image its pending config, else carries its own over", RoleLabel(u.Role))
	case !u.Role.Allows(pki.RoleAdmin):
		// A partial cluster has no fleet documents, so there is no config to withhold, and each
		// node says what it gives the image.
		if !u.Cluster.Partial() {
			u.Engine.Withhold("config not delivered: the %s role cannot deliver config; each node gives the image its pending config, else carries its own over", RoleLabel(u.Role))
		}
		return nil
	}
	return u.checkConfig(ctx)
}

// withholdDenied withholds the run's config after the node refused to show its config to the
// credentials, which read as admin, so it would refuse config with the upgrade too.
func (u *Upgrade) withholdDenied(name string) {
	u.Engine.Withhold("%s refuses to show its config to these credentials; config not delivered, each node gives the image its pending config, else carries its own over", name)
}

// ShowsConfig asks the first node to get the image for its config, before any password is asked
// or node drained. If it refuses admin-looking credentials, the run withholds config from the
// start; configChanges still withholds should a later node refuse.
func (u *Upgrade) ShowsConfig(ctx context.Context) error {
	if u.Engine.Withheld() {
		return nil
	}
	for _, name := range u.Engine.Order() {
		if u.Engine.Delivery(name) == nil {
			continue
		}
		var asked, denied bool
		if err := u.Nodes.Call(ctx, name, func(conn *client.Conn) error {
			st, err := conn.Status(ctx, &nodev1.StatusRequest{})
			if err != nil {
				return err
			}
			if !u.Engine.Sends(name, st) {
				return nil
			}
			asked = true
			_, err = sdk.SlotConfig(ctx, conn, false)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				denied = true
				return nil
			}
			return err
		}); err != nil {
			return err
		}
		if denied {
			u.withholdDenied(name)
		}
		if asked {
			return nil
		}
	}
	return nil
}

// RoleLabel names a role in messages, as "the ... role".
func RoleLabel(role pki.Role) string {
	if role == "" {
		return "client file's"
	}
	return string(role)
}

// Diff shows, for every node to upgrade, what its config changes against the running image's,
// which the new image's slot replaces, and changes nothing.
func (u *Upgrade) Diff(ctx context.Context) error {
	u.diffing = true
	for _, name := range slices.Sorted(maps.Keys(u.images)) {
		var denied bool
		if err := u.Nodes.Call(ctx, name, func(conn *client.Conn) error {
			changes, err := u.configChanges(ctx, conn, name)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				denied = true
				return nil
			}
			if err != nil || changes == nil {
				return err
			}
			u.Output.diff(name, changes)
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

// configChanges says what the node's config changes against the running image's and returns the
// changes; none on a partial cluster or when the run withholds config. A node that refuses to
// show its config makes the run withhold it from then on; Diff stops instead.
func (u *Upgrade) configChanges(ctx context.Context, conn *client.Conn, name string) (Changes, error) {
	if u.Engine.Withheld() {
		return nil, nil
	}
	d := u.Engine.Delivery(name)
	if d == nil {
		u.Output.say("%s: no fleet documents to compare the config with; the node gives the image its pending config, else carries its own over", name)
		return nil, nil
	}
	nodeDocs, err := sdk.SlotConfig(ctx, conn, false)
	if connect.CodeOf(err) == connect.CodePermissionDenied && !u.diffing {
		u.withholdDenied(name)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	changes := Compare(nodeDocs, config.Redact(d.Documents))
	u.Output.say("%s: %s", name, changes.Summary())
	return changes, nil
}

// checkConfig checks each node's config in the fleet documents against its new image before any
// node is drained or sent its image, and keeps it for delivery. Nodes that run the image already
// are checked too. Each node checks the config again; on a partial cluster that is the only check.
func (u *Upgrade) checkConfig(ctx context.Context) error {
	if u.Cluster.Partial() {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(u.images)) {
		ct := u.images[name].Contract()
		nc, err := u.Cluster.DesiredConfig(name)
		if err != nil {
			return err
		}
		d, err := sdk.Check(ctx, ct, nc.Name, nc.Documents)
		if err != nil {
			return fmt.Errorf("the config of %s: %w", name, err)
		}
		for _, w := range d.Unpinned {
			u.Output.warn("%s: %s", name, w)
		}
		if err := u.Engine.SetDelivery(name, &d, ""); err != nil {
			return err
		}
	}
	return nil
}

// Fallbacks gets, before any node is drained, the fallback secret of each node that gets its
// image, or its config without it, and whose config adds an encrypted volume, one node after the
// other, so passwords are not asked by a batch at once.
func (u *Upgrade) Fallbacks(ctx context.Context) error {
	for _, name := range slices.Sorted(maps.Keys(u.images)) {
		d := u.Engine.Delivery(name)
		if d == nil || d.Identity.Storage.Fallback == storage.FallbackNone {
			continue
		}
		if err := u.Nodes.Call(ctx, name, func(conn *client.Conn) error {
			st, err := conn.Status(ctx, &nodev1.StatusRequest{})
			if err != nil {
				return err
			}
			// A node that gets its config without its image needs the secret too.
			if !u.Engine.Sends(name, st) && !u.Engine.DeliversLive(name, st) {
				return nil
			}
			secret, err := fallbackOf(ctx, u.Fallback, st, name, d.Identity.Storage)
			if err != nil {
				return err
			}
			return u.Engine.SetDelivery(name, d, secret)
		}); err != nil {
			return err
		}
	}
	return nil
}

// CheckChanges refuses an upgrade whose config changes what a flavor's constraint bounds, against
// the config the node runs: a delivery of config alone delivers such a change in the order the
// constraint needs, an upgrade does not. A run that withholds config delivers none, and a node
// that refuses to show its config has the run withhold it.
func (u *Upgrade) CheckChanges(ctx context.Context) error {
	if u.Recovery || !u.Engine.Constrained() {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(u.images)) {
		if u.Engine.Delivery(name) == nil {
			continue
		}
		var running config.Redacted
		denied := false
		if err := u.Nodes.Call(ctx, name, func(conn *client.Conn) error {
			var err error
			running, err = sdk.SlotConfig(ctx, conn, false)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				denied = true
				return nil
			}
			return err
		}); err != nil {
			return err
		}
		if denied {
			u.withholdDenied(name)
			return nil
		}
		change, err := u.Engine.ConfigChanges(name, running)
		if err != nil {
			return err
		}
		if change != "" {
			return fmt.Errorf("%s: the fleet documents' config changes %s, which an upgrade does not deliver; deliver the config with chalkctl config apply first, which orders the nodes for it, then upgrade", name, change)
		}
	}
	return nil
}
