package engine

import (
	"context"
	"errors"
)

// errNoSteps is the error of a node's steps the engine does not take yet.
var errNoSteps = errors.New("the engine takes no node through its steps yet")

// deliverNode delivers the node its config, and reports whether it delivered any.
func (e *Engine) deliverNode(ctx context.Context, n *node) (bool, error) { return false, errNoSteps }
