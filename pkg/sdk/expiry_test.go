package sdk

import (
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// casFlavor reports one CA of its own.
type casFlavor struct{ e flavor.Expiry }

func (casFlavor) Name() string { return "cas" }
func (f casFlavor) CAs(clustersecrets.Secrets, string) ([]flavor.Expiry, error) {
	return []flavor.Expiry{f.e}, nil
}

// Expiries reports the OS CA and the node CA with their windows and rotations, then the flavors'
// CAs.
func TestExpiries(t *testing.T) {
	s := secretstest.Kubernetes(t, "lab", time.Now())
	osCA, _ := pki.ParseCertificate([]byte(s.OSCA.Certificate))
	nodeCA, _ := pki.ParseCertificate([]byte(secretstest.NodeCA(t, s).Certificate))
	fca := flavor.Expiry{Name: "flavor CA", Kind: "flavor-ca"}
	got, err := Expiries(flavor.Set{casFlavor{fca}}, s, "lab")
	if err != nil {
		t.Fatal(err)
	}
	want := []flavor.Expiry{
		{Name: client.NameOSCA, Kind: clustersecrets.RotateOSCA, NotAfter: osCA.NotAfter, WarnAt: osCA.NotAfter.Add(-pki.CAWarning)},
		{Name: client.NameNodeCA, Kind: clustersecrets.RotateNodeCA, NotAfter: nodeCA.NotAfter, WarnAt: nodeCA.NotAfter.Add(-pki.NodeCAWarning)},
		fca,
	}
	if len(got) != len(want) {
		t.Fatalf("Expiries = %v, want %v", got, want)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Kind != want[i].Kind || !got[i].NotAfter.Equal(want[i].NotAfter) || !got[i].WarnAt.Equal(want[i].WarnAt) {
			t.Errorf("Expiries[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
