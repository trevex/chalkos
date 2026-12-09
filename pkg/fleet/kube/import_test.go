package kube

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigObjectName(t *testing.T) {
	dir := "/lab"
	for _, c := range []struct{ cluster, file, want, err string }{
		{"edge", "/lab/router/router.yaml", "edge-router-router", ""},
		{"lab", "/lab/nodes/node1.yaml", "lab-nodes-node1", ""},
		{"lab", "/lab/cluster/cluster.yaml", "lab-cluster-cluster", ""},
		{"lab", "/lab/BGP_Fabric.v2.yml", "lab-bgp-fabric-v2", ""},
		{"lab", "/shared/time.yaml", "lab-shared-time", ""},
		// Export writes <cluster>/<name without its prefix>.yaml: a round trip keeps the name.
		{"edge", "/lab/edge/router-router.yaml", "edge-router-router", ""},
		{"lab", "/lab/" + strings.Repeat("a", 260) + ".yaml", "", "object name"},
	} {
		got, err := ConfigObjectName(c.cluster, dir, filepath.FromSlash(c.file))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: err %v", c.file, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.file, got, err, c.want)
		}
	}
}
