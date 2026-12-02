package main

import (
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/router"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
)

// plugins are the flavors compiled into this chalkd, bound to node.
func plugins(node flavor.Node) []flavor.Plugin {
	return []flavor.Plugin{kubernetes.New(node, kubernetes.Options{}), router.New(node, router.Options{})}
}

// registry is the registry of the flavors this chalkd serves, bound to node, for an image of the
// flavor its flavor file names.
func registry(node flavor.Node) (*flavor.Registry, error) {
	f, err := imageflavor.Read(imageflavor.File)
	if err != nil {
		return nil, err
	}
	return flavor.NewRegistry(f, plugins(node)...)
}
