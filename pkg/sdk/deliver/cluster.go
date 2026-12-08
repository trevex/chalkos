package deliver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
)

// Cluster is a cluster of fleet documents as the front ends read it: each node's config and the
// contract of its image in the fleet documents, each read once and shared by the goroutines that
// read nodes side by side, with the values of Secret documents from the cluster's Resolver.
// Without fleet documents it is partial and nameless: it has no node of its own, and a command
// names each node it reaches.
type Cluster struct {
	name    string
	set     *fleet.Set
	fc      *fleet.Cluster
	flavors flavor.Set
	secrets secretsource.Resolver
	// Read, when set, hears each contract of an image of the fleet documents the cluster reads,
	// once per node, as chalkctl keeps the images' descriptors. Set it before the first read.
	Read func(src fleet.ImageSource, ct sdk.Contract)
	// mu guards configs and contracts.
	mu        sync.Mutex
	configs   map[string]*fleet.NodeConfig
	contracts map[string]sdk.Contract
}

var _ flavor.Cluster = (*Cluster)(nil)

// NewCluster is the cluster fc of the fleet documents set, whose images' contracts link the
// validators of flavors and whose Secret documents take values from secrets; nil secrets refuses
// a Secret that takes values from sources. A nil fc is the partial cluster without fleet
// documents.
func NewCluster(set *fleet.Set, fc *fleet.Cluster, flavors flavor.Set, secrets secretsource.Resolver) *Cluster {
	c := &Cluster{set: set, fc: fc, flavors: flavors, secrets: secrets, configs: map[string]*fleet.NodeConfig{}, contracts: map[string]sdk.Contract{}}
	if fc != nil {
		c.name = fc.Name()
	}
	return c
}

// Name is the cluster's name; empty when partial.
func (c *Cluster) Name() string { return c.name }

// Partial reports whether the cluster comes without fleet documents.
func (c *Cluster) Partial() bool { return c.fc == nil }

// Set is the fleet documents, and Fleet the cluster of them; both nil when partial.
func (c *Cluster) Set() *fleet.Set       { return c.set }
func (c *Cluster) Fleet() *fleet.Cluster { return c.fc }

// Flavors are the flavors whose validators the images' contracts link.
func (c *Cluster) Flavors() flavor.Set { return c.flavors }

// DesiredConfig is the node's config with its Secrets' values read from the cluster's Resolver.
func (c *Cluster) DesiredConfig(name string) (*fleet.NodeConfig, error) {
	nc, err := c.Config(name)
	if err != nil {
		return nil, err
	}
	resolved, _, err := secretsource.Resolve(nc, c.secrets, false)
	return resolved, err
}

// CheckedConfig is the node's config as a reader that decrypts nothing reads it: a key of a
// Secret from a source the Resolver takes a placeholder for holds that placeholder, and encrypted
// names each such key.
func (c *Cluster) CheckedConfig(name string) (_ *fleet.NodeConfig, encrypted []string, _ error) {
	nc, err := c.Config(name)
	if err != nil {
		return nil, nil, err
	}
	return secretsource.Resolve(nc, c.secrets, true)
}

// ImageContract is the contract of the node's image in the fleet documents, read once: a node
// read side by side keeps the contract read first, which every caller then shares and Read hears
// once.
func (c *Cluster) ImageContract(name string) (sdk.Contract, error) {
	c.mu.Lock()
	ct, ok := c.contracts[name]
	c.mu.Unlock()
	if ok {
		return ct, nil
	}
	nc, md, err := c.Image(name)
	if err != nil {
		return sdk.Contract{}, err
	}
	if err := c.SameFlavor(nc, md); err != nil {
		return sdk.Contract{}, err
	}
	ct, err = FleetContract(c.flavors, nc, md.Platform)
	if err != nil {
		return sdk.Contract{}, err
	}
	c.mu.Lock()
	if first, ok := c.contracts[name]; ok {
		c.mu.Unlock()
		return first, nil
	}
	c.contracts[name] = ct
	c.mu.Unlock()
	if c.Read != nil {
		c.Read(fleet.ImageSource{Directory: nc.ImageDir, OCI: nc.ImageOCI}, ct)
	}
	return ct, nil
}

// NodeNames are the cluster's nodes, sorted; none on a partial cluster.
func (c *Cluster) NodeNames() []string {
	if c.Partial() {
		return nil
	}
	return c.fc.NodeNames()
}

// Documents returns the documents the cluster holds for the node, not a copy: plugins only read
// them.
func (c *Cluster) Documents(name string) ([]config.Document, error) {
	if c.Partial() {
		return nil, nil
	}
	nc, err := c.Config(name)
	if err != nil {
		return nil, err
	}
	return nc.Documents, nil
}

// Node refuses a node the cluster does not have. A partial cluster has every node a command
// names.
func (c *Cluster) Node(name string) error {
	if c.Partial() || slices.Contains(c.NodeNames(), name) {
		return nil
	}
	return fmt.Errorf("the cluster %s has no node %s; its nodes are %s", c.name, name, strings.Join(c.NodeNames(), ", "))
}

// Config is a node's config as the fleet documents give it, read once.
func (c *Cluster) Config(name string) (*fleet.NodeConfig, error) {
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

// Image is the node's config in the fleet documents and the metadata of its image there.
func (c *Cluster) Image(name string) (*fleet.NodeConfig, schema.Metadata, error) {
	nc, err := c.Config(name)
	if err != nil {
		return nil, schema.Metadata{}, err
	}
	md, err := nc.Resolve()
	return nc, md, err
}

// CertNames are what a node's certificate is for: its name, its hostname and its static
// addresses, as its config gives them.
func (c *Cluster) CertNames(name string) (pki.NodeNames, error) {
	if c.Partial() {
		return pki.NodeNames{}, errors.New("a node certificate names the node's addresses, which fleet documents give; pass --fleet")
	}
	nc, err := c.Config(name)
	if err != nil {
		return pki.NodeNames{}, err
	}
	return sdk.NodeNames(name, nc.Documents), nil
}

// SamePlatform refuses a node that runs an image of another platform than its config's image:
// its config and images would not fit the machine.
func (c *Cluster) SamePlatform(name, reported string) error {
	if c.Partial() {
		return nil
	}
	nc, md, err := c.Image(name)
	if err != nil {
		return err
	}
	if reported == md.Platform {
		return nil
	}
	return fmt.Errorf("%s runs an image built for %s, but its image %s is built for %s; changing a node's platform is a reinstall", name, reported, nc.ImageName, md.Platform)
}

// Delivery checks a node's config against the image ct describes, as the node would. An image of
// another platform than the node's is an error, since the node translates config for its image's
// platform; the image's name is not compared, as the schemas decide. A config the checks refuse is
// a refusal; a node the fleet documents lack is an error. It returns the documents it checked too,
// with the values of their Secrets resolved.
func (c *Cluster) Delivery(ctx context.Context, name string, ct sdk.Contract) (sdk.Delivery, []config.Document, error) {
	return c.StageDelivery(ctx, nil, name, ct, nil)
}

// StageDelivery is Delivery of the config a run's stage gives the node: with patches, the
// documents the node runs, read on conn, with the patches merged in, as
// engine.IntermediateDocuments makes them.
func (c *Cluster) StageDelivery(ctx context.Context, conn *client.Conn, name string, ct sdk.Contract, patches []orchestration.StagePatch) (sdk.Delivery, []config.Document, error) {
	if err := c.SamePlatform(name, ct.Platform); err != nil {
		return sdk.Delivery{}, nil, err
	}
	nc, err := c.DesiredConfig(name)
	if err != nil {
		return sdk.Delivery{}, nil, err
	}
	docs := nc.Documents
	if len(patches) > 0 {
		running, err := sdk.SlotConfig(ctx, conn, false)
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

// SameFlavor refuses an image of a pool whose flavor is not its cluster's: the flavor its
// metadata.json names.
func (c *Cluster) SameFlavor(nc *fleet.NodeConfig, md schema.Metadata) error {
	if c.Partial() || md.Flavor == c.fc.Spec.Flavor {
		return nil
	}
	return fmt.Errorf("Cluster %s: the image %s of MachinePool %s carries the flavor %s, not %s; every image of a cluster carries the cluster's flavor",
		c.name, nc.ImageName, nc.Pool, cmp.Or(md.Flavor, "none"), cmp.Or(c.fc.Spec.Flavor, "none"))
}

// FleetContract is the contract of a node's image in the fleet documents, built for platform: that
// of its directory, or of the contract layer of its image in a registry.
func FleetContract(flavors flavor.Set, nc *fleet.NodeConfig, platform string) (sdk.Contract, error) {
	var c sdk.Contract
	var err error
	if nc.ImageOCI == "" {
		c, err = sdk.DirectoryContract(flavors, nc.ImageDir)
	} else {
		c, err = registryContract(flavors, nc)
	}
	c.Platform = platform
	return c, err
}

// registryContract is the contract of the contract layer of a node's image in a registry.
func registryContract(flavors flavor.Set, nc *fleet.NodeConfig) (sdk.Contract, error) {
	a, err := nc.Artifact()
	if err != nil {
		return sdk.Contract{}, err
	}
	return sdk.ArtifactContract(flavors, a)
}

// Descriptor is the compiled descriptor of the image the fleet documents give the node, whose
// roles a node has when no flavor chalkctl knows declares roles; nil for an image without one.
func (c *Cluster) Descriptor(name string) (*orchestration.Compiled, error) {
	ct, err := c.ImageContract(name)
	if err != nil {
		return nil, err
	}
	b, err := orchestration.Load(ct.Orchestration, ct.Hooks)
	if err != nil || b == nil || b.Descriptor == nil {
		return nil, err
	}
	return orchestration.Compile(b)
}

// Bundle is the orchestration descriptor and hook table the images of the cluster's nodes
// carry, which a rotation of materials runs the flavor's hooks by; nil without one. The images
// carry the same, or the rotation waits until an upgrade ends.
func (c *Cluster) Bundle() (*orchestration.Bundle, error) {
	var b *orchestration.Bundle
	first, digest := "", ""
	for _, name := range c.NodeNames() {
		ct, err := c.ImageContract(name)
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
