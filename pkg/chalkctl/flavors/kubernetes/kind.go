package kubernetes

import (
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
)

// kindOf is what the node is in Kubernetes: the type its Node document names, a control plane or
// a worker; "" without one, as for a node without Kubernetes or of a partial cluster.
func kindOf(c flavor.Cluster, name string) (string, error) {
	docs, err := c.Documents(name)
	if err != nil {
		return "", err
	}
	return translate.NodeType(docs), nil
}

// nodesOf lists the cluster's nodes of a Kubernetes kind but skip, in name order.
func nodesOf(c flavor.Cluster, kind, skip string) ([]string, error) {
	var names []string
	for _, name := range c.NodeNames() {
		k, err := kindOf(c, name)
		if err != nil {
			return nil, err
		}
		if k == kind && name != skip {
			names = append(names, name)
		}
	}
	return names, nil
}
