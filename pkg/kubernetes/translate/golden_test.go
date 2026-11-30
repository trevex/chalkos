package translate

import (
	"testing"

	"github.com/trevex/chalkos/pkg/internal/golden"
	"github.com/trevex/chalkos/pkg/kubernetes"
)

// release stands in the golden file for the Kubernetes release of the homelab: update-pins moves
// the images the homelab's documents pin to each new patch release, and the golden file would
// otherwise name the release before it.
const release = "homelab-release"

// The homelab worker's documents on the homelab's image give the whole cluster in
// testdata/homelab-w1-cluster.json. The image carries the release its API server image names.
func TestClusterHomelabWorker(t *testing.T) {
	docs := homelabSet(t, "w1").Documents()
	var spec struct {
		Images struct {
			APIServer string `json:"apiServer"`
		} `json:"images"`
	}
	cluster := docs.Of(API, "Cluster")
	if len(cluster) != 1 {
		t.Fatalf("the homelab worker has %d Cluster documents, want 1", len(cluster))
	}
	if err := cluster[0].DecodeSpec(&spec); err != nil {
		t.Fatal(err)
	}
	v, err := kubernetes.Images{KubeAPIServer: spec.Images.APIServer}.APIServerVersion()
	if err != nil {
		t.Fatal(err)
	}
	c, err := Cluster(docs, kubernetes.Image{Version: v.String(), CNI: kubernetes.CNIFlannel})
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != v.String() || c.APIServerVersion != v.Release() {
		t.Fatalf("version %q, API server version %q, want both %s", c.Version, c.APIServerVersion, v)
	}
	c.Version, c.APIServerVersion = release, release
	golden.Check(t, "testdata/homelab-w1-cluster.json", golden.JSON(t, c))
}
