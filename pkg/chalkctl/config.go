package chalkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config"
	imagecontract "github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/fleet"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/schema"
	"github.com/trevex/chalkos/pkg/sdk"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// imageContract reads the contract of an image directory: its schemas/, its flavor's facts, and
// its orchestration.json and hooks.json when it has them.
func imageContract(flavors sdkflavor.Set, dir string) (sdk.Contract, error) {
	paths, err := filepath.Glob(filepath.Join(dir, imagecontract.SchemasDir, "*.json"))
	if err != nil {
		return sdk.Contract{}, err
	}
	if len(paths) == 0 {
		return sdk.Contract{}, fmt.Errorf("%s has no schemas/; build the image with this version of chalkos", dir)
	}
	image, err := imagecontract.Load(dir)
	if err != nil {
		return sdk.Contract{}, fmt.Errorf("%s: %w", dir, err)
	}
	facts, err := flavors.ContractFacts(func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, name)) })
	if err != nil {
		return sdk.Contract{}, err
	}
	c, err := sdk.NewContract(flavors, image, facts)
	if err != nil {
		return sdk.Contract{}, fmt.Errorf("%s: %w", dir, err)
	}
	for name, to := range map[string]*[]byte{orchestration.File: &c.Orchestration, hook.TableFile: &c.Hooks} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return sdk.Contract{}, err
		}
		*to = data
	}
	c.DescriptorDigest = orchestration.Digest(c.Orchestration, c.Hooks)
	return c, nil
}

// deliveryFor checks a node's config against the image ct describes, as the node would. An image of
// another platform than the node's is an error, since the node translates config for its image's
// platform; the image's name is not compared, as the schemas decide. A config the checks refuse is
// a refusal; a node the fleet documents lack is an error. It returns the documents it checked too,
// with the values of their Secrets resolved.
func (c *cluster) deliveryFor(ctx context.Context, name string, ct sdk.Contract) (sdk.Delivery, []config.Document, error) {
	return c.stageDeliveryFor(ctx, nil, name, ct, nil)
}

// stageDeliveryFor is deliveryFor of the config a run's stage gives the node: with patches, the
// documents the node runs, read on conn, with the patches merged in, as
// engine.IntermediateDocuments makes them.
func (c *cluster) stageDeliveryFor(ctx context.Context, conn *client.Conn, name string, ct sdk.Contract, patches []orchestration.StagePatch) (sdk.Delivery, []config.Document, error) {
	if err := c.samePlatform(name, ct.Platform); err != nil {
		return sdk.Delivery{}, nil, err
	}
	nc, err := c.desiredConfig(name)
	if err != nil {
		return sdk.Delivery{}, nil, err
	}
	docs := nc.Documents
	if len(patches) > 0 {
		running, err := slotConfig(ctx, conn, false)
		if err != nil {
			return sdk.Delivery{}, nil, flavor.Named(name, err)
		}
		if docs, err = engine.IntermediateDocuments(running, nc.Documents, patches); err != nil {
			return sdk.Delivery{}, nil, &flavor.NodeError{Node: name, Err: fmt.Errorf("the config of %s's stage: %w", name, err), Named: true, Refused: true}
		}
	}
	d, err := sdk.Check(ctx, ct, nc.Name, docs)
	if err != nil {
		return sdk.Delivery{}, nil, &flavor.NodeError{Node: name, Err: fmt.Errorf("the config of %s: %w", name, err), Named: true, Refused: true}
	}
	return d, docs, nil
}

// imageContractOf is the contract of the node's image in the fleet documents, read once.
func (c *cluster) imageContractOf(name string) (sdk.Contract, error) {
	c.mu.Lock()
	ct, ok := c.contracts[name]
	c.mu.Unlock()
	if ok {
		return ct, nil
	}
	nc, md, err := c.image(name)
	if err != nil {
		return sdk.Contract{}, err
	}
	if err := c.sameFlavor(nc, md); err != nil {
		return sdk.Contract{}, err
	}
	ct, err = fleetContract(c.flavors, nc, md.Platform)
	if err != nil {
		return sdk.Contract{}, err
	}
	c.cache.remember(fleet.ImageSource{Directory: nc.ImageDir, OCI: nc.ImageOCI}, ct)
	c.mu.Lock()
	c.contracts[name] = ct
	c.mu.Unlock()
	return ct, nil
}

// sameFlavor refuses an image of a pool whose flavor is not its cluster's: the flavor its
// metadata.json names.
func (c *cluster) sameFlavor(nc *fleet.NodeConfig, md schema.Metadata) error {
	if c.Partial() || md.Flavor == c.fc.Spec.Flavor {
		return nil
	}
	return fmt.Errorf("Cluster %s: the image %s of StaticMachinePool %s carries the flavor %s, not %s; every image of a cluster carries the cluster's flavor",
		c.name, nc.ImageName, nc.Pool, cmp.Or(md.Flavor, "none"), cmp.Or(c.fc.Spec.Flavor, "none"))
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
	if md.Flavor == c.fc.Spec.Flavor {
		return nil
	}
	return fmt.Errorf("Cluster %s: %s carries the flavor %s, not %s; every image of a cluster carries the cluster's flavor",
		c.name, flag, cmp.Or(md.Flavor, "none"), cmp.Or(c.fc.Spec.Flavor, "none"))
}

// fleetContract is the contract of a node's image in the fleet documents, built for platform: that
// of its directory, or of the contract layer of its image in a registry.
func fleetContract(flavors sdkflavor.Set, nc *fleet.NodeConfig, platform string) (sdk.Contract, error) {
	var c sdk.Contract
	var err error
	if nc.ImageOCI == "" {
		c, err = imageContract(flavors, nc.ImageDir)
	} else {
		c, err = registryContract(flavors, nc)
	}
	c.Platform = platform
	return c, err
}

// registryContract is the contract of the contract layer of a node's image in a registry.
func registryContract(flavors sdkflavor.Set, nc *fleet.NodeConfig) (sdk.Contract, error) {
	a, err := nc.Artifact()
	if err != nil {
		return sdk.Contract{}, err
	}
	return sdk.ArtifactContract(flavors, a)
}

// warnUnpinned prints the image references of the node's config that name a tag but no digest,
// which every command that checks or delivers config warns about.
func (a *app) warnUnpinned(name string, d sdk.Delivery) {
	for _, w := range d.Unpinned {
		fmt.Fprintf(a.stderr, "chalkctl: warning: %s: %s\n", name, w)
	}
}
