// Package nodetrust is what a flavor's services use to talk to other nodes of their cluster with
// the node's own certificate, as chalkd does: the node's key and certificate, which a unit granted
// the pseudo-material node gets as systemd credentials, and the node's public trust, which chalkd
// keeps in Dir: the cluster CAs, the cluster, its node issuers and the signed revocation and
// retired lists. chalkd rewrites the public files whenever the node's trust or certificate changes,
// and the TLS configurations here read them again at each handshake, so a service follows a
// rotation or a revocation without a restart. A renewal changes the key, after which chalkd
// restarts the units granted node.
package nodetrust

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/trustlists"
)

// Dir is where chalkd keeps the node's public trust and certificate.
const Dir = "/run/chalkos/node"

// The files of Dir.
const (
	// ClusterCAFile holds the cluster CAs the node trusts, PEM, the one that issues first.
	ClusterCAFile = "cluster-ca.pem"
	// TrustFile holds the node's cluster, its node issuers and the signed lists, as chalkd keeps
	// them.
	TrustFile = "trust.json"
	// CertificateFile holds the node's certificate chain, PEM, without its key.
	CertificateFile = "node.pem"
)

// The credentials of a unit granted node, in its $CREDENTIALS_DIRECTORY.
const (
	// CertificateCredential is the node's certificate chain, PEM.
	CertificateCredential = "material_node.cert.pem"
	// KeyCredential is the node's key, PEM.
	KeyCredential = "material_node.key.pem"
)

// Write writes the node's public trust to dir: the cluster CAs, the trust file and the certificate
// chain, each replaced atomically and readable by all.
func Write(dir, clusterCAs string, trust trustlists.File, chain string) error {
	data, err := json.Marshal(trust)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, content := range map[string][]byte{ClusterCAFile: []byte(clusterCAs), TrustFile: data, CertificateFile: []byte(chain)} {
		if err := atomicfile.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Trust is what a node trusts, as Load reads it from Dir.
type Trust struct {
	// ClusterCAs are the cluster CAs, the one that issues first.
	ClusterCAs []*x509.Certificate
	// Cluster is the node's cluster; empty for a node that trusts no node issuer.
	Cluster string
	// NodeIssuers are the node issuers of the cluster, whose certificates make a peer a node of it.
	NodeIssuers []*x509.Certificate
	// Lists are the revocation list and the retired names, verified against the cluster CAs.
	Lists trustlists.Lists
}

// Load reads the node's public trust from dir and verifies its lists against its cluster CAs.
func Load(dir string) (*Trust, error) {
	clusterCA, err := os.ReadFile(filepath.Join(dir, ClusterCAFile))
	if err != nil {
		return nil, fmt.Errorf("the node's cluster CAs: %w", err)
	}
	t := &Trust{}
	if t.ClusterCAs, err = pki.ParseBundle(string(clusterCA)); err != nil {
		return nil, fmt.Errorf("the node's cluster CAs: %w", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, TrustFile))
	if err != nil {
		return nil, fmt.Errorf("the node's trust: %w", err)
	}
	var f trustlists.File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("the node's trust: %w", err)
	}
	t.Cluster = f.Cluster
	if f.NodeIssuer != "" {
		if t.NodeIssuers, err = pki.ParseBundle(f.NodeIssuer); err != nil {
			return nil, fmt.Errorf("the node issuers: %w", err)
		}
	}
	if t.Lists, err = trustlists.Verify(f.Revocations, f.Retired, t.ClusterCAs); err != nil {
		return nil, fmt.Errorf("the node's lists: %w", err)
	}
	return t, nil
}

// VerifyNode refuses a certificate chain, the peer's certificate first, unless it is of a node of
// the cluster: it chains to a cluster CA through one of the cluster's node issuers, and the lists
// refuse neither its name nor its issuance.
func (t *Trust) VerifyNode(chain []*x509.Certificate) error {
	if len(chain) == 0 {
		return errors.New("the peer presents no certificate")
	}
	if t.Cluster == "" || len(t.NodeIssuers) == 0 {
		return errors.New("the node knows no cluster, so it accepts no node peer")
	}
	roots := x509.NewCertPool()
	for _, ca := range t.ClusterCAs {
		roots.AddCert(ca)
	}
	// A peer may present its certificate alone: the cluster's node issuers complete its chain.
	inter := x509.NewCertPool()
	for _, c := range append(chain[1:], t.NodeIssuers...) {
		inter.AddCert(c)
	}
	verified, err := chain[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	if err != nil {
		return fmt.Errorf("the peer's certificate: %w", err)
	}
	ofCluster := false
	for _, v := range verified {
		if len(v) > 1 && t.issues(v[1]) {
			ofCluster = true
		}
	}
	if !ofCluster {
		return fmt.Errorf("a node of cluster %s must present a certificate from one of its node issuers", t.Cluster)
	}
	return t.Lists.Refuses(chain[0])
}

// issues tells whether issuer is one of the cluster's node issuers, by its key.
func (t *Trust) issues(issuer *x509.Certificate) bool {
	for _, ca := range t.NodeIssuers {
		if string(ca.RawSubjectPublicKeyInfo) == string(issuer.RawSubjectPublicKeyInfo) {
			return true
		}
	}
	return false
}

// Credential reads the node's key and certificate from credentials, a granted unit's
// $CREDENTIALS_DIRECTORY.
func Credential(credentials string) (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(filepath.Join(credentials, CertificateCredential), filepath.Join(credentials, KeyCredential))
	if err != nil {
		return nil, fmt.Errorf("the node's credential: %w", err)
	}
	return &cert, nil
}

// verifyPeer verifies a peer's raw certificates as a node of the cluster, against the trust in dir
// as it is at the handshake.
func verifyPeer(dir string) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		t, err := Load(dir)
		if err != nil {
			return err
		}
		return t.VerifyNode(cs.PeerCertificates)
	}
}

// ClientConfig is the TLS configuration of a client that presents the node's certificate from
// credentials and accepts a server only as a node of the cluster, by the trust in dir.
func ClientConfig(dir, credentials string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		// VerifyConnection verifies the server against the node's trust instead.
		InsecureSkipVerify: true,
		VerifyConnection:   verifyPeer(dir),
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return Credential(credentials)
		},
	}
}

// ServerConfig is the TLS configuration of a server that presents the node's certificate from
// credentials and accepts a client only as a node of the cluster, by the trust in dir.
func ServerConfig(dir, credentials string) *tls.Config {
	return &tls.Config{
		MinVersion:       tls.VersionTLS13,
		ClientAuth:       tls.RequireAnyClientCert,
		VerifyConnection: verifyPeer(dir),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return Credential(credentials)
		},
	}
}
