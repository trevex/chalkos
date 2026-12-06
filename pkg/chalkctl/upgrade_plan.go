package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// upgradeGroup is the nodes that get one image: the image given, or the one an image directory of
// the fleet documents holds.
type upgradeGroup struct {
	// key tells groups apart: the image directory, the reference by digest of an image in a
	// registry, the pool of an image --pool names, or empty for the image --image names.
	key, dir       string
	name, platform string
	nodes          []string
	image          *diskImage
}

// closeImages closes the images find opened from the groups' directories.
func (r *upgradeRun) closeImages() {
	for _, g := range r.groups {
		if g.dir != "" && g.image != nil {
			g.image.Close()
		}
	}
}

// find picks the nodes to upgrade and groups them by the image they get. It asks every node what
// it runs before any node is sent anything.
//   - The nodes are those named, else every node of the cluster but the locked ones, else every
//     node --address names. With an image and no nodes named, only those running an image of its
//     name, and the nodes of the pools --pool names.
//   - A node of a pool --pool names gets that image. Without an image each node gets its pool's.
//     A node whose platform differs from that image's stops the run.
//   - With an image, a node on another platform is skipped and named, or stops the run when named.
//   - A node may get an image of another name than the one it runs, which is printed. The node
//     checks its config against the image before the image becomes the next boot.
//
// It opens the image of each group from its directory, which must hold the build its
// metadata.json names, and returns the nodes to upgrade and what it read of every node it asked.
func (r *upgradeRun) find(ctx context.Context, named []string, img *diskImage) (nodes []string, observed map[string]engine.Observation, err error) {
	c := r.reach.cluster
	candidates := named
	switch {
	case len(candidates) > 0:
	case c.Partial():
		candidates = r.reach.names()
	default:
		candidates = r.a.unlocked(c, "upgrade it")
	}
	if len(candidates) == 0 && c.Partial() {
		return nil, nil, errors.New("without fleet documents, give each node's address with --address NODE=ADDR")
	}
	groups := map[string]*upgradeGroup{}
	var skipped []string
	skip := func(name, platform string, img *diskImage) error {
		if len(named) > 0 {
			return fmt.Errorf("%s runs on %s; the image is built for %s", name, platform, img.Info.Platform())
		}
		skipped = append(skipped, fmt.Sprintf("%s (%s)", name, platform))
		return nil
	}
	// The coordinators a partial cluster has are known by asking them.
	observed = map[string]engine.Observation{}
	for _, name := range candidates {
		if err := c.node(name); err != nil {
			return nil, nil, err
		}
		o, err := r.e.Observe(ctx, name, !r.recovery)
		if err != nil {
			return nil, nil, err
		}
		info, st := o.Info, o.Status
		observed[name] = o
		// Without an image a node gets its pool's image, which must be built for the platform it
		// runs.
		if img == nil {
			if err := c.samePlatform(name, info.Platform); err != nil {
				return nil, nil, err
			}
		}
		img, pool := r.imageOf(name, img)
		if img != nil && len(named) == 0 && pool == "" && info.Image != img.Info.Name() {
			continue
		}
		if img != nil && info.Platform != img.Info.Platform() {
			if err := skip(name, info.Platform, img); err != nil {
				return nil, nil, err
			}
			continue
		}
		g, err := r.groupOf(name, img, pool)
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
		if info.Image != "" && info.Image != g.name {
			r.out.say("%s runs the image %s; it gets %s", name, info.Image, g.name)
		}
		g.nodes = append(g.nodes, name)
	}
	if len(skipped) > 0 {
		r.out.say("skipping %s: the image is built for %s", strings.Join(skipped, ", "), img.Info.Platform())
	}
	if len(nodes) == 0 {
		if img != nil {
			return nil, nil, fmt.Errorf("the cluster has no node running the image %s", img.Info.Name())
		}
		return nil, nil, errors.New("the cluster has no node to upgrade")
	}
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		r.groups = append(r.groups, groups[key])
	}
	for _, g := range r.groups {
		if g.image == nil {
			if g.image, err = openImage(ctx, r.reach.cluster.flavors, g.dir, false, r.a.stderr); err != nil {
				return nil, nil, err
			}
			if err := r.reach.cluster.sameBuild(g.nodes[0], g.image); err != nil {
				return nil, nil, err
			}
		}
		for _, name := range g.nodes {
			r.images[name] = g.image
		}
	}
	return nodes, observed, nil
}

// imageOf is the image the node gets when it is given one: that --pool names for its pool, and the
// pool, else img, the one --image names.
func (r *upgradeRun) imageOf(name string, img *diskImage) (*diskImage, string) {
	c := r.reach.cluster
	if c.Partial() {
		return img, ""
	}
	if p := c.fc.Pool(name); p != nil && r.poolImages[p.Name] != nil {
		return r.poolImages[p.Name], p.Name
	}
	return img, ""
}

// groupOf is the group of the image a node gets: the image given, by --pool for the pool when
// pool is set, or the one its pool names: from its directory, or from a registry, which the node
// pulls.
func (r *upgradeRun) groupOf(name string, img *diskImage, pool string) (*upgradeGroup, error) {
	if img != nil {
		// An image --pool names was checked when it was opened.
		if pool == "" {
			if err := r.reach.cluster.sameImageFlavor("--image "+img.path, img); err != nil {
				return nil, err
			}
		}
		return &upgradeGroup{key: pool, name: img.Info.Name(), platform: img.Info.Platform(), image: img}, nil
	}
	nc, md, err := r.reach.cluster.image(name)
	if err != nil {
		return nil, err
	}
	if err := r.reach.cluster.sameFlavor(nc, md); err != nil {
		return nil, err
	}
	if nc.ImageOCI != "" {
		img, err := ociImage(r.reach.cluster.flavors, nc, false)
		if err != nil {
			return nil, err
		}
		return &upgradeGroup{key: img.source.GetOci().GetReference(), name: md.Name, platform: md.Platform, image: img}, nil
	}
	return &upgradeGroup{key: nc.ImageDir, dir: nc.ImageDir, name: md.Name, platform: md.Platform}, nil
}
