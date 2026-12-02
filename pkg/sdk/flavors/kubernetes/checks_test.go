package kubernetes_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/config"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/kubetest"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
)

// brokenCluster is a docCluster whose node broken has config that cannot be read.
type brokenCluster struct {
	docCluster
	broken string
}

func (c brokenCluster) Documents(name string) ([]config.Document, error) {
	if name == c.broken {
		return nil, errors.New("node " + name + ": nodes/" + name + ".yaml: unparsable")
	}
	return c.docCluster.Documents(name)
}

// apiServerDoc is a Cluster document whose images.apiServer is ref.
func apiServerDoc(ref string) string {
	return "---\napiVersion: kubernetes.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: default}\nspec: {images: {apiServer: " + ref + "}}\n"
}

// TestCheckClusterSkipsUnreadableNodes passes a cluster with a node whose config the cluster
// cannot read, which the commands that read it refuse, yet refuses two readable nodes whose
// Cluster specs differ.
func TestCheckClusterSkipsUnreadableNodes(t *testing.T) {
	var _ sdkflavor.ClusterChecks = sdkkubernetes.Flavor{}
	c := brokenCluster{docCluster{
		"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}") + apiServerDoc("a"),
		"w1":  kubetest.NodeDoc("w1", "{type: "+k8s.KindWorker+"}") + apiServerDoc("a"),
		"w2":  kubetest.NodeDoc("w2", "{type: "+k8s.KindWorker+"}"),
	}, "w2"}
	if err := (sdkkubernetes.Flavor{}).CheckCluster(c); err != nil {
		t.Errorf("CheckCluster = %v, want the broken node skipped", err)
	}
	c.docCluster["w1"] = kubetest.NodeDoc("w1", "{type: "+k8s.KindWorker+"}") + apiServerDoc("b")
	if err := (sdkkubernetes.Flavor{}).CheckCluster(c); err == nil || !strings.Contains(err.Error(), "cp1") || !strings.Contains(err.Error(), "w1") {
		t.Errorf("CheckCluster = %v, want cp1 and w1's Cluster specs refused", err)
	}
}

// A cluster without flannel warns of nothing.
func TestClusterWarningsWithoutFlannel(t *testing.T) {
	c := docCluster{"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}")}
	if got := (sdkkubernetes.Flavor{}).ClusterWarnings(c); len(got) != 0 {
		t.Errorf("ClusterWarnings = %q", got)
	}
}
