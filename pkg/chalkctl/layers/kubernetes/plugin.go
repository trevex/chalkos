// Package kubernetes is chalkctl's Kubernetes layer: the bootstrap, kubeconfig, etcd, cluster
// registry and node revocation commands, and the Kubernetes hooks of status, inventory checks,
// delivery, upgrade, rollout and rotation advice, and the SDK layer's rotations. Its Rollout hooks
// hold the cluster to Kubernetes's version skew policy.
package kubernetes

import (
	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkctl/layer"
	"github.com/trevex/chalkos/pkg/sdk"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/layers/kubernetes"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
)

// Plugin is chalkctl's Kubernetes layer.
type Plugin struct{ sdkkubernetes.Layer }

var (
	_ layer.Plugin          = (*Plugin)(nil)
	_ layer.Commands        = (*Plugin)(nil)
	_ layer.Status          = (*Plugin)(nil)
	_ sdk.ImageFacts        = (*Plugin)(nil)
	_ sdk.Documents         = (*Plugin)(nil)
	_ sdk.Payloads          = (*Plugin)(nil)
	_ layer.Delivery        = (*Plugin)(nil)
	_ layer.Upgrade         = (*Plugin)(nil)
	_ layer.UpgradeFlags    = (*Plugin)(nil)
	_ layer.Coordinators    = (*Plugin)(nil)
	_ sdkrotation.Rotations = (*Plugin)(nil)
	_ sdkrotation.Revoking  = (*Plugin)(nil)
	_ layer.RotationAdvice  = (*Plugin)(nil)
	_ layer.Rollout         = (*Plugin)(nil)
	_ layer.Inventory       = (*Plugin)(nil)
)

// Title is the Kubernetes layer's, which titles its commands in chalkctl's help.
func (*Plugin) Title() string { return "Kubernetes" }

// Commands are bootstrap, kubeconfig, etcd and registry, and node revoke, node unrevoke and node
// prune-revoked.
func (*Plugin) Commands(h layer.Host) map[string][]*cobra.Command {
	return map[string][]*cobra.Command{
		"":     {bootstrapCommand(h), kubeconfigCommand(h), etcdCommand(h), registryCommand(h)},
		"node": {nodeRevokeCommand(h), nodeUnrevokeCommand(h), nodePruneRevokedCommand(h)},
	}
}
