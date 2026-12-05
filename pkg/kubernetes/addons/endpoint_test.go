package addons

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/kubernetes"
)

// kube-proxy's kubeconfig names the cluster's endpoint as its URL gives it: the Endpoint's host
// when it has one, its address otherwise.
func TestKubeProxyServerIsTheEndpoint(t *testing.T) {
	for _, server := range []string{"https://10.0.0.11:6443", "https://k8s.example.com:6443"} {
		c, err := kubernetes.ReadCluster("testdata/ipv4/cluster.json")
		if err != nil {
			t.Fatal(err)
		}
		c.Endpoint = server
		objects, err := Render(c)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(objects)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `\"server\":\"`+server+`\"`) {
			t.Errorf("no kubeconfig names the server %s", server)
		}
	}
}
