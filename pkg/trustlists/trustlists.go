// Package trustlists is the revocation list and the retired names as the secrets file signs them
// and nodes keep them, trust.json, which holds them on a node, and the check that refuses a
// certificate by them. chalkd and the cluster registry both refuse by it.
package trustlists

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Revocation is a cutoff: node and client certificates of Name issued before IssuedBefore (by
// pki.IssuedAt) are refused everywhere; a certificate issued later is valid, so a node reinstalled
// under its name works again.
type Revocation struct {
	Name         string    `json:"name"`
	IssuedBefore time.Time `json:"issuedBefore"`
	Reason       string    `json:"reason,omitempty"`
}

// Revocations is the revocation list.
type Revocations struct {
	Version uint64       `json:"version"`
	Entries []Revocation `json:"entries"`
}

// Retired is the list of names that can never be issued again.
type Retired struct {
	Version uint64   `json:"version"`
	Names   []string `json:"names"`
}

// SignedList is a list as the secrets file keeps and nodes receive it: its JSON and the cluster
// CA's signature over those bytes.
type SignedList struct {
	Version   uint64 `json:"version"`
	List      []byte `json:"list"`
	Signature []byte `json:"signature"`
}

// File is trust.json, the cluster, its node issuers, the trust generation and the lists a node
// holds. The lists are kept as signed, so whoever reads the file verifies them again.
type File struct {
	Cluster     string      `json:"cluster"`
	NodeIssuer  string      `json:"nodeIssuer"`
	Generation  uint64      `json:"generation,omitempty"`
	Revocations *SignedList `json:"revocations,omitempty"`
	Retired     *SignedList `json:"retired,omitempty"`
	// CrossSigned is the new cluster CA cross-signed by the old one, PEM, during a rotation of
	// the cluster CA until its finish.
	CrossSigned string `json:"crossSigned,omitempty"`
}

// Lists are the revocation list and the retired names, verified and decoded. A list not given is
// empty, of version zero.
type Lists struct {
	Revocations Revocations
	Retired     Retired
}

// Verify checks both lists' signatures against the cluster CAs and decodes them.
func Verify(revocations, retired *SignedList, clusterCAs []*x509.Certificate) (Lists, error) {
	var l Lists
	if err := verify("revocations", revocations, clusterCAs, &l.Revocations, &l.Revocations.Version); err != nil {
		return Lists{}, err
	}
	if err := verify("retired", retired, clusterCAs, &l.Retired, &l.Retired.Version); err != nil {
		return Lists{}, err
	}
	return l, nil
}

// verify checks a signed list's signature against the cluster CAs and decodes it into v, whose
// version must be the one the list is given as. A missing list decodes to nothing.
func verify(kind string, l *SignedList, clusterCAs []*x509.Certificate, v any, version *uint64) error {
	if l == nil {
		return nil
	}
	if err := pki.VerifyList(clusterCAs, l.List, l.Signature); err != nil {
		return fmt.Errorf("%s v%d: %w", kind, l.Version, err)
	}
	d := json.NewDecoder(bytes.NewReader(l.List))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s v%d: parse the list: %w", kind, l.Version, err)
	}
	if *version != l.Version {
		return fmt.Errorf("%s v%d: the list says it is version %d", kind, l.Version, *version)
	}
	return nil
}

// IsRetired reports whether the name is retired.
func (l Lists) IsRetired(name string) bool { return slices.Contains(l.Retired.Names, name) }

// Cutoff is the name's cutoff, if it has one.
func (l Lists) Cutoff(name string) (time.Time, bool) {
	i := slices.IndexFunc(l.Revocations.Entries, func(e Revocation) bool { return e.Name == name })
	if i < 0 {
		return time.Time{}, false
	}
	return l.Revocations.Entries[i].IssuedBefore, true
}

// Refuses says why the lists refuse a certificate, by its subject's common name: its name is
// retired, or it was issued before its name's cutoff. nil passes it.
func (l Lists) Refuses(cert *x509.Certificate) error {
	name := cert.Subject.CommonName
	if l.IsRetired(name) {
		return fmt.Errorf("%s is retired (retired v%d)", name, l.Retired.Version)
	}
	if cutoff, ok := l.Cutoff(name); ok {
		if issued := pki.IssuedAt(cert); issued.Before(cutoff) {
			return fmt.Errorf("issued %s, before the cutoff %s (revocations v%d)",
				issued.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339), l.Revocations.Version)
		}
	}
	return nil
}
