package kubernetes

import (
	"errors"
	"slices"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
)

// fakeCluster is a cluster of nodes with the Node types given; "" for a node without one.
type fakeCluster struct {
	flavor.Cluster
	types map[string]string
	// apiServer is, by node, the images.apiServer of a Cluster document its config holds; none for a
	// node it does not name.
	apiServer map[string]string
	// partial is set for a cluster without fleet documents.
	partial bool
	// broken names the nodes whose config the fleet documents cannot read.
	broken map[string]bool
}

func (c fakeCluster) Partial() bool { return c.partial }

func (c fakeCluster) NodeNames() []string {
	var names []string
	for name := range c.types {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (c fakeCluster) Documents(name string) ([]config.Document, error) {
	if c.broken[name] {
		return nil, errors.New("node " + name + ": nodes/" + name + ".yaml: unparsable")
	}
	docs := []config.Document{{APIVersion: config.CoreAPI, Kind: "Host", Object: map[string]any{"spec": map[string]any{}}}}
	if kind := c.types[name]; kind != "" {
		docs = append(docs, config.Document{APIVersion: translate.API, Kind: "Node", Name: "default", Object: map[string]any{"spec": map[string]any{"type": kind}}})
	}
	if ref, ok := c.apiServer[name]; ok {
		docs = append(docs, config.Document{APIVersion: translate.API, Kind: "Cluster", Name: "default", Object: map[string]any{
			"spec": map[string]any{"images": map[string]any{"apiServer": ref}},
		}})
	}
	return docs, nil
}
