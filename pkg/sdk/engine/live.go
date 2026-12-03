package engine

import "context"

// deliverNode delivers the node its config, and reports whether it delivered any.
func (e *Engine) deliverNode(ctx context.Context, n *node) (bool, error) { return false, errNoSteps }
