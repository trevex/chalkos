package chalkctl

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// cluster is the cluster of the fleet documents chalkctl operates on: deliver.Cluster, which
// reads each node's config and the contract of its image once, with what chalkctl adds. Without
// fleet documents it is partial and nameless: each command names its node and --address reaches
// it.
type cluster struct {
	*deliver.Cluster
	// name is the embedded cluster's Name, which chalkctl's unit tests set and read as a field;
	// docs are the fleet documents of the cluster, which name their files and find a node's
	// cluster.
	name string
	docs *fleet.Documents
	// flavors are the SDK flavors of the plugins chalkctl knows.
	flavors sdkflavor.Set
	// cache keeps the descriptors of the images read.
	cache descriptorCache
}

// loadCluster reads the fleet documents --fleet or $CHALKOSFLEET names, or else
// ./chalkos.yaml, and the cluster of them chooseCluster picks for the nodes; without any the
// cluster is partial. A flavor may refuse the cluster's nodes, such as nodes whose config
// disagrees on what the flavor holds alike.
func (a *app) loadCluster(ctx context.Context, f flavor.ClusterFlags, nodes ...string) (*cluster, error) {
	docs, err := a.loadDocuments(ctx, f)
	if err != nil || docs == nil {
		return a.partialCluster(), err
	}
	fc, err := chooseCluster(docs, f, nodes)
	if err != nil {
		return nil, err
	}
	c := a.clusterOf(ctx, docs, fc)
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", docs.Display(fc.Path), err)
	}
	return c, nil
}

// partialCluster is the cluster without fleet documents.
func (a *app) partialCluster() *cluster {
	return &cluster{Cluster: deliver.NewCluster(nil, a.sdk, nil), flavors: a.sdk, cache: a.descriptorCache()}
}

// clusterOf is the cluster fc of the fleet documents docs, each node's documents filtered by
// chalkctl's flavors, without checking it. The descriptors of the images it reads are cached.
func (a *app) clusterOf(ctx context.Context, docs *fleet.Documents, fc *fleet.Cluster) *cluster {
	cache := a.descriptorCache()
	d := deliver.NewCluster(fc, a.sdk, resolverIn(ctx))
	d.Read = cache.remember
	return &cluster{Cluster: d, name: fc.Name(), docs: docs, flavors: a.sdk, cache: cache}
}

// config, image, imageContractOf, stageDeliveryFor and fixedAcross are deliver.Cluster's Config,
// Image, ImageContract, StageDelivery and FixedAcross.
func (c *cluster) config(name string) (*fleet.NodeConfig, error) { return c.Config(name) }
func (c *cluster) image(name string) (*fleet.NodeConfig, schema.Metadata, error) {
	return c.Image(name)
}
func (c *cluster) imageContractOf(name string) (sdk.Contract, error) { return c.ImageContract(name) }
func (c *cluster) stageDeliveryFor(ctx context.Context, conn *client.Conn, name string, ct sdk.Contract, patches []orchestration.StagePatch) (sdk.Delivery, []config.Document, error) {
	return c.StageDelivery(ctx, conn, name, ct, patches)
}
func (c *cluster) fixedAcross(ct sdk.Contract, name string, others []string) ([]string, error) {
	return c.FixedAcross(ct, name, others)
}

// check refuses the cluster's nodes when a flavor refuses them together.
func (c *cluster) check() error {
	for _, cc := range sdkflavor.Hooks[sdkflavor.ClusterChecks](c.flavors) {
		if err := cc.CheckCluster(c); err != nil {
			return err
		}
	}
	return nil
}

// RequireNodes refuses a partial cluster for a command that needs the nodes' config.
func (c *cluster) RequireNodes(command string) error {
	if c.Partial() {
		return fmt.Errorf("%s needs fleet documents, which give the cluster's nodes and their config; pass --fleet", command)
	}
	return nil
}

// fleetImage is the config of the node in the fleet documents, which name the node's image:
// its directory or its reference in a registry.
func (c *cluster) fleetImage(name string) (*fleet.NodeConfig, error) {
	if c.Partial() {
		return nil, errors.New("the image comes from --image without fleet documents, which name the nodes' images; pass --fleet")
	}
	return c.Config(name)
}

// sameBuild refuses an image taken from the directory of a node's image whose store has another
// root hash than the directory's metadata.json names.
func (c *cluster) sameBuild(name string, img *diskImage) error {
	nc, md, err := c.Image(name)
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(img.Store.RootHash); got != md.RootHash {
		return fmt.Errorf("%s: metadata.json names the root hash %s, but the image's store has %s; rebuild the image or link its directory again", nc.ImageDir, md.RootHash, got)
	}
	return nil
}

// address returns where a node's chalkd is reached and where that address comes from: --address,
// else the fleet documents' address of the node.
func (c *cluster) address(flagValue, name string) (addr, source string, err error) {
	if flagValue != "" {
		return flagValue, "--address", nil
	}
	if c.Partial() {
		return "", "", fmt.Errorf("no fleet documents name the address of %s; pass --address, or --fleet", name)
	}
	file := c.docs.Display(c.Fleet().DeclaredIn(name))
	if a := c.Fleet().Pool(name).Spec.Machines[name].Address; a != "" {
		return a, "the fleet documents " + file, nil
	}
	return "", "", fmt.Errorf("the fleet documents %s name no address of %s; pass --address", file, name)
}

// errEncryptedSources tells that a node's config takes Secret values from sops or age sources,
// which a command that decrypts nothing cannot know.
var errEncryptedSources = errors.New("the config takes Secret values from sops or age sources")

// version is the version of the config chalkctl delivers to a node, read without decrypting
// anything: errEncryptedSources when the config takes Secret values from sops or age sources.
func (c *cluster) version(name string) (string, error) {
	nc, encrypted, err := c.CheckedConfig(name)
	if err != nil {
		return "", err
	}
	if len(encrypted) > 0 {
		return "", errEncryptedSources
	}
	e, err := config.Encode(nc.Documents)
	if err != nil {
		return "", err
	}
	return e.Version, nil
}
