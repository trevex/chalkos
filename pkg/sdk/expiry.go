package sdk

import (
	"fmt"
	"time"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/pki"
)

// Expiry is when a CA of the secrets expires and from when it is reported as expiring, with the
// rotation that replaces it.
type Expiry struct {
	// Name is the CA's, as a node's status names it, such as "OS CA".
	Name string
	// Kind is the rotation that replaces the CA.
	Kind     clustersecrets.RotationKind
	NotAfter time.Time
	// WarnAt is when chalkd starts reporting the CA as expiring: a year before NotAfter, 18
	// months for the node CA.
	WarnAt time.Time
}

// Expiring reports whether the CA is reported as expiring at now: after WarnAt, as chalkd
// reports a CA with less than the warning window left.
func (e Expiry) Expiring(now time.Time) bool { return now.After(e.WarnAt) }

// CAs is a flavor whose CAs the secrets hold, as the Kubernetes CAs.
type CAs interface {
	// CAs are when the flavor's CAs of the secrets expire.
	CAs(s clustersecrets.Secrets) ([]Expiry, error)
}

// Expiries are when the CAs that issue in the secrets expire, from the secrets alone: the OS CA,
// the node CA, then every flavor's that implements CAs, in the flavors' order. Each is the CA
// presently issuing, not a certificate accepted besides it during a rotation: a rotation ends by
// switching every node to one CA and forgetting the other, so an accepted CA never outlives the
// rotation that replaces or revokes it, and reporting its expiry would warn of a date the
// rotation already overtakes.
func Expiries(flavors []Flavor, s clustersecrets.Secrets) ([]Expiry, error) {
	osCA, err := NewExpiry(client.NameOSCA, clustersecrets.RotateOSCA, s.OSCA.Certificate, pki.CAWarning)
	if err != nil {
		return nil, err
	}
	nodeCA, err := NewExpiry(client.NameNodeCA, clustersecrets.RotateNodeCA, s.NodeCA.Certificate, pki.NodeCAWarning)
	if err != nil {
		return nil, err
	}
	list := []Expiry{osCA, nodeCA}
	for _, f := range flavors {
		c, ok := f.(CAs)
		if !ok {
			continue
		}
		more, err := c.CAs(s)
		if err != nil {
			return nil, err
		}
		list = append(list, more...)
	}
	return list, nil
}

// NewExpiry is the expiry of the CA of the PEM certificate, reported window before it expires.
func NewExpiry(name string, kind clustersecrets.RotationKind, certificate string, window time.Duration) (Expiry, error) {
	cert, err := pki.ParseCertificate([]byte(certificate))
	if err != nil {
		return Expiry{}, fmt.Errorf("the %s: %w", name, err)
	}
	return Expiry{Name: name, Kind: kind, NotAfter: cert.NotAfter, WarnAt: cert.NotAfter.Add(-window)}, nil
}
