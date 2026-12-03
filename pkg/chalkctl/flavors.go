package chalkctl

import (
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// hooks are the plugins that implement the hook T, in their order.
func hooks[T any](plugins []flavor.Plugin) []T {
	var list []T
	for _, p := range plugins {
		if h, ok := p.(T); ok {
			list = append(list, h)
		}
	}
	return list
}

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
// the cluster's documents.
func (c *cluster) declaredCoordinator(name string) (bool, error) {
	declared := false
	for _, r := range sdkflavor.Hooks[sdkflavor.Roles](c.flavors) {
		role, err := r.DeclaredRole(c, name)
		if err != nil {
			return false, err
		}
		declared = declared || role.Coordinator
	}
	return declared, nil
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
