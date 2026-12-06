package rotation

import (
	"slices"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// A run's nodes are a cluster to its flavors: every node with its documents, never partial.
func TestRunIsNodesOfACluster(t *testing.T) {
	var _ flavor.Nodes = (*Run)(nil)
	c := runCluster{"lab", []Node{{Name: "w1", Documents: []config.Document{{Kind: "Node"}}}, {Name: "cp1"}}}
	if c.Name() != "lab" || c.Partial() || !slices.Equal(c.NodeNames(), []string{"cp1", "w1"}) {
		t.Errorf("NodeNames %v, partial %v", c.NodeNames(), c.Partial())
	}
	if docs, err := c.Documents("w1"); err != nil || len(docs) != 1 {
		t.Errorf("Documents(w1) = %v, %v", docs, err)
	}
	if _, err := c.Documents("x"); err == nil {
		t.Error("a node outside the run has documents")
	}
}
