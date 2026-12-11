package rotation

import (
	"fmt"
	"slices"
	"strings"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Trusts checks that a node's status reports the entry of name with exactly the fingerprints
// want and, when issuing is given, that value as the one that issues.
func Trusts(st *nodev1.StatusResponse, name string, want []string, issuing string) error {
	for _, t := range st.Trust {
		if t.Name != name {
			continue
		}
		if !sameFingerprints(t.Fingerprints, want) {
			return fmt.Errorf("trusts %d %s values, not the %d of the secrets", len(t.Fingerprints), name, len(want))
		}
		if issuing != "" && t.Issuing != issuing {
			return fmt.Errorf("issues with another %s than the secrets do", name)
		}
		return nil
	}
	return fmt.Errorf("reports no %s", name)
}

// sameFingerprints reports whether a and b hold the same fingerprints, in any order.
func sameFingerprints(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// UnitsRestarted checks that the node's status lists none of units as pending: units granted
// materials that failed, or did not start again since their files last changed, and so may still
// use the values before. A delivery of materials restarts them. Check it after a delivery of
// materials, with the units granted the materials it waits for: a node that holds them confirms
// nothing while such a unit runs with the old ones. Nil units, as when the caller cannot tell
// which units are granted those materials, waits for every pending unit. A node that could not tell which units are
// pending, whose status carries an error of its materials section, confirms nothing either. Its
// error for pending units is a *PendingUnitsError.
func UnitsRestarted(name string, st *nodev1.StatusResponse, units []string) error {
	for _, e := range st.GetErrors() {
		if e.GetSection() == "materials" {
			return fmt.Errorf("its materials are unknown, so it cannot tell whether its granted units run with them: %s; see chalkctl status %s", e.GetMessage(), name)
		}
	}
	var pending []string
	for _, u := range st.GetMaterials().GetPendingUnits() {
		if units == nil || slices.Contains(units, u) {
			pending = append(pending, u)
		}
	}
	if len(pending) > 0 {
		return &PendingUnitsError{Node: name, Units: pending}
	}
	return nil
}

// PendingUnitsError is the error of a node whose status lists pending units.
type PendingUnitsError struct {
	Node  string
	Units []string
}

func (e *PendingUnitsError) Error() string {
	return fmt.Sprintf("%s failed or did not restart with the delivered materials; check with chalkctl logs %s --unit=%s, see chalkctl status %s", strings.Join(e.Units, ", "), e.Node, e.Units[0], e.Node)
}

// CertificateOf returns the status of the node's certificate of the name.
func CertificateOf(st *nodev1.StatusResponse, name string) *nodev1.CertificateStatus {
	for _, c := range st.Certificates {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// IssuedBy checks that the node's certificate of the name was issued by the CA of the
// fingerprint.
func IssuedBy(st *nodev1.StatusResponse, name, issuer string) error {
	c := CertificateOf(st, name)
	switch {
	case c == nil:
		return fmt.Errorf("reports no %s certificate", name)
	case c.Issuer != issuer:
		return fmt.Errorf("its %s certificate is not issued by the CA that issues now", name)
	}
	return nil
}

// FingerprintOf is the fingerprint of a PEM certificate.
func FingerprintOf(certificate string) (string, error) {
	cert, err := pki.ParseCertificate([]byte(certificate))
	if err != nil {
		return "", err
	}
	return pki.Fingerprint(cert.Raw), nil
}
