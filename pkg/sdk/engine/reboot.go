package engine

import (
	"context"
	"errors"
)

// errNoSteps is the error of a node's steps the engine does not take yet.
var errNoSteps = errors.New("the engine takes no node through its steps yet")

// upgradeNode takes the node through the ensure steps of an upgrade or a rollback.
func (e *Engine) upgradeNode(ctx context.Context, n *node) error { return errNoSteps }

// rebootNode reboots the node into the image it boots next.
func (e *Engine) rebootNode(ctx context.Context, n *node) error { return errNoSteps }
