package kubernetes

import (
	"testing"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Exported for the external tests, which import chalkd's Kubernetes plugin, through the fixtures
// of node_test.go and image_test.go, and so can't live in this package.
var EtcdMemberRefusal = etcdMemberRefusal

// StatusNodes are nodes of the cluster c whose Kubernetes status the map gives, as
// KubernetesService.Status answers it; a node the map lacks does not answer.
func StatusNodes(t *testing.T, c sdkflavor.Cluster, statuses map[string]*kubernetesv1.StatusResponse) sdkflavor.Nodes {
	return newStatusNodes(t, c, statuses)
}
