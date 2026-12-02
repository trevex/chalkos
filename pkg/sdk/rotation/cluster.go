package rotation

import (
	"fmt"
	"slices"

	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// runCluster is a run's nodes as its flavors read a cluster: every node with its documents.
type runCluster []Node

func (c runCluster) Name() string  { return "" }
func (c runCluster) Partial() bool { return false }

func (c runCluster) NodeNames() []string {
	names := make([]string, 0, len(c))
	for _, n := range c {
		names = append(names, n.Name)
	}
	slices.Sort(names)
	return names
}

func (c runCluster) Documents(node string) ([]config.Document, error) {
	for _, n := range c {
		if n.Name == node {
			return n.Documents, nil
		}
	}
	return nil, fmt.Errorf("%s takes no part in the rotation", node)
}

// Cluster is the run's nodes as a cluster.
func (r *Run) Cluster() flavor.Cluster { return runCluster(r.nodes) }

var _ flavor.Nodes = (*Run)(nil)
