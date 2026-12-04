// Package kubernetes is chalkctl's Kubernetes flavor: the bootstrap, kubeconfig, etcd, cluster
// registry and node revocation commands, and the Kubernetes hooks of status, delivery, engine
// options and rotation advice, and the SDK flavor's rotations.
package kubernetes

import (
	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
)

// flavorName is the flavor's name: its commands without --cluster pick from the clusters of this
// flavor.
var flavorName = sdkkubernetes.Flavor{}.Name()

// Plugin is chalkctl's Kubernetes flavor.
type Plugin struct{}

// Flavor is the SDK's Kubernetes flavor.
func (*Plugin) Flavor() sdkflavor.Flavor { return sdkkubernetes.Flavor{} }

var (
	_ flavor.Plugin         = (*Plugin)(nil)
	_ flavor.Commands       = (*Plugin)(nil)
	_ flavor.Delivery       = (*Plugin)(nil)
	_ flavor.Options        = (*Plugin)(nil)
	_ flavor.RotationAdvice = (*Plugin)(nil)
)

// Title is the Kubernetes flavor's, which titles its commands in chalkctl's help.
func (*Plugin) Title() string { return "Kubernetes" }

// Commands are bootstrap, kubeconfig, etcd and registry, and node revoke, node unrevoke and node
// prune-revoked.
func (*Plugin) Commands(h flavor.Host) map[string][]*cobra.Command {
	return map[string][]*cobra.Command{
		"":     {bootstrapCommand(h), kubeconfigCommand(h), etcdCommand(h), registryCommand(h)},
		"node": {nodeRevokeCommand(h), nodeUnrevokeCommand(h), nodePruneRevokedCommand(h)},
	}
}
