package flavor

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	imageflavor "github.com/trevex/chalkos/pkg/flavor"
)

// Registry is the plugins compiled into chalkd and the active one among them: the plugin of the
// flavor the image carries. A nil Registry has neither, as a plain image.
type Registry struct {
	compiled []Plugin
	active   Plugin
	flavor   string
}

// NewRegistry returns the registry of the compiled plugins on an image of the flavor given,
// imageflavor.None for a plain image. It refuses two plugins of one flavor and a flavor no
// compiled plugin serves.
func NewRegistry(image string, compiled ...Plugin) (*Registry, error) {
	r := &Registry{flavor: image}
	served := map[string]bool{}
	for _, p := range compiled {
		if served[p.Name()] {
			return nil, fmt.Errorf("two plugins serve the %s flavor", p.Name())
		}
		served[p.Name()] = true
		r.compiled = append(r.compiled, p)
		if p.Name() == image {
			r.active = p
		}
	}
	slices.SortFunc(r.compiled, func(a, b Plugin) int { return cmp.Compare(a.Name(), b.Name()) })
	if image != imageflavor.None && r.active == nil {
		return nil, fmt.Errorf("the image carries the %s flavor, which this chalkd has no plugin for", image)
	}
	return r, nil
}

// Flavor is the image's flavor; imageflavor.None on a plain image.
func (r *Registry) Flavor() string {
	if r == nil {
		return imageflavor.None
	}
	return r.flavor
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

// Compiled returns the compiled plugins that implement the hook T, in the order of their names.
func Compiled[T any](r *Registry) []T { return Hooks[T](r.Compiled()...) }

// Hooks are the plugins given that implement the hook T, in their order; a nil plugin, as the
// Active of a plain image, has none.
func Hooks[T any](plugins ...Plugin) []T {
	var list []T
	for _, p := range plugins {
		if h, ok := p.(T); ok {
			list = append(list, h)
		}
	}
	return list
}

// Issuer is the active plugin when it issues node certificates; nil otherwise.
func (r *Registry) Issuer() Issuer {
	is, _ := Active[Issuer](r)
	return is
}

// Action returns the action an effect names as <flavor>:<action>, of the active plugin.
func (r *Registry) Action(name string) (func(context.Context) error, error) {
	flavor, action, ok := strings.Cut(name, ":")
	if !ok {
		return nil, fmt.Errorf("%q names no action as <flavor>:<action>", name)
	}
	if a, ok := Active[Actions](r); ok && r.Active().Name() == flavor {
		if run := a.Actions()[action]; run != nil {
			return run, nil
		}
	}
	return nil, fmt.Errorf("the flavor of this image has no action %s", name)
}
