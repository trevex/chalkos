package flavor

import (
	"context"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/config"
)

// Planned is a delivery as a plugin checks it: ApplyConfig's, or an install's.
type Planned struct {
	// Materials are the materials the request delivers, which chalkd checked against the image's
	// declarations; nil when it carries none.
	Materials *nodev1.Materials
	// Identity is the identity the node runs once the delivery is applied (JSON).
	Identity []byte
	// Documents are the config's documents with their defaults; nil when the request keeps the
	// node's config, and for an install.
	Documents config.Documents
	// OSCA is the OS CAs the node trusts once the delivery is applied (PEM).
	OSCA string
	// Trust is set when the request replaces the OS CAs the node trusts.
	Trust bool
	// Install is set for an install, which writes what the flavor keeps to the STATE it lays out.
	Install bool
	// ForceRenewals asks the flavor to renew its certificates once the delivery is applied, as
	// test images do.
	ForceRenewals bool
}

// Commit is what a planned delivery changes; a nil function changes nothing.
type Commit struct {
	// Config writes what the flavor derives from the config, once the identity is applied. An
	// install leaves it unset.
	Config func() error
	// State writes what the flavor keeps of the delivery on the STATE mounted at stateDir, after
	// the node certificate and the materials.
	State func(stateDir string) error
	// Applied runs once the effects are taken. An install leaves it unset.
	Applied func()
}

// Plan has every plugin plan the delivery.
func Plan(ctx context.Context, plugins []Delivery, d Planned) ([]Commit, error) {
	var commits []Commit
	for _, p := range plugins {
		c, err := p.Plan(ctx, d)
		if err != nil {
			return nil, err
		}
		commits = append(commits, c)
	}
	return commits, nil
}
