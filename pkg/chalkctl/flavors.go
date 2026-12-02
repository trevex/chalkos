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
		if p.Name() == name {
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
		if f, ok := p.(sdkflavor.Flavor); ok {
			s = append(s, f)
		}
	}
	return s
}

// listedCoordinator reports whether the inventory makes the node a coordinator of one of the
// flavors chalkctl knows.
func listedCoordinator(c *cluster, name string) (bool, error) {
	listed := false
	for _, co := range compiled[flavor.Coordinators]() {
		ok, err := co.ListedCoordinator(c, name)
		if err != nil {
			return false, err
		}
		listed = listed || ok
	}
	return listed, nil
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
