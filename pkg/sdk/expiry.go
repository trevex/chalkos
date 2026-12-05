package sdk

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// Expiry is when the CA a rotation target replaces expires, and from when its rotation is due:
// RenewAt, two thirds into its lifetime, as pki.RenewAt has it. A group's is its earliest CA's.
type Expiry struct {
	Target   clustersecrets.Target
	NotAfter time.Time
	RenewAt  time.Time
}

// Due reports whether the rotation is due at now.
func (e Expiry) Due(now time.Time) bool { return !now.Before(e.RenewAt) }

// Expiries are when the CAs that issue for the cluster in the secrets expire, from the secrets
// and the declarations d of the cluster's images alone: the OS CA, the cluster's node CA, then
// each target of x509-ca materials, a group once at its earliest CA, in target order. Each is the
// CA presently issuing, not a certificate accepted besides it during a rotation, which never
// outlives the rotation that replaces it.
func Expiries(s clustersecrets.Secrets, cluster string, d *materials.Declarations) ([]Expiry, error) {
	var list []Expiry
	add := func(t clustersecrets.Target, certificate string) error {
		cert, err := pki.ParseCertificate([]byte(certificate))
		if err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
		e := Expiry{Target: t, NotAfter: cert.NotAfter, RenewAt: pki.RenewAt(cert)}
		if i := slices.IndexFunc(list, func(x Expiry) bool { return x.Target == t }); i >= 0 {
			if e.NotAfter.Before(list[i].NotAfter) {
				list[i] = e
			}
			return nil
		}
		list = append(list, e)
		return nil
	}
	if err := add(clustersecrets.Target{Name: clustersecrets.TargetOSCA}, s.OSCA.Certificate); err != nil {
		return nil, err
	}
	c, err := s.ClusterOf(cluster)
	if err != nil {
		return nil, err
	}
	if err := add(clustersecrets.Target{Cluster: cluster, Name: clustersecrets.TargetNodeCA}, c.NodeCA.Current.Certificate); err != nil {
		return nil, err
	}
	if d == nil {
		return list, nil
	}
	for _, name := range slices.Sorted(maps.Keys(d.Materials)) {
		m, have := d.Materials[name], c.Materials[name]
		if m.Type != materials.X509CA || have == nil || have.Type != materials.X509CA {
			continue
		}
		target := name
		if m.Group != "" {
			target = m.Group
		}
		if err := add(clustersecrets.Target{Cluster: cluster, Name: target}, have.Current.Certificate); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(list[2:], func(a, b Expiry) int {
		if a.Target.Name < b.Target.Name {
			return -1
		}
		if a.Target.Name > b.Target.Name {
			return 1
		}
		return 0
	})
	return list, nil
}
