package sdk

import (
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/pki"
)

// casFlavor reports one CA of its own.
type casFlavor struct{ e Expiry }

func (casFlavor) Name() string                                   { return "cas" }
func (f casFlavor) CAs(clustersecrets.Secrets) ([]Expiry, error) { return []Expiry{f.e}, nil }

// Expiries reports the OS CA and the node CA with their windows and rotations, then the flavors'
// CAs.
func TestExpiries(t *testing.T) {
	s, err := clustersecrets.Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	osCA, _ := pki.ParseCertificate([]byte(s.OSCA.Certificate))
	nodeCA, _ := pki.ParseCertificate([]byte(s.NodeCA.Certificate))
	flavor := Expiry{Name: "flavor CA", Kind: "flavor-ca"}
	got, err := Expiries([]Flavor{casFlavor{flavor}}, s)
	if err != nil {
		t.Fatal(err)
	}
	want := []Expiry{
		{Name: client.NameOSCA, Kind: clustersecrets.RotateOSCA, NotAfter: osCA.NotAfter, WarnAt: osCA.NotAfter.Add(-pki.CAWarning)},
		{Name: client.NameNodeCA, Kind: clustersecrets.RotateNodeCA, NotAfter: nodeCA.NotAfter, WarnAt: nodeCA.NotAfter.Add(-pki.NodeCAWarning)},
		flavor,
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

// Expiring reports whether an expiry's window has begun at now, as chalkd does: not yet at
// WarnAt itself.
func TestExpiring(t *testing.T) {
	now := time.Now()
	e := Expiry{NotAfter: now.Add(48 * time.Hour), WarnAt: now.Add(24 * time.Hour)}
	if e.Expiring(now) || e.Expiring(e.WarnAt) || !e.Expiring(now.Add(25*time.Hour)) {
		t.Error("Expiring does not follow WarnAt")
	}
}
