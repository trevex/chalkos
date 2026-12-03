package flavor

import "github.com/trevex/chalkos/pkg/sdk"

// NodeError is an error about a node, as sdk.NodeError.
type NodeError = sdk.NodeError

// Named and Unnamed name a node in an error, as sdk.Named and sdk.Unnamed.
var (
	Named   = sdk.Named
	Unnamed = sdk.Unnamed
)
