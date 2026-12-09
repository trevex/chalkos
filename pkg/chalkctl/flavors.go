package chalkctl

import (
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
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
