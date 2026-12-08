package pki

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"
)

// nodeIssuerUsages are the only extended key usages of the node issuer. Chain verification requires
// every certificate of a chain to allow the usage asked for, so nothing the node issuer issues
// verifies for anything but TLS servers and clients.
var nodeIssuerUsages = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}

// nodeIssuerPrefix starts the common name of every node issuer; the cluster and the month follow.
const nodeIssuerPrefix = "chalkos node issuer "

// NewNodeIssuer creates a cluster's node issuer, signed by the cluster CA: an intermediate CA,
// valid for five years and never beyond the cluster CA, that issues the certificates of the
// cluster's nodes and nothing below it. Its subject names the cluster and the month it was made, so
// a log line tells node issuers apart.
func NewNodeIssuer(clusterCA CertKey, cluster string, now time.Time) (CertKey, error) {
	commonName, err := clusterSubject(nodeIssuerPrefix, cluster, now)
	if err != nil {
		return CertKey{}, fmt.Errorf("a node issuer %w", err)
	}
	template, err := nodeIssuerTemplate(commonName, now)
	if err != nil {
		return CertKey{}, err
	}
	return issue(clusterCA, template, now)
}

func nodeIssuerTemplate(commonName string, now time.Time) (*x509.Certificate, error) {
	template, err := newTemplate(commonName, nil, now, NodeIssuerValidity)
	if err != nil {
		return nil, err
	}
	template.IsCA = true
	template.BasicConstraintsValid = true
	template.MaxPathLenZero = true
	template.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	template.ExtKeyUsage = nodeIssuerUsages
	return template, nil
}

// ResignNodeIssuer is the node issuer signed anew by another cluster CA, with its subject and key:
// the certificates it issued verify against it under the new cluster CA.
func ResignNodeIssuer(clusterCA, nodeIssuer CertKey, now time.Time) (CertKey, error) {
	cert, key, err := nodeIssuer.Parse()
	if err != nil {
		return CertKey{}, fmt.Errorf("node issuer: %w", err)
	}
	if !IsNodeIssuer(cert) {
		return CertKey{}, errors.New("not a node issuer")
	}
	template, err := nodeIssuerTemplate(cert.Subject.CommonName, now)
	if err != nil {
		return CertKey{}, err
	}
	der, err := issueFor(clusterCA, template, &key.PublicKey, now)
	if err != nil {
		return CertKey{}, err
	}
	return CertKey{Certificate: EncodeCertificate(der), Key: nodeIssuer.Key}, nil
}

// NodeIssuerCluster is the cluster a node issuer's subject names; empty for another subject.
func NodeIssuerCluster(cert *x509.Certificate) string {
	return subjectCluster(nodeIssuerPrefix, cert)
}

// IsNodeIssuer reports whether cert is a node issuer: a CA that issues no CA below it, for TLS
// servers and clients only.
func IsNodeIssuer(cert *x509.Certificate) bool {
	return cert.IsCA && cert.BasicConstraintsValid && cert.MaxPathLenZero && cert.MaxPathLen == 0 &&
		slices.Equal(cert.ExtKeyUsage, nodeIssuerUsages) && len(cert.UnknownExtKeyUsage) == 0
}

// NodeNames are what a node certificate is for: the node's name, which chalkctl verifies a node
// by, and the host names and addresses it is reached at.
type NodeNames struct {
	CommonName string
	DNSNames   []string
	IPs        []net.IP
}

// NamesOf returns the names a node certificate is for.
func NamesOf(cert *x509.Certificate) NodeNames {
	return NodeNames{CommonName: cert.Subject.CommonName, DNSNames: cert.DNSNames, IPs: cert.IPAddresses}
}

// Equal reports whether both name the same, in the same order.
func (n NodeNames) Equal(o NodeNames) bool {
	return n.CommonName == o.CommonName && slices.Equal(n.DNSNames, o.DNSNames) &&
		slices.EqualFunc(n.IPs, o.IPs, func(a, b net.IP) bool { return a.Equal(b) })
}

// IssueNode issues a node certificate with a new key from the node issuer, for TLS servers and
// clients: chalkd serves it, and presents it to renew it. Certificate holds the chain chalkd
// presents, the node certificate followed by the node issuer's.
func IssueNode(nodeIssuer CertKey, names NodeNames, now time.Time) (CertKey, error) {
	return withNewKey(func(key *ecdsa.PrivateKey) (string, error) {
		return SignNode(nodeIssuer, names, &key.PublicKey, now)
	})
}

// SignNode issues a node certificate for pub, whose key the node keeps, and returns the chain
// IssueNode returns. It refuses a CA that is not a node issuer: only a chain through the node
// issuer makes a certificate a node's.
func SignNode(nodeIssuer CertKey, names NodeNames, pub crypto.PublicKey, now time.Time) (string, error) {
	caCert, err := ParseCertificate([]byte(nodeIssuer.Certificate))
	if err != nil {
		return "", fmt.Errorf("node issuer: %w", err)
	}
	if !IsNodeIssuer(caCert) {
		return "", errors.New("node certificates are issued by the node issuer only")
	}
	if names.CommonName == "" {
		return "", errors.New("a node certificate needs the node's name")
	}
	template, err := newTemplate(names.CommonName, []string{string(RoleNode)}, now, LeafValidity)
	if err != nil {
		return "", err
	}
	template.KeyUsage = x509.KeyUsageDigitalSignature
	template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
	template.DNSNames = names.DNSNames
	template.IPAddresses = names.IPs
	der, err := issueFor(nodeIssuer, template, pub, now)
	if err != nil {
		return "", err
	}
	return EncodeCertificate(der) + nodeIssuer.Certificate, nil
}

// NodeCredential is a node certificate whose chain verified.
type NodeCredential struct {
	// Leaf is the node certificate; TLS holds it, the node issuer's certificate and the key.
	Leaf *x509.Certificate
	TLS  tls.Certificate
}

// VerifyNode checks that a PEM chain and key are a node certificate with its key that chains
// through a node issuer to a cluster CA of the bundle clusterCA for TLS servers and clients, at the
// time given; at zero checks no dates. Errors never hold the key.
func VerifyNode(chain, key, clusterCA string, at time.Time) (NodeCredential, error) {
	pair, err := tls.X509KeyPair([]byte(chain), []byte(key))
	if err != nil {
		return NodeCredential{}, fmt.Errorf("the node certificate and its key: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return NodeCredential{}, err
	}
	pair.Leaf = leaf
	if len(pair.Certificate) != 2 {
		return NodeCredential{}, fmt.Errorf("the node certificate's chain holds %d certificates, want it and the node issuer's", len(pair.Certificate))
	}
	nodeIssuer, err := x509.ParseCertificate(pair.Certificate[1])
	if err != nil {
		return NodeCredential{}, err
	}
	clusterCAs, err := ParseBundle(clusterCA)
	if err != nil {
		return NodeCredential{}, fmt.Errorf("the cluster CA: %w", err)
	}
	if !IsNodeIssuer(nodeIssuer) {
		return NodeCredential{}, errors.New("the node certificate's issuer is not a node issuer")
	}
	roots, intermediates := x509.NewCertPool(), x509.NewCertPool()
	for _, root := range clusterCAs {
		roots.AddCert(root)
	}
	intermediates.AddCert(nodeIssuer)
	if at.IsZero() {
		at = leaf.NotBefore
	}
	// The node issuer's signature on the leaf is what makes it a node certificate: a leaf the
	// cluster CA signed itself verifies without the node issuer that follows it, so every chain
	// must run through that node issuer.
	if err := leaf.CheckSignatureFrom(nodeIssuer); err != nil {
		return NodeCredential{}, errors.New("the node certificate is not signed by the node issuer that follows it")
	}
	for _, usage := range nodeIssuerUsages {
		chains, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{usage}, CurrentTime: at})
		if err != nil {
			return NodeCredential{}, fmt.Errorf("the node certificate does not verify against the cluster CA: %w", err)
		}
		for _, chain := range chains {
			if len(chain) != 3 || !chain[1].Equal(nodeIssuer) || !slices.ContainsFunc(clusterCAs, chain[2].Equal) {
				return NodeCredential{}, errors.New("the node certificate does not chain through its node issuer to the cluster CA")
			}
		}
	}
	return NodeCredential{Leaf: leaf, TLS: pair}, nil
}

// NodeFile encodes a verified node certificate as the one PEM file a node keeps it in: the chain,
// then the key. It is built from the parsed certificates and key, never from the bytes they
// arrived as, which may lack a final newline or carry other blocks that the joined file would
// misread. The file is checked as it is loaded, without dates, before it is returned.
func NodeFile(cred NodeCredential, clusterCA string) ([]byte, error) {
	var file []byte
	for _, der := range cred.TLS.Certificate {
		file = append(file, EncodeCertificate(der)...)
	}
	key, err := EncodeKey(cred.TLS.PrivateKey)
	if err != nil {
		return nil, errors.New("encode the node certificate's key")
	}
	file = append(file, key...)
	loaded, err := VerifyNode(string(file), string(file), clusterCA, time.Time{})
	if err != nil {
		return nil, fmt.Errorf("the encoded node certificate: %w", err)
	}
	if !loaded.Leaf.Equal(cred.Leaf) {
		return nil, errors.New("the encoded node certificate is not the one verified")
	}
	return file, nil
}

// ValidateNodeIssuer checks that nodeIssuer, with its key, is a node issuer that a cluster CA of
// the bundle clusterCA issued, and that this cluster CA may issue it. Dates are not checked: an
// expired node issuer is replaced, not refused.
func ValidateNodeIssuer(nodeIssuer CertKey, clusterCA string) error {
	if err := ValidateCA(nodeIssuer); err != nil {
		return err
	}
	return VerifyNodeIssuer(nodeIssuer.Certificate, clusterCA)
}

// VerifyNodeIssuer checks the certificate of a node issuer, without its key, against the bundle of
// cluster CAs.
func VerifyNodeIssuer(nodeIssuer, clusterCA string) error {
	cert, err := ParseCertificate([]byte(nodeIssuer))
	if err != nil {
		return err
	}
	roots, err := ParseBundle(clusterCA)
	if err != nil {
		return fmt.Errorf("the cluster CA: %w", err)
	}
	if !IsNodeIssuer(cert) {
		return errors.New("not a node issuer: it must be a CA for TLS servers and clients that issues no CA")
	}
	pool := x509.NewCertPool()
	issuers := 0
	for _, root := range roots {
		// A root that issues leaves only would refuse every node certificate's chain.
		if !root.MaxPathLenZero {
			pool.AddCert(root)
			issuers++
		}
	}
	if issuers == 0 {
		return errors.New("the cluster CA issues no intermediate CA, so it cannot have a node issuer")
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: nodeIssuerUsages, CurrentTime: cert.NotBefore}); err != nil {
		return fmt.Errorf("does not verify against the cluster CA: %w", err)
	}
	return nil
}
