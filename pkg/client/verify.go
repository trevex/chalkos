package client

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Verifier checks the certificate a node presents. ByFingerprint, AnyCertificate, ByCA,
// NodeOfCluster, ByCAOfCluster and ByCAIgnoringValidity make one.
type Verifier interface {
	// check refuses a Verifier that would verify nothing it should.
	check() error
	// verify checks the node's chain, its certificate first, whose fingerprint is fp.
	verify(chain []*x509.Certificate, fp string) error
}

// ByFingerprint pins the node's certificate by its SHA-256, as a node in maintenance mode, which
// serves a self-signed certificate, is verified.
func ByFingerprint(fp string) Verifier {
	return fingerprint(pki.NormalizeFingerprint(fp))
}

type fingerprint string

func (f fingerprint) check() error {
	if f == "" {
		return errors.New("verifying the node by its fingerprint needs the fingerprint")
	}
	return nil
}

func (f fingerprint) verify(_ []*x509.Certificate, fp string) error {
	if fp != string(f) {
		return fmt.Errorf("the node's certificate has the fingerprint %s, not %s", fp, f)
	}
	return nil
}

// AnyCertificate accepts any certificate; Conn.Fingerprint reports what the node presented.
func AnyCertificate() Verifier {
	return anyCertificate{}
}

type anyCertificate struct{}

func (anyCertificate) check() error { return nil }

func (anyCertificate) verify([]*x509.Certificate, string) error { return nil }

// ByCA verifies an installed node's certificate: it must chain to the CA and be valid for name,
// since the CA issues every node's certificate.
func ByCA(ca *x509.CertPool, name string) Verifier {
	return byCA{ca: ca, name: name}
}

// NodeOfCluster verifies a peer as a node of the cluster whose node issuers are given, whatever its
// name, as a node that reaches a control plane through an address that names no node, such as a
// VIP, does: its chain leads to a cluster CA of roots through one of the node issuers, which are
// told apart by their keys, as the cluster CA's rotation signs a node issuer anew with its key.
func NodeOfCluster(roots *x509.CertPool, nodeIssuers []*x509.Certificate) Verifier {
	return byCA{ca: roots, anyNode: true, nodeIssuers: nodeIssuers, ofCluster: true}
}

// ByCAOfCluster verifies like ByCA, and that one of the node issuers of the cluster issued the
// node's certificate, a second guard besides the cluster CA, which is the cluster's own. With
// ignoreValidity it verifies as ByCAIgnoringValidity does.
func ByCAOfCluster(ca *x509.CertPool, name, cluster string, nodeIssuers []*x509.Certificate, ignoreValidity bool) Verifier {
	return byCA{ca: ca, name: name, cluster: cluster, nodeIssuers: nodeIssuers, ofCluster: true, ignoreValidity: ignoreValidity}
}

// ByCAIgnoringValidity verifies like ByCA, as of the node certificate's start, so that a node
// whose certificate expired is reached to deliver it a new one. Nothing else may use it.
func ByCAIgnoringValidity(ca *x509.CertPool, name string) Verifier {
	return byCA{ca: ca, name: name, ignoreValidity: true}
}

type byCA struct {
	ca             *x509.CertPool
	name           string
	anyNode        bool
	ignoreValidity bool
	// nodeIssuers, with ofCluster, are the node issuers of cluster one of which must issue the
	// node's certificate.
	nodeIssuers []*x509.Certificate
	ofCluster   bool
	cluster     string
}

func (v byCA) check() error {
	switch {
	case v.ca == nil:
		return errors.New("verifying the node by the CA needs the CA")
	case v.name == "" && !v.anyNode:
		return errors.New("verifying the node by the CA needs the node's name")
	case v.ofCluster && len(v.nodeIssuers) == 0:
		return errors.New("verifying a node of the cluster needs the cluster's node issuers")
	}
	return nil
}

func (v byCA) verify(chain []*x509.Certificate, _ string) error {
	leaf := chain[0]
	intermediates := x509.NewCertPool()
	for _, cert := range chain[1:] {
		intermediates.AddCert(cert)
	}
	opts := x509.VerifyOptions{Roots: v.ca, Intermediates: intermediates,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if v.ignoreValidity {
		// Each CA's validity covers the start of what it issued.
		opts.CurrentTime = leaf.NotBefore
	}
	// The chain first, then the name, which x509 checks the other way round: a
	// x509.HostnameError then means a node of the CA under another name, never a stranger.
	chains, err := leaf.Verify(opts)
	if err != nil {
		return err
	}
	if v.name != "" {
		if err := leaf.VerifyHostname(v.name); err != nil {
			return err
		}
	}
	if role, _ := pki.ClientRole(chains); v.anyNode && role != pki.RoleNode {
		return errors.New("the peer's certificate is not a node certificate")
	}
	if v.ofCluster {
		for _, c := range chains {
			if !slices.ContainsFunc(v.nodeIssuers, func(ca *x509.Certificate) bool {
				return bytes.Equal(ca.RawSubjectPublicKeyInfo, c[1].RawSubjectPublicKeyInfo)
			}) {
				if v.cluster == "" {
					return fmt.Errorf("the peer's certificate is from %s, not a node issuer of the node's cluster", c[1].Subject.CommonName)
				}
				return fmt.Errorf("node %s presents a certificate from %s, but it is a node of cluster %s, whose node issuer is %s",
					c[0].Subject.CommonName, c[1].Subject.CommonName, v.cluster, v.nodeIssuers[0].Subject.CommonName)
			}
		}
	}
	return nil
}
