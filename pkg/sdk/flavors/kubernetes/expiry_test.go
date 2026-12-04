package kubernetes

import (
	"slices"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/pki"
)

// The Kubernetes flavor reports its four CAs, each replaced by the rotation of the Kubernetes CAs,
// with a year's window.
func TestCAs(t *testing.T) {
	s := secretstest.Kubernetes(t, "lab", time.Now())
	got, err := Flavor{}.CAs(s, "lab")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range got {
		names = append(names, e.Name)
		if e.Kind != clustersecrets.RotateKubernetesCA || !e.WarnAt.Equal(e.NotAfter.Add(-pki.CAWarning)) {
			t.Errorf("%s: kind %s, window %v", e.Name, e.Kind, e.NotAfter.Sub(e.WarnAt))
		}
	}
	if want := []string{kpki.NameKubernetesCA, kpki.NameFrontProxyCA, kpki.NameEtcdCA, kpki.NameKubeletServingCA}; !slices.Equal(names, want) {
		t.Errorf("names %v, want %v", names, want)
	}
}
