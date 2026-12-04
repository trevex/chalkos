package sdk

import (
	"fmt"
	"time"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Expiries are when the CAs that issue for the cluster in the secrets expire, from the secrets
// alone: the OS CA, the node CA, then every flavor's that implements flavor.CAs, in the flavors'
// order. Each is the
// CA presently issuing, not a certificate accepted besides it during a rotation: a rotation ends
// by switching every node to one CA and forgetting the other, so an accepted CA never outlives
// the rotation that replaces or revokes it, and reporting its expiry would warn of a date the
// rotation already overtakes.
func Expiries(flavors flavor.Set, s clustersecrets.Secrets, cluster string) ([]flavor.Expiry, error) {
	osCA, err := NewExpiry(client.NameOSCA, clustersecrets.RotateOSCA, s.OSCA.Certificate, pki.CAWarning)
	if err != nil {
		return nil, err
	}
	ca, err := s.NodeCAOf(cluster)
	if err != nil {
		return nil, err
	}
	nodeCA, err := NewExpiry(client.NameNodeCA, clustersecrets.RotateNodeCA, ca.Certificate, pki.NodeCAWarning)
	if err != nil {
		return nil, err
	}
	list := []flavor.Expiry{osCA, nodeCA}
	for _, c := range flavor.Hooks[flavor.CAs](flavors) {
		more, err := c.CAs(s, cluster)
		if err != nil {
			return nil, err
		}
		list = append(list, more...)
	}
	return list, nil
}

// NewExpiry is the expiry of the CA of the PEM certificate, reported window before it expires.
func NewExpiry(name string, kind clustersecrets.RotationKind, certificate string, window time.Duration) (flavor.Expiry, error) {
	cert, err := pki.ParseCertificate([]byte(certificate))
	if err != nil {
		return flavor.Expiry{}, fmt.Errorf("the %s: %w", name, err)
	}
	return flavor.Expiry{Name: name, Kind: kind, NotAfter: cert.NotAfter, WarnAt: cert.NotAfter.Add(-window)}, nil
}
