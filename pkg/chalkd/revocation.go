package chalkd

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/pki"
)

// lists are the revocation list and the retired names a node holds, as signed and decoded.
type lists struct {
	revocations, retired *nodev1.SignedList
	cutoffs              map[string]time.Time
	retiredNames         map[string]bool
}

// listsOf verifies both lists of a bundle against its OS CAs and decodes them. A bundle without a
// list holds none of it.
func listsOf(b *nodev1.TrustBundle, osCAs []*x509.Certificate) (lists, error) {
	l := lists{revocations: b.GetRevocations(), retired: b.GetRetired()}
	var rev clustersecrets.Revocations
	if err := decodeList("revocations", l.revocations, osCAs, &rev, &rev.Version); err != nil {
		return lists{}, err
	}
	var ret clustersecrets.Retired
	if err := decodeList("retired", l.retired, osCAs, &ret, &ret.Version); err != nil {
		return lists{}, err
	}
	l.cutoffs = map[string]time.Time{}
	for _, e := range rev.Entries {
		l.cutoffs[e.Name] = e.IssuedBefore
	}
	l.retiredNames = map[string]bool{}
	for _, name := range ret.Names {
		l.retiredNames[name] = true
	}
	return l, nil
}

// decodeList checks a signed list's signature against the OS CAs and decodes it into v, whose
// version must be the one the list is given as. A missing list decodes to nothing.
func decodeList(kind string, l *nodev1.SignedList, osCAs []*x509.Certificate, v any, version *uint64) error {
	if l == nil {
		return nil
	}
	if err := pki.VerifyList(osCAs, l.List, l.Signature); err != nil {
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

// newer keeps, of each list, the one of a higher version, l's on a tie: an OS CA's switch signs
// the lists anew without a new version.
func (l lists) newer(held lists) lists {
	if held.revocations.GetVersion() > l.revocations.GetVersion() {
		l.revocations, l.cutoffs = held.revocations, held.cutoffs
	}
	if held.retired.GetVersion() > l.retired.GetVersion() {
		l.retired, l.retiredNames = held.retired, held.retiredNames
	}
	return l
}

// refuses says why the lists refuse a certificate: its name is retired, or it was issued before
// its name's cutoff. nil passes it.
func (l lists) refuses(cert *x509.Certificate) error {
	name := cert.Subject.CommonName
	if l.retiredNames[name] {
		return fmt.Errorf("%s is retired (retired v%d)", name, l.retired.GetVersion())
	}
	if cutoff, ok := l.cutoffs[name]; ok {
		if issued := pki.IssuedAt(cert); issued.Before(cutoff) {
			return fmt.Errorf("issued %s, before the cutoff %s (revocations v%d)",
				issued.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339), l.revocations.GetVersion())
		}
	}
	return nil
}

// CheckRevoked refuses a peer certificate the node's lists refuse: a retired name, or one issued
// (pki.IssuedAt) before its name's cutoff. Nodes and OS CA clients are both checked by subject
// common name.
func (n *NodeCertificate) CheckRevoked(cert *x509.Certificate) error {
	return n.trust.Load().lists.refuses(cert)
}

// Issuable refuses a name the node's lists say no certificate is issued for now: a retired name,
// or one whose cutoff lies after now, which a certificate issued before it would not pass.
func (n *NodeCertificate) Issuable(name string, now time.Time) error {
	l := n.trust.Load().lists
	if l.retiredNames[name] {
		return fmt.Errorf("%s is retired (retired v%d); a replacement node needs a new name", name, l.retired.GetVersion())
	}
	if cutoff, ok := l.cutoffs[name]; ok && cutoff.After(now) {
		return fmt.Errorf("%s's cutoff %s lies ahead; it is renewed after it", name, cutoff.UTC().Format(time.RFC3339))
	}
	return nil
}

// TrustState is what the node trusts and refuses, as Status reports it; nil for a node that knows
// no cluster.
func (n *NodeCertificate) TrustState() *nodev1.TrustState {
	t := n.trust.Load()
	if t.cluster == "" {
		return nil
	}
	return &nodev1.TrustState{
		Cluster:            t.cluster,
		Generation:         t.generation,
		RevocationsVersion: t.revocations.GetVersion(),
		RetiredVersion:     t.retired.GetVersion(),
		// The first node CA of the trust bundle is the one that issues.
		NodeCaFingerprint: pki.Fingerprint(t.nodeCAs[0].Raw),
	}
}
