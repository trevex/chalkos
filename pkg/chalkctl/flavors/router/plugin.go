// Package router is chalkctl's router flavor: the command that shows a router's routes, the
// router's section of a node's status, and the router's part in the SDK, which links the validator
// router.
package router

import (
	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkrouter "github.com/trevex/chalkos/pkg/sdk/flavors/router"
)

// Plugin is chalkctl's router flavor.
type Plugin struct{}

// Flavor is the SDK's router flavor.
func (*Plugin) Flavor() sdkflavor.Flavor { return sdkrouter.Flavor{} }

var (
	_ flavor.Plugin   = (*Plugin)(nil)
	_ flavor.Commands = (*Plugin)(nil)
	_ flavor.Status   = (*Plugin)(nil)
)

// Title is the router flavor's, which titles its commands in chalkctl's help.
func (*Plugin) Title() string { return "Router" }

// Commands are node routes.
func (*Plugin) Commands(h flavor.Host) map[string][]*cobra.Command {
	return map[string][]*cobra.Command{"node": {nodeRoutesCommand(h)}}
}
