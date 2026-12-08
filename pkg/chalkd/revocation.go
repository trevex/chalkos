package chalkd

import (
	"bytes"
	"crypto/x509"
	"fmt"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/trustlists"
)

// lists are the revocation list and the retired names a node holds, as signed and decoded.
type lists struct {
	revocations, retired *nodev1.SignedList
	trustlists.Lists
}

// listsOf verifies both lists of a bundle against its cluster CAs and decodes them. A bundle
// without a list holds none of it.
func listsOf(b *nodev1.TrustBundle, clusterCAs []*x509.Certificate) (lists, error) {
	l := lists{revocations: b.GetRevocations(), retired: b.GetRetired()}
	var err error
	l.Lists, err = trustlists.Verify(fileList(l.revocations), fileList(l.retired), clusterCAs)
	return l, err
}

// fileList is a signed list as trust.json keeps it; nil for none.
func fileList(l *nodev1.SignedList) *trustlists.SignedList {
	if l == nil {
		return nil
	}
	return &trustlists.SignedList{Version: l.Version, List: l.List, Signature: l.Signature}
}

// newer keeps, of each list, the one of a higher version, l's on a tie: a cluster CA's switch signs
// the lists anew without a new version. A tie whose lists differ, rather than their signatures, is
// refused: the bundle comes from a copy of the secrets file that went on apart from the one the
// node's list came from, and taking it would take back what the node's list says.
func (l lists) newer(held lists) (lists, error) {
	if err := diverged("revocations", l.revocations, held.revocations); err != nil {
		return lists{}, err
	}
	if err := diverged("retired", l.retired, held.retired); err != nil {
		return lists{}, err
	}
	if held.revocations.GetVersion() > l.revocations.GetVersion() {
		l.revocations, l.Lists.Revocations = held.revocations, held.Lists.Revocations
	}
	if held.retired.GetVersion() > l.retired.GetVersion() {
		l.retired, l.Lists.Retired = held.retired, held.Lists.Retired
	}
	return l, nil
}

// diverged refuses a list that came of the version of the one held but with other contents.
func diverged(kind string, came, held *nodev1.SignedList) error {
	if came.GetVersion() != held.GetVersion() || bytes.Equal(came.GetList(), held.GetList()) {
		return nil
	}
	return fmt.Errorf("%s v%d: the bundle's list differs from the one the node holds at the same version; the secrets file is a diverged copy",
		kind, came.GetVersion())
}

// CheckRevoked refuses a peer certificate the node's lists refuse: a retired name, or one issued
// (pki.IssuedAt) before its name's cutoff. Nodes and cluster CA clients are both checked by subject
// common name.
func (n *NodeCertificate) CheckRevoked(cert *x509.Certificate) error {
	return n.trust.Load().Refuses(cert)
}

// Issuable refuses a name the node's lists say no certificate is issued for now: a retired name,
// or one whose cutoff lies after now, which a certificate issued before it would not pass.
func (n *NodeCertificate) Issuable(name string, now time.Time) error {
	l := n.trust.Load().lists
	if l.IsRetired(name) {
		return fmt.Errorf("%s is retired (retired v%d); a replacement node needs a new name", name, l.retired.GetVersion())
	}
	if cutoff, ok := l.Cutoff(name); ok && cutoff.After(now) {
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
		// The first node issuer of the trust bundle is the one that issues.
		NodeIssuerFingerprint: pki.Fingerprint(t.nodeIssuers[0].Raw),
	}
}
