package chalkctl

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
)

// cluster is the cluster of the fleet documents chalkctl operates on. Without fleet documents it
// is partial and nameless: each command names its node and --address reaches it.
type cluster struct {
	name string
	// set is the fleet documents, and fc the cluster of them; both nil when partial.
	set *fleet.Set
	fc  *fleet.Cluster
	// mu guards configs and contracts, which status fills from a goroutine per node.
	mu sync.Mutex
	// configs holds each node's config, once read from the fleet documents.
	configs map[string]*fleet.NodeConfig
	// contracts holds the contract of each node's image, once read from the fleet documents.
	contracts map[string]sdk.Contract
	// sources reads the values of the Secret documents' sources; nil refuses them.
	sources secretsource.Resolver
	// flavors are the SDK flavors of the plugins chalkctl knows.
	flavors sdkflavor.Set
	// cache keeps the descriptors of the images read.
	cache descriptorCache
}

// Partial reports whether the cluster comes without fleet documents.
func (c *cluster) Partial() bool { return c.fc == nil }

// loadCluster reads the fleet documents --fleet or $CHALKOSFLEET names, or else
// ./chalkos.yaml, and the cluster of them chooseCluster picks for the nodes; without any the
// cluster is partial. A flavor may refuse the cluster's nodes, such as nodes whose config
// disagrees on what the flavor holds alike.
func (a *app) loadCluster(ctx context.Context, f flavor.ClusterFlags, nodes ...string) (*cluster, error) {
	set, err := a.loadFleet(ctx, f)
	if err != nil || set == nil {
		return a.partialCluster(), err
	}
	fc, err := chooseCluster(set, f, nodes)
	if err != nil {
		return nil, err
	}
	c := a.clusterOf(ctx, set, fc)
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", set.Display(fc.Path), err)
	}
	return c, nil
}

// partialCluster is the cluster without fleet documents.
func (a *app) partialCluster() *cluster {
	return &cluster{flavors: a.sdk, cache: a.descriptorCache()}
}

// clusterOf is the cluster fc of the fleet documents set, each node's documents filtered by
// chalkctl's flavors, without checking it.
func (a *app) clusterOf(ctx context.Context, set *fleet.Set, fc *fleet.Cluster) *cluster {
	return &cluster{name: fc.Name(), set: set, fc: fc, configs: map[string]*fleet.NodeConfig{}, contracts: map[string]sdk.Contract{}, sources: resolverIn(ctx), flavors: a.sdk, cache: a.descriptorCache()}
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

// NodeNames are the cluster's nodes, sorted; none on a partial cluster.
func (c *cluster) NodeNames() []string {
	if c.Partial() {
		return nil
	}
	return c.fc.NodeNames()
}

// node refuses a node the cluster does not have. A partial cluster has every node a command
// names.
func (c *cluster) node(name string) error {
	if c.Partial() || slices.Contains(c.NodeNames(), name) {
		return nil
	}
	return fmt.Errorf("the cluster %s has no node %s; its nodes are %s", c.name, name, strings.Join(c.NodeNames(), ", "))
}

// config is a node's config as the fleet documents give it, read once.
func (c *cluster) config(name string) (*fleet.NodeConfig, error) {
	c.mu.Lock()
	nc, ok := c.configs[name]
	c.mu.Unlock()
	if ok {
		return nc, nil
	}
	nc, err := c.fc.Node(name)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// A node read side by side keeps the config read first, which every caller then shares.
	if first, ok := c.configs[name]; ok {
		return first, nil
	}
	c.configs[name] = nc
	return nc, nil
}

// desiredConfig resolves sources when a command needs the actual desired values.
func (c *cluster) desiredConfig(name string) (*fleet.NodeConfig, error) {
	nc, err := c.config(name)
	if err != nil {
		return nil, err
	}
	resolved, _, err := secretsource.Resolve(nc, c.sources, false)
	return resolved, err
}

// image is the node's config in the fleet documents and the metadata of its image there.
func (c *cluster) image(name string) (*fleet.NodeConfig, schema.Metadata, error) {
	nc, err := c.config(name)
	if err != nil {
		return nil, schema.Metadata{}, err
	}
	md, err := nc.Resolve()
	return nc, md, err
}

// fleetImage is the config of the node in the fleet documents, which name the node's image:
// its directory or its reference in a registry.
func (c *cluster) fleetImage(name string) (*fleet.NodeConfig, error) {
	if c.Partial() {
		return nil, errors.New("the image comes from --image without fleet documents, which name the nodes' images; pass --fleet")
	}
	return c.config(name)
}

// sameBuild refuses an image taken from the directory of a node's image whose store has another
// root hash than the directory's metadata.json names.
func (c *cluster) sameBuild(name string, img *diskImage) error {
	nc, md, err := c.image(name)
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
	file := c.set.Display(c.fc.DeclaredIn(name))
	if a := c.fc.Pool(name).Spec.Machines[name].Address; a != "" {
		return a, "the fleet documents " + file, nil
	}
	return "", "", fmt.Errorf("the fleet documents %s name no address of %s; pass --address", file, name)
}

// certNames are what a node's certificate is for: its name, its hostname and its static
// addresses, as its config gives them.
func (c *cluster) certNames(name string) (pki.NodeNames, error) {
	if c.Partial() {
		return pki.NodeNames{}, errors.New("a node certificate names the node's addresses, which fleet documents give; pass --fleet")
	}
	nc, err := c.config(name)
	if err != nil {
		return pki.NodeNames{}, err
	}
	return sdk.NodeNames(name, nc.Documents), nil
}

// samePlatform refuses a node that runs an image of another platform than its config's image:
// its config and images would not fit the machine.
func (c *cluster) samePlatform(name, reported string) error {
	if c.Partial() {
		return nil
	}
	nc, md, err := c.image(name)
	if err != nil {
		return err
	}
	if reported == md.Platform {
		return nil
	}
	return fmt.Errorf("%s runs an image built for %s, but its image %s is built for %s; changing a node's platform is a reinstall", name, reported, nc.ImageName, md.Platform)
}

// errEncryptedSources tells that a node's config takes Secret values from sops or age sources,
// which a command that decrypts nothing cannot know.
var errEncryptedSources = errors.New("the config takes Secret values from sops or age sources")

// checkedConfig is the node's config as status and validate read it, which decrypt nothing: a key of
// a Secret from a sops or age source holds a placeholder, and encrypted names each such key.
func (c *cluster) checkedConfig(name string) (_ *fleet.NodeConfig, encrypted []string, _ error) {
	nc, err := c.config(name)
	if err != nil {
		return nil, nil, err
	}
	return secretsource.Resolve(nc, c.sources, true)
}

// version is the version of the config chalkctl delivers to a node, read without decrypting
// anything: errEncryptedSources when the config takes Secret values from sops or age sources.
func (c *cluster) version(name string) (string, error) {
	nc, encrypted, err := c.checkedConfig(name)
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
