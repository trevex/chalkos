package flavor

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Registry is the plugins compiled into chalkd and the active one among them: the plugin of the
// flavor the image carries. A nil Registry has neither, as a plain image.
type Registry struct {
	compiled []Plugin
	active   Plugin
}

// NewRegistry returns the registry of the compiled plugins on an image of the flavor given,
// imageflavor.None for a plain image. It refuses two plugins of one flavor and a flavor no
// compiled plugin serves.
func NewRegistry(image string, compiled ...Plugin) (*Registry, error) {
	r := &Registry{compiled: slices.SortedFunc(slices.Values(compiled), func(a, b Plugin) int { return cmp.Compare(a.Flavor().Name(), b.Flavor().Name()) })}
	if err := r.Flavors().Check(); err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(r.compiled, func(p Plugin) bool { return p.Flavor().Name() == image }); i >= 0 {
		r.active = r.compiled[i]
	}
	if image != imageflavor.None && r.active == nil {
		return nil, fmt.Errorf("the image carries the %s flavor, which this chalkd has no plugin for", image)
	}
	return r, nil
}

// Flavor is the image's flavor, the name of the active plugin; imageflavor.None on a plain image.
func (r *Registry) Flavor() string {
	if p := r.Active(); p != nil {
		return p.Flavor().Name()
	}
	return imageflavor.None
}

// Flavors are the compiled plugins' SDK flavors, in the order of their names.
func (r *Registry) Flavors() sdkflavor.Set {
	var s sdkflavor.Set
	for _, p := range r.Compiled() {
		s = append(s, p.Flavor())
	}
	return s
}

// Compiled are the compiled plugins, in the order of their names.
func (r *Registry) Compiled() []Plugin {
	if r == nil {
		return nil
	}
	return slices.Clone(r.compiled)
}

// Active is the plugin of the image's flavor; nil on a plain image.
func (r *Registry) Active() Plugin {
	if r == nil {
		return nil
	}
	return r.active
}

// Active returns the active plugin as the hook T; false on a plain image and for a plugin without
// the hook.
func Active[T any](r *Registry) (T, bool) {
	h, ok := r.Active().(T)
	return h, ok
}

// ActiveHooks returns the active plugin as a list of the hook T, for the helpers that take a list
// of hooks: one when the plugin implements it, none on a plain image or for a plugin without it.
func ActiveHooks[T any](r *Registry) []T { return hooks[T](r.Active()) }

// Compiled returns the compiled plugins that implement the hook T, in the order of their names.
func Compiled[T any](r *Registry) []T { return hooks[T](r.Compiled()...) }

// hooks are the plugins given that implement the hook T, in their order; a nil plugin, as the
// Active of a plain image, has none.
func hooks[T any](plugins ...Plugin) []T {
	var list []T
	for _, p := range plugins {
		if h, ok := p.(T); ok {
			list = append(list, h)
		}
	}
	return list
}

// Action returns the action an effect names as <flavor>:<action>, of the active plugin.
func (r *Registry) Action(name string) (func(context.Context) error, error) {
	flavor, action, ok := strings.Cut(name, ":")
	if !ok {
		return nil, fmt.Errorf("%q names no action as <flavor>:<action>", name)
	}
	switch carried := r.Flavor(); {
	case carried == imageflavor.None:
		return nil, fmt.Errorf("no action %s: this image carries no flavor", name)
	case carried != flavor:
		return nil, fmt.Errorf("no action %s: this image carries the %s flavor, not %s", name, carried, flavor)
	}
	if a, ok := Active[Actions](r); ok {
		if run := a.Actions()[action]; run != nil {
			return run, nil
		}
	}
	return nil, fmt.Errorf("the %s flavor has no action %s", flavor, action)
}
