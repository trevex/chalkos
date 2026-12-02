package chalkctl

import (
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	kubernetesflavor "github.com/trevex/chalkos/pkg/chalkctl/flavors/kubernetes"
	routerflavor "github.com/trevex/chalkos/pkg/chalkctl/flavors/router"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// plugins are chalkctl's flavors, in the order of their names.
var plugins = []flavor.Plugin{&kubernetesflavor.Plugin{}, &routerflavor.Plugin{}}

// compiled are the plugins that implement the hook T.
func compiled[T any]() []T {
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
func pluginOf[T any](name string) (T, bool) {
	for _, p := range plugins {
		if p.Flavor().Name() == name {
			h, ok := p.(T)
			return h, ok
		}
	}
	var none T
	return none, false
}

// sdkFlavors are the compiled plugins' SDK flavors, as the SDK takes them.
func sdkFlavors() sdkflavor.Set {
	var s sdkflavor.Set
	for _, p := range plugins {
		s = append(s, p.Flavor())
	}
	return s
}

// declaredCoordinator reports whether a flavor chalkctl knows declares the node a coordinator in
// the cluster's documents.
func declaredCoordinator(c sdkflavor.Cluster, name string) (bool, error) {
	declared := false
	for _, r := range sdkflavor.Hooks[sdkflavor.Roles](sdkFlavors()) {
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
