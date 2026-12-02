package kubernetes

import (
	"context"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/client"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

var _ sdkflavor.Roles = Flavor{}

// DeclaredRole reads the node's type from its Node document: a control plane coordinates.
func (Flavor) DeclaredRole(c sdkflavor.Cluster, node string) (sdkflavor.Role, error) {
	kind, err := KindOf(c, node)
	if err != nil || kind == "" {
		return sdkflavor.Role{}, err
	}
	return sdkflavor.Role{Names: []string{kind}, Coordinator: kind == k8s.KindControlPlane}, nil
}

// ObservedRole reads the node's part in its cluster: a control plane coordinates, and a node that
// is part of the cluster, so its Node exists, is a member, held by a cordon.
func (Flavor) ObservedRole(ctx context.Context, conn *client.Conn) (sdkflavor.Role, error) {
	k, err := Status(ctx, conn)
	if err != nil {
		return sdkflavor.Role{}, err
	}
	var names []string
	if k.Kind != "" {
		names = []string{k.Kind}
	}
	return sdkflavor.Role{Names: names, Coordinator: k.Kind == k8s.KindControlPlane, Member: InCluster(k), Held: "cordoned"}, nil
}

// InCluster reports whether the node of the Kubernetes status is part of its cluster, so its Node
// exists: it bootstrapped it or joined it.
func InCluster(k *kubernetesv1.StatusResponse) bool {
	switch k.GetPhase() {
	case kubernetesv1.Phase_PHASE_BOOTSTRAPPED, kubernetesv1.Phase_PHASE_JOINED:
		return true
	}
	return false
}
