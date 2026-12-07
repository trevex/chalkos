package chalkctl

import (
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
)

// pluginOf is the plugin of the flavor a node's Info names as the hook T; false for a plain image,
// a flavor chalkctl lacks and a plugin without the hook.
func pluginOf[T any](plugins []flavor.Plugin, name string) (T, bool) {
	for _, p := range plugins {
		if p.Flavor().Name() == name {
			h, ok := p.(T)
			return h, ok
		}
	}
	var none T
	return none, false
}

// setFlavors sets the plugins chalkctl knows and their SDK flavors, as the SDK takes them.
func (a *app) setFlavors(plugins []flavor.Plugin) {
	a.flavors, a.sdk = plugins, nil
	for _, p := range plugins {
		a.sdk = append(a.sdk, p.Flavor())
	}
}

// declaredCoordinator reports whether a flavor chalkctl knows declares the node a coordinator in
// the cluster's documents, or, when none declares roles, the descriptor of the node's image.
func (c *cluster) declaredCoordinator(name string) (bool, error) {
	roles := sdkflavor.Hooks[sdkflavor.Roles](c.flavors)
	if len(roles) == 0 {
		comp, err := c.descriptorOf(name)
		if err != nil || comp == nil {
			return false, err
		}
		docs, err := c.Documents(name)
		if err != nil {
			return false, err
		}
		return sdkmaterials.DescriptorRole(comp, name, docs).Coordinator, nil
	}
	declared := false
	for _, r := range roles {
		role, err := r.DeclaredRole(c, name)
		if err != nil {
			return false, err
		}
		declared = declared || role.Coordinator
	}
	return declared, nil
}

// descriptorOf is the compiled descriptor of the image the fleet documents give the node, whose
// roles a node has when no flavor chalkctl knows declares roles; nil for an image without one.
func (c *cluster) descriptorOf(name string) (*orchestration.Compiled, error) {
	ct, err := c.imageContractOf(name)
	if err != nil {
		return nil, err
	}
	b, err := orchestration.Load(ct.Orchestration, ct.Hooks)
	if err != nil || b == nil || b.Descriptor == nil {
		return nil, err
	}
	return orchestration.Compile(b)
}

// coordinatorsFirst is names with the coordinators first, each part in the order of names.
func coordinatorsFirst(names []string, coordinator func(name string) bool) []string {
	var first, rest []string
	for _, name := range names {
		if coordinator(name) {
			first = append(first, name)
		} else {
			rest = append(rest, name)
		}
	}
	return append(first, rest...)
}
