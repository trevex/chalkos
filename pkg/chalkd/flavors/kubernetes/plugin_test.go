package kubernetes

import (
	"path/filepath"
	"testing"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor/flavortest"
	"github.com/trevex/chalkos/pkg/flavor"
)

// TestKubernetesAPIPermissions holds the Kubernetes flavor's API to the plugin's permissions as
// chalkd's TestNodeAPIPermissions holds the node API.
func TestKubernetesAPIPermissions(t *testing.T) {
	p := New(nil, Options{})
	service := kubernetesv1.File_chalkos_kubernetes_v1_kubernetes_proto.Services().ByName("KubernetesService")
	// The console reads the Kubernetes status and takes no action of the flavor.
	flavortest.CheckAPI(t, filepath.Join("..", "..", "..", "..", "api", "chalkos", "kubernetes", "v1", "kubernetes.proto"), service, p.Permissions(), flavor.Kubernetes)
}
