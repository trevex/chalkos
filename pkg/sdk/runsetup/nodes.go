package runsetup

import (
	"context"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// Nodes reaches a cluster's installed nodes, dialling each call anew: a flavor.Nodes.
type Nodes struct {
	Of flavor.Cluster
	// Check refuses a node before it is dialled, as one the cluster lacks; its error is returned
	// as it is. Nil refuses none.
	Check func(node string) error
	// Dial connects to an installed node.
	Dial func(ctx context.Context, node string) (*client.Conn, error)
	// Hints are what client.Describe adds to the errors of calls.
	Hints client.Hints
}

var _ flavor.Nodes = Nodes{}

// Cluster is the cluster the nodes are of.
func (n Nodes) Cluster() flavor.Cluster { return n.Of }

// Call runs fn on a connection to the node and closes the connection. Its error, the
// connection's or fn's, as client.Describe words it, names the node; a connection that failed
// sent nothing.
func (n Nodes) Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
	if n.Check != nil {
		if err := n.Check(node); err != nil {
			return err
		}
	}
	conn, err := n.Dial(ctx, node)
	if err != nil {
		// fn never ran: nothing reached the node.
		return flavor.Named(node, client.Unsent(err))
	}
	defer conn.Close()
	return flavor.Named(node, client.Describe(fn(conn), n.Hints))
}

// ViaFirst calls fn on the first of the nodes named that answers, as flavor.ViaFirst does.
func (n Nodes) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return flavor.ViaFirst(ctx, n.Call, names, next, fn)
}
