package flavor

import sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"

// NodeError is an error about a node, as sdkflavor.NodeError.
type NodeError = sdkflavor.NodeError

// Named and Unnamed name a node in an error, as sdkflavor.Named and sdkflavor.Unnamed.
var (
	Named   = sdkflavor.Named
	Unnamed = sdkflavor.Unnamed
)
