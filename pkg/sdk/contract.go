package sdk

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/check"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	imagecontract "github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// Contract is what an image accepts as config: the platform it was built for, the schemas of its
// kinds and their rules, and its flavor's facts, as payloads to send a node, and loaded, and the
// managed materials its flavor declares. It is built with NewContract, SchemaContract,
// NodeContract or ArtifactContract, which give it the flavors that link their validators; a
// Contract literal links none.
type Contract struct {
	// Platform is the platform the image was built for, which config is translated for.
	Platform string
	// Name is the image's name, as its os-release names it; empty where the contract does not
	// say, as for an image directory's, whose metadata.json names it.
	Name string
	// Image holds the schemas, whose files a node is sent, and their rules.
	Image *imagecontract.Contract
	// Facts are the image's flavor-facts.json; nil on an image whose flavor has none.
	Facts []byte
	// Orchestration and Hooks are the image's orchestration.json and hooks.json, nil without
	// them, and DescriptorDigest their joint digest, empty without either.
	Orchestration, Hooks []byte
	DescriptorDigest     string
	// Secrets is the image's secrets.json, the managed materials its flavor declares; nil for an
	// image without one, and empty, not nil, for an empty one, which Declarations refuses.
	Secrets []byte
	// flavors are the flavors NewContract was given, which link their validators to the checks.
	flavors flavor.Set
}

// NewContract is the contract of the image, with its flavor's facts as the image's contract holds
// them. The contract keeps the flavors for its checks.
func NewContract(flavors flavor.Set, image *imagecontract.Contract) Contract {
	return Contract{Image: image, Facts: image.FlavorFacts, Secrets: image.Secrets, flavors: flavors}
}

// SchemaContract is the contract of an image of the schemas and the facts of its flavor, its
// flavor-facts.json; nil for none.
func SchemaContract(flavors flavor.Set, schemas map[string][]byte, facts []byte) (Contract, error) {
	image, err := imagecontract.FromSchemas(schemas)
	if err != nil {
		return Contract{}, err
	}
	if facts != nil {
		if err := imagecontract.CheckFlavorFacts(facts); err != nil {
			return Contract{}, err
		}
		image.FlavorFacts = facts
	}
	return NewContract(flavors, image), nil
}

// NodeContract asks the node conn reaches for the contract of the image it runs; name is how its
// errors call the node.
func NodeContract(ctx context.Context, conn *client.Conn, flavors flavor.Set, name string) (Contract, error) {
	return nodeContract(ctx, conn, flavors, name, false)
}

// StagedContract asks the node conn reaches for the contract of the image staged in its inactive
// slot; name is how its errors call the node.
func StagedContract(ctx context.Context, conn *client.Conn, flavors flavor.Set, name string) (Contract, error) {
	return nodeContract(ctx, conn, flavors, name, true)
}

func nodeContract(ctx context.Context, conn *client.Conn, flavors flavor.Set, name string, staged bool) (Contract, error) {
	which := "runs"
	if staged {
		which = "has staged"
	}
	resp, err := conn.Contract(ctx, &nodev1.ContractRequest{Staged: staged})
	if err != nil {
		return Contract{}, fmt.Errorf("ask %s for the schemas of the image it %s: %w", name, which, err)
	}
	c, err := SchemaContract(flavors, resp.Schemas, resp.FlavorFacts)
	if err != nil {
		return Contract{}, fmt.Errorf("the schemas of the image %s %s: %w", name, which, err)
	}
	c.Platform, c.Name = resp.Platform, resp.Image
	c.Orchestration, c.Hooks, c.DescriptorDigest = resp.Orchestration, resp.Hooks, resp.DescriptorDigest
	c.Secrets = resp.Secrets
	return c, nil
}

// Checker checks config as the node would, minus rendering, effects and the validators of
// extensions, which are image programs only the node can run, as are the rules that read facts.
// The contract's flavors link their validators.
func (c Contract) Checker() (check.Image, error) {
	set, err := c.Image.Rules()
	if err != nil {
		return check.Image{}, fmt.Errorf("the image's rules: %w", err)
	}
	t := config.Target{Platform: c.Platform}
	var linked check.Linked
	for _, p := range flavor.Hooks[flavor.Validators](c.flavors) {
		linked = append(linked, p.Validators(c.Image.Schemas)...)
	}
	return check.Image{Schemas: c.Image.Schemas, Target: t, ChangeRules: set, Validators: linked}, nil
}

// ArtifactContract is the contract of the contract layer of an image in a registry, built for the
// platform its header names.
func ArtifactContract(flavors flavor.Set, a *ociimage.Artifact) (Contract, error) {
	c, err := SchemaContract(flavors, a.Contract.Schemas, a.Contract.FlavorFacts)
	if err != nil {
		return Contract{}, fmt.Errorf("%s: %w", a.Reference, err)
	}
	c.Platform = a.Header.Platform
	c.Orchestration, c.Hooks = a.Contract.Orchestration, a.Contract.Hooks
	c.DescriptorDigest = orchestration.Digest(c.Orchestration, c.Hooks)
	c.Secrets = a.Contract.Secrets
	return c, nil
}

// Declarations are the managed materials the image declares, decoded and checked; nil for an image
// without secrets.json. A secrets.json that is there, empty or not, is decoded, as secrets sync
// decodes it.
func (c Contract) Declarations() (*materials.Declarations, error) {
	if c.Secrets == nil {
		return nil, nil
	}
	return materials.Decode(c.Secrets)
}

// DirectoryContract reads the contract of an image directory: its schemas/, its flavor's facts,
// and its orchestration.json and hooks.json when it has them.
func DirectoryContract(flavors flavor.Set, dir string) (Contract, error) {
	paths, err := filepath.Glob(filepath.Join(dir, imagecontract.SchemasDir, "*.json"))
	if err != nil {
		return Contract{}, err
	}
	if len(paths) == 0 {
		return Contract{}, fmt.Errorf("%s has no schemas/; build the image with this version of chalkos", dir)
	}
	image, err := imagecontract.Load(dir)
	if err != nil {
		return Contract{}, fmt.Errorf("%s: %w", dir, err)
	}
	c := NewContract(flavors, image)
	for name, to := range map[string]*[]byte{orchestration.File: &c.Orchestration, hook.TableFile: &c.Hooks} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Contract{}, err
		}
		*to = data
	}
	c.DescriptorDigest = orchestration.Digest(c.Orchestration, c.Hooks)
	return c, nil
}
