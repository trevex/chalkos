package kubernetes

import (
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/kubernetes/kubetest"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/materials"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkmaterials "github.com/trevex/chalkos/pkg/sdk/materials"
)

// A node's materials follow its role: a worker gets the CAs' certificates and its kubelet's
// client certificate, a control plane every material with its key and the node CA.
func TestMaterialsFollowTheRole(t *testing.T) {
	now := time.Now()
	secrets := secretstest.Kubernetes(t, "lab", now)
	for kind, want := range map[string]int{"worker": 3, "controlplane": 7} {
		docs, err := config.Parse(strings.NewReader(kubetest.NodeDoc("n1", "{type: "+kind+"}")))
		if err != nil {
			t.Fatal(err)
		}
		ms, err := sdkmaterials.For(sdkflavor.Set{Flavor{}}, secrets, "lab", secretstest.KubernetesDeclarations(), "n1", docs, now)
		if err != nil || len(ms.GetMaterials()) != want {
			t.Fatalf("%s: %v, %v", kind, ms, err)
		}
		s, err := kpki.ReadSecrets(materials.Reader(ms))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(kind, "n1"); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
}
