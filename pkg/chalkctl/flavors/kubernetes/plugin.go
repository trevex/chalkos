// Package kubernetes is chalkctl's Kubernetes flavor: the bootstrap, kubeconfig, etcd, cluster
// registry and node revocation commands, and the Kubernetes hooks of status, inventory checks,
// delivery, upgrade, rollout and rotation advice, and the SDK flavor's rotations. Its Rollout hooks
// hold the cluster to Kubernetes's version skew policy.
package kubernetes

import (
	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
)

// Plugin is chalkctl's Kubernetes flavor.
type Plugin struct{ sdkkubernetes.Flavor }

var (
	_ flavor.Plugin         = (*Plugin)(nil)
	_ flavor.Commands       = (*Plugin)(nil)
	_ flavor.Status         = (*Plugin)(nil)
	_ sdkflavor.ImageFacts  = (*Plugin)(nil)
	_ sdkflavor.Documents   = (*Plugin)(nil)
	_ sdkflavor.Payloads    = (*Plugin)(nil)
	_ flavor.Delivery       = (*Plugin)(nil)
	_ flavor.Upgrade        = (*Plugin)(nil)
	_ flavor.UpgradeFlags   = (*Plugin)(nil)
	_ flavor.Coordinators   = (*Plugin)(nil)
	_ sdkrotation.Rotations = (*Plugin)(nil)
	_ sdkrotation.Revoking  = (*Plugin)(nil)
	_ flavor.RotationAdvice = (*Plugin)(nil)
	_ flavor.Rollout        = (*Plugin)(nil)
	_ flavor.Inventory      = (*Plugin)(nil)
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
