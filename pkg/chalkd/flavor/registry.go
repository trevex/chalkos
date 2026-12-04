package flavor

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/anypb"

	"github.com/trevex/chalkos/pkg/config"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Registry is chalkd's plugins, one for each flavor daemon.Main was given, and the active one among
// them: the plugin of the flavor the image carries. A nil Registry has neither, as a plain image.
type Registry struct {
	plugins []Plugin
	active  Plugin
	// flavor is the image's flavor, which a flavor of hook programs alone has without a plugin.
	flavor string
}

// NewRegistry returns the registry of the plugins on an image of the flavor given,
// imageflavor.None for a plain image; programs tells whether the image declares hooks, which a
// flavor of hook programs alone, such as a third party's, needs no plugin for. It refuses two
// plugins of one flavor, and a flavor no plugin serves on an image without hooks.
func NewRegistry(image string, programs bool, plugins ...Plugin) (*Registry, error) {
	r := &Registry{plugins: slices.SortedFunc(slices.Values(plugins), func(a, b Plugin) int { return cmp.Compare(a.Flavor().Name(), b.Flavor().Name()) })}
	if err := r.Flavors().Check(); err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(r.plugins, func(p Plugin) bool { return p.Flavor().Name() == image }); i >= 0 {
		r.active = r.plugins[i]
	}
	if image != imageflavor.None && r.active == nil && !programs {
		return nil, fmt.Errorf("the image carries the %s flavor, which this chalkd was not built with; build chalkd with daemon.Main and the %s flavor's plugin (docs/contribute/internals/flavors.md)", image, image)
	}
	r.flavor = image
	return r, nil
}

// Flavor is the image's flavor: the name of the active plugin, or of a flavor of hook programs
// alone; imageflavor.None on a plain image.
func (r *Registry) Flavor() string {
	if r == nil {
		return imageflavor.None
	}
	return r.flavor
}

// Flavors are the plugins' SDK flavors, in the order of their names.
func (r *Registry) Flavors() sdkflavor.Set {
	var s sdkflavor.Set
	for _, p := range r.All() {
		s = append(s, p.Flavor())
	}
	return s
}

// All are the plugins, in the order of their names.
func (r *Registry) All() []Plugin {
	if r == nil {
		return nil
	}
	return slices.Clone(r.plugins)
}

// OfFacts is the plugin whose flavor the image facts belong to; nil for nil facts, of an image
// whose flavor has none, and for facts of a flavor without a plugin.
func (r *Registry) OfFacts(facts *anypb.Any) (Plugin, error) {
	if facts == nil {
		return nil, nil
	}
	for _, p := range r.All() {
		f, ok := p.Flavor().(sdkflavor.ImageFacts)
		if !ok {
			continue
		}
		if claimed, err := f.Target(facts, &config.Target{}); claimed || err != nil {
			return p, err
		}
	}
	return nil, nil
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

// All returns the plugins that implement the hook T, in the order of their names.
func All[T any](r *Registry) []T { return hooks[T](r.All()...) }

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
