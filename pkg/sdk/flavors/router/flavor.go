// Package router is the router flavor's part in the SDK: the validator router, which it links.
package router

import (
	"maps"
	"slices"

	"github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/router/derive"
	"github.com/trevex/chalkos/pkg/schema"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Flavor is the router flavor.
type Flavor struct{}

var (
	_ sdkflavor.Flavor     = Flavor{}
	_ sdkflavor.Validators = Flavor{}
)

// Name is the router flavor's.
func (Flavor) Name() string { return flavor.Router }

// Linked are the router's validators from derive's table, sorted by the names the image runs them
// as, without inputs: chalkos-render validate <name> runs them from the same table, and Validators
// gives them their inputs for an image's schemas.
func (Flavor) Linked() []outputs.LinkedValidator {
	table := derive.Validators()
	var linked []outputs.LinkedValidator
	for _, name := range slices.Sorted(maps.Keys(table)) {
		linked = append(linked, outputs.LinkedValidator{Name: name, Validate: table[name]})
	}
	return linked
}

// Validators links the validator router for an image whose schemas hold the Router kind: the
// image runs it as chalkos-render validate router, a client runs derive.Validate in-process on
// the documents of the same kinds. An image without the router flavor runs none.
func (f Flavor) Validators(s *schema.Schemas) []outputs.LinkedValidator {
	kinds := s.Kinds()
	if !slices.ContainsFunc(kinds, func(k schema.Kind) bool { return k.APIVersion == derive.API && k.Kind == "Router" }) {
		return nil
	}
	read := derive.Kinds()
	var inputs []string
	for _, k := range kinds {
		if slices.Contains(read, k.Kind) && !slices.Contains(inputs, k.Kind) {
			inputs = append(inputs, k.Kind)
		}
	}
	linked := f.Linked()
	for i := range linked {
		linked[i].Inputs = inputs
	}
	return linked
}
