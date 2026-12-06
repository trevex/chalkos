package rotation

import (
	"fmt"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// runCluster is a run's nodes as its flavors read a cluster: its name and every node with its
// documents.
type runCluster struct {
	name  string
	nodes []Node
}

func (c runCluster) Name() string  { return c.name }
func (c runCluster) Partial() bool { return false }

func (c runCluster) NodeNames() []string {
	names := make([]string, 0, len(c.nodes))
	for _, n := range c.nodes {
		names = append(names, n.Name)
	}
	slices.Sort(names)
	return names
}

func (c runCluster) Documents(node string) ([]config.Document, error) {
	for _, n := range c.nodes {
		if n.Name == node {
			return n.Documents, nil
		}
	}
	return nil, fmt.Errorf("%s takes no part in the rotation", node)
}

// Cluster is the run's nodes as a cluster.
func (r *Run) Cluster() flavor.Cluster { return runCluster{r.cluster, r.nodes} }

var _ flavor.Nodes = (*Run)(nil)
