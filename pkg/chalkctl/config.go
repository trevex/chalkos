package chalkctl

import (
	"cmp"
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// imageContract reads the contract of an image directory, as sdk.DirectoryContract does.
func imageContract(flavors sdkflavor.Set, dir string) (sdk.Contract, error) {
	return sdk.DirectoryContract(flavors, dir)
}

// sameImageFlavor refuses an image a flag names, as flag gives it, such as "--pool w=./image",
// when it carries another flavor than the cluster's Cluster document declares: the flavor the
// metadata.json beside its raw image names. A partial cluster has no flavor to compare.
func (c *cluster) sameImageFlavor(flag string, img *diskImage) error {
	if c.Partial() {
		return nil
	}
	md, err := schema.ReadMetadata(img.dir())
	if err != nil {
		return fmt.Errorf("%s: %w; the image's metadata.json names its flavor", flag, err)
	}
	if md.Flavor == c.Fleet().Spec.Flavor {
		return nil
	}
	return fmt.Errorf("Cluster %s: %s carries the flavor %s, not %s; every image of a cluster carries the cluster's flavor",
		c.name, flag, cmp.Or(md.Flavor, "none"), cmp.Or(c.Fleet().Spec.Flavor, "none"))
}

// warnUnpinned prints the image references of the node's config that name a tag but no digest,
// which every command that checks or delivers config warns about.
func (a *app) warnUnpinned(name string, d sdk.Delivery) {
	for _, w := range d.Unpinned {
		fmt.Fprintf(a.stderr, "chalkctl: warning: %s: %s\n", name, w)
	}
}
