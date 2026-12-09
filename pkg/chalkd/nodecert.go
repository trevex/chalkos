package chalkd

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/trustlists"
)

// NodeCertificate is the certificate an installed node's chalkd serves and presents to renew it,
// with what the node trusts: its cluster's CAs, the cluster and its node issuers. Both are replaced
// while chalkd runs: connections made afterwards get the new ones.
type NodeCertificate struct {
	// path holds the chain and the key in one file, so a replacement switches both at once;
	// caPath holds the cluster CAs, and trustPath the cluster and its node issuers.
	path, caPath, trustPath string

	// mu serialises replacements; current and trust are read without it.
	mu      sync.Mutex
	current atomic.Pointer[pki.NodeCredential]
	trust   atomic.Pointer[trust]
	// write replaces atomicfile.WriteFile for the trust's files in tests; nil uses it.
	write func(path string, data []byte, perm fs.FileMode) error
	// changed, when set, is called once the certificate or the trust changed, with certificate
	// set for a new certificate, after the change is in use.
	changed atomic.Pointer[func(certificate bool)]
}

// OnChange has f called once the certificate or the trust changed, with certificate set for a
// new certificate, outside the store's lock.
func (n *NodeCertificate) OnChange(f func(certificate bool)) { n.changed.Store(&f) }

// notify calls the function OnChange gave, if any.
func (n *NodeCertificate) notify(certificate bool) {
	if f := n.changed.Load(); f != nil {
		(*f)(certificate)
	}
}

// PublicTrust is trust.json's content for the node's trust, as nodetrust reads it.
func (n *NodeCertificate) PublicTrust() trustlists.File {
	b := n.Trust()
	return trustlists.File{Cluster: b.GetCluster(), NodeIssuer: string(b.GetNodeIssuer()), Generation: b.GetGeneration(),
		Revocations: fileList(b.GetRevocations()), Retired: fileList(b.GetRetired()), CrossSigned: string(b.GetCrossSigned())}
}

// trust is what the node trusts: its cluster's CAs, the one that issues first, as a pool too; the
// cluster it belongs to; its node issuers, the one that issues first, whose certificates alone
// make a peer a node of the cluster; the highest trust generation the node has seen, and the
// newest revocation list and retired names; and, during a rotation of the cluster CA, the new
// cluster CA cross-signed by the old one, which the node serves after its chain. A node installed
// without a cluster trusts no node issuer.
type trust struct {
	bundle      string
	pool        *x509.CertPool
	cluster     string
	nodeIssuer  string
	nodeIssuers []*x509.Certificate
	generation  uint64
	lists
	crossSigned string
	cross       [][]byte
}

func newTrust(bundle string) (*trust, error) {
	pool, err := ClusterCAPool(bundle)
	if err != nil {
		return nil, err
	}
	return &trust{bundle: bundle, pool: pool}, nil
}

// trustOf checks a trust bundle: cluster CAs that are roots naming its cluster, node issuers that
// the cluster CAs issued and that name the cluster, lists that one of the cluster CAs signed, and
// cross certificates each of a cluster CA signed by another.
func trustOf(b *nodev1.TrustBundle) (*trust, error) {
	t, err := newTrust(pki.Bundle(string(b.GetClusterCa())))
	if err != nil {
		return nil, err
	}
	if t.cluster = b.GetCluster(); t.cluster == "" {
		return nil, errors.New("the trust bundle names no cluster")
	}
	clusterCAs, err := pki.ParseBundle(t.bundle)
	if err != nil {
		return nil, fmt.Errorf("the cluster CA: %w", err)
	}
	for _, ca := range clusterCAs {
		if got := pki.ClusterCACluster(ca); got != t.cluster {
			return nil, fmt.Errorf("the cluster CA %s is not one of cluster %s", ca.Subject.CommonName, t.cluster)
		}
	}
	if t.nodeIssuer = pki.Bundle(string(b.GetNodeIssuer())); t.nodeIssuer == "" {
		return nil, errors.New("the trust bundle holds no node issuer")
	}
	if t.nodeIssuers, err = pki.ParseBundle(t.nodeIssuer); err != nil {
		return nil, fmt.Errorf("the node issuers: %w", err)
	}
	for _, ca := range t.nodeIssuers {
		if err := pki.VerifyNodeIssuer(pki.EncodeCertificate(ca.Raw), t.bundle); err != nil {
			return nil, fmt.Errorf("the node issuer %s: %w", ca.Subject.CommonName, err)
		}
		if got := pki.NodeIssuerCluster(ca); got != t.cluster {
			return nil, fmt.Errorf("the node issuer %s is not one of cluster %s", ca.Subject.CommonName, t.cluster)
		}
	}
	if t.lists, err = listsOf(b, clusterCAs); err != nil {
		return nil, err
	}
	if t.cross, err = crossOf(b.GetCrossSigned(), clusterCAs); err != nil {
		return nil, err
	}
	if len(t.cross) > 0 {
		t.crossSigned = string(b.GetCrossSigned())
	}
	t.generation = b.GetGeneration()
	return t, nil
}

// crossOf checks the cross certificates of a trust bundle, PEM, each a cluster CA of clusterCAs
// signed by another of them, and returns them in DER.
func crossOf(pem []byte, clusterCAs []*x509.Certificate) ([][]byte, error) {
	if len(pem) == 0 {
		return nil, nil
	}
	certs, err := pki.ParseBundle(string(pem))
	if err != nil {
		return nil, fmt.Errorf("the cross certificates: %w", err)
	}
	var ders [][]byte
	for _, cross := range certs {
		ok := slices.ContainsFunc(clusterCAs, func(ca *x509.Certificate) bool {
			return slices.ContainsFunc(clusterCAs, func(signer *x509.Certificate) bool {
				return !signer.Equal(ca) && pki.CheckCrossSigned(cross, ca, signer) == nil
			})
		})
		if !ok {
			return nil, fmt.Errorf("the cross certificate %s is not a cluster CA of the bundle signed by another", cross.Subject.CommonName)
		}
		ders = append(ders, cross.Raw)
	}
	return ders, nil
}

// proto is the trust as a TrustBundle.
func (t *trust) proto() *nodev1.TrustBundle {
	return &nodev1.TrustBundle{
		ClusterCa: []byte(t.bundle), Cluster: t.cluster, NodeIssuer: []byte(t.nodeIssuer),
		Generation: t.generation, Revocations: t.revocations, Retired: t.retired, CrossSigned: []byte(t.crossSigned),
	}
}

// issues reports whether one of the node issuers signed cert. Node issuers are told apart by their
// keys: the cluster CA's rotation signs a node issuer anew, with its key, and certificates it
// issued before stay the cluster's.
func (t *trust) issues(issuer *x509.Certificate) bool {
	for _, ca := range t.nodeIssuers {
		if bytes.Equal(ca.RawSubjectPublicKeyInfo, issuer.RawSubjectPublicKeyInfo) {
			return true
		}
	}
	return false
}

// trustBundleOf is the trust bundle of trust.json and the cluster CAs of ca.crt.
func trustBundleOf(f trustlists.File, clusterCA []byte) *nodev1.TrustBundle {
	fromFile := func(l *trustlists.SignedList) *nodev1.SignedList {
		if l == nil {
			return nil
		}
		return &nodev1.SignedList{Version: l.Version, List: l.List, Signature: l.Signature}
	}
	return &nodev1.TrustBundle{
		ClusterCa: clusterCA, Cluster: f.Cluster, NodeIssuer: []byte(f.NodeIssuer),
		Generation: f.Generation, Revocations: fromFile(f.Revocations), Retired: fromFile(f.Retired),
		CrossSigned: []byte(f.CrossSigned),
	}
}

// ClusterCAPool returns the bundle of cluster CAs as a pool after checking that it holds only
// self-signed root CAs, none of them a node issuer.
func ClusterCAPool(bundle string) (*x509.CertPool, error) {
	if _, err := pki.ValidateClusterCABundle(bundle); err != nil {
		return nil, fmt.Errorf("the cluster CA: %w", err)
	}
	return pki.BundlePool(bundle)
}

// NodeCertificateFile is the file below STATE's chalkd directory that holds the node's chain and
// key; CAFile holds the certificates of the cluster CAs the node trusts, a bundle, as containerd
// and the registry read it; TrustFile the node's cluster and its node issuers.
const (
	NodeCertificateFile = "node.pem"
	CAFile              = "ca.crt"
	TrustFile           = "trust.json"
)

// TrustFileOf is trust.json's content for a trust bundle.
func TrustFileOf(b *nodev1.TrustBundle) ([]byte, error) {
	data, err := json.MarshalIndent(trustlists.File{
		Cluster: b.GetCluster(), NodeIssuer: string(b.GetNodeIssuer()),
		Generation: b.GetGeneration(), Revocations: fileList(b.GetRevocations()), Retired: fileList(b.GetRetired()),
		CrossSigned: string(b.GetCrossSigned()),
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// LoadNodeCertificate reads the node certificate an installed node keeps in dir, STATE's chalkd
// directory. Its dates are not checked: a node whose certificate expired still serves it, so
// chalkctl node renew can reach it.
func LoadNodeCertificate(dir string) (*NodeCertificate, error) {
	clusterCA, err := os.ReadFile(filepath.Join(dir, CAFile))
	if err != nil {
		return nil, fmt.Errorf("read the cluster CA: %w", err)
	}
	t, err := newTrust(string(clusterCA))
	if err != nil {
		return nil, err
	}
	n := &NodeCertificate{path: filepath.Join(dir, NodeCertificateFile), caPath: filepath.Join(dir, CAFile), trustPath: filepath.Join(dir, TrustFile)}
	// Without trust.json the node knows no cluster and accepts no node peer.
	switch data, err := os.ReadFile(n.trustPath); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("read the node's trust: %w", err)
	default:
		var f trustlists.File
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("parse %s: %w", TrustFile, err)
		}
		b := trustBundleOf(f, clusterCA)
		if t, err = trustOf(b); err != nil && len(b.CrossSigned) > 0 {
			// trust.json is written before ca.crt: a node stopped between the two writes of a
			// cluster CA rotation's accept holds the cross certificate of a cluster CA ca.crt does
			// not hold yet. It starts without it; the next delivery of the trust brings it back.
			b.CrossSigned = nil
			if t, err = trustOf(b); err == nil {
				log.Printf("starting without the cross certificate of %s, which no cluster CA of %s signs; a delivery of the node's trust brings it", TrustFile, CAFile)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("the node's trust: %w", err)
		}
	}
	n.trust.Store(t)
	// A crash in the middle of a replacement leaves its temporary file, which holds a key.
	stale, _ := filepath.Glob(filepath.Join(dir, "."+NodeCertificateFile+".*"))
	for _, path := range stale {
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove an interrupted write of the node certificate: %w", err)
		}
	}
	data, err := os.ReadFile(n.path)
	if err != nil {
		return nil, fmt.Errorf("read the node certificate: %w", err)
	}
	// The file holds the chain and the key; each parser takes its own blocks.
	cred, err := pki.VerifyNode(string(data), string(data), t.bundle, time.Time{})
	if err != nil {
		return nil, fmt.Errorf("load the node certificate: %w", err)
	}
	n.current.Store(&cred)
	return n, nil
}

// Current returns the certificate served now.
func (n *NodeCertificate) Current() *pki.NodeCredential {
	return n.current.Load()
}

// ClusterCA returns the PEM certificates of the cluster CAs the node trusts, the one that issues
// first.
func (n *NodeCertificate) ClusterCA() string {
	return n.trust.Load().bundle
}

// Cluster is the cluster the node belongs to; empty for a node that trusts no node issuer.
func (n *NodeCertificate) Cluster() string {
	return n.trust.Load().cluster
}

// NodeIssuers returns the node issuers of the node's cluster, whose certificates make a peer a node
// of it.
func (n *NodeCertificate) NodeIssuers() []*x509.Certificate {
	return n.trust.Load().nodeIssuers
}

// Trust returns what the node trusts as a TrustBundle.
func (n *NodeCertificate) Trust() *nodev1.TrustBundle {
	return n.trust.Load().proto()
}

// ClientCAs returns the cluster CAs as the pool chalkd verifies clients by.
func (n *NodeCertificate) ClientCAs() *x509.CertPool {
	return n.trust.Load().pool
}

// CheckNodePeer refuses a node peer whose certificate is not from the node's own cluster's node
// issuer. Each cluster has its own cluster CA, so a node of another cluster fails the chain check
// first; this check is the second guard. chain is the verified chain, the peer's certificate
// first.
func (n *NodeCertificate) CheckNodePeer(chain []*x509.Certificate) error {
	t := n.trust.Load()
	if t.cluster == "" {
		return errors.New("the node knows no cluster, so it accepts no node peer")
	}
	if len(chain) < 2 || !t.issues(chain[1]) {
		return fmt.Errorf("a node of cluster %s must present a certificate from node issuer %s", t.cluster, t.cluster)
	}
	return nil
}

// ReplaceTrust makes the node trust the bundle from now on. It refuses a bundle that would lock
// the node out or move it: one whose cluster CAs do not verify its own certificate or any of keep,
// such as the caller's client certificate; one that names another cluster than the node's; or one
// none of whose node issuers issued the node's certificate; or one with a list no cluster CA of it
// signed. Of each list and of the trust generation the node keeps the newer of what it holds and
// what came; a bundle whose cluster CAs do not verify a list the node keeps is refused as well,
// and so is one with a list of the held one's version but other contents, from a diverged secrets
// file. The node's cluster, node issuers and lists and then the cluster CAs are written to STATE
// before they are used, so a restart keeps them.
func (n *NodeCertificate) ReplaceTrust(b *nodev1.TrustBundle, keep ...*x509.Certificate) error {
	changed, err := n.replaceTrust(b, keep...)
	if changed {
		n.notify(false)
	}
	return err
}

// replaceTrust is ReplaceTrust, and reports whether the trust changed.
func (n *NodeCertificate) replaceTrust(b *nodev1.TrustBundle, keep ...*x509.Certificate) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	t, err := n.verifyTrust(b, keep...)
	if err != nil {
		return false, refusedTrust{err}
	}
	file, err := TrustFileOf(t.proto())
	if err != nil {
		return false, err
	}
	old := n.trust.Load()
	if held, err := TrustFileOf(old.proto()); err == nil && t.bundle == old.bundle && bytes.Equal(file, held) {
		return false, nil
	}
	// trust.json goes first: a node that stops between the two writes loads the new node issuers
	// with the old cluster CAs, which issued them in every phase of a rotation, as the cluster CA's
	// finish keeps the new cluster CA among the old ones. The other order would pair a node issuer
	// of the old cluster CA with the new one alone, which chalkd refuses to start with.
	if err := n.writeFile(n.trustPath, file, 0o644); err != nil {
		return false, fmt.Errorf("record the node's trust: %w", err)
	}
	if err := n.writeFile(n.caPath, []byte(t.bundle), 0o644); err != nil {
		return false, fmt.Errorf("record the cluster CAs: %w", err)
	}
	n.trust.Store(t)
	return true, nil
}

// writeFile writes a file of STATE atomically; tests make it fail.
func (n *NodeCertificate) writeFile(path string, data []byte, perm fs.FileMode) error {
	if n.write != nil {
		return n.write(path, data, perm)
	}
	return atomicfile.WriteFile(path, data, perm)
}

// CheckTrust checks a bundle as ReplaceTrust does, without trusting it.
func (n *NodeCertificate) CheckTrust(b *nodev1.TrustBundle, keep ...*x509.Certificate) error {
	if _, err := n.verifyTrust(b, keep...); err != nil {
		return refusedTrust{err}
	}
	return nil
}

// refusedTrust is a trust bundle that verifyTrust refused, as opposed to a failure to record it.
type refusedTrust struct{ error }

func (r refusedTrust) Unwrap() error { return r.error }

// isRefusedTrust reports whether ReplaceTrust or CheckTrust refused the trust bundle itself.
func isRefusedTrust(err error) bool {
	_, ok := errors.AsType[refusedTrust](err)
	return ok
}

func (n *NodeCertificate) verifyTrust(b *nodev1.TrustBundle, keep ...*x509.Certificate) (*trust, error) {
	t, err := trustOf(b)
	if err != nil {
		return nil, err
	}
	// The node keeps the newest of what it holds and what came: a bundle cut from an older
	// secrets file takes back no revocation, nor one cut from a diverged copy at the same version.
	held := n.trust.Load()
	came := t.lists
	if t.lists, err = t.lists.newer(held.lists); err != nil {
		return nil, err
	}
	t.generation = max(t.generation, held.generation)
	// A list kept over the bundle's must verify under the bundle's cluster CAs too, as a cluster
	// CA's finish drops the one that signed it: trust.json holds them together, and a node loads it
	// only when they verify.
	if t.revocations != came.revocations || t.retired != came.retired {
		if _, err := trustOf(t.proto()); err != nil {
			return nil, fmt.Errorf("the node keeps newer lists than the bundle's: %w", err)
		}
	}
	if cluster := n.Cluster(); cluster != "" && t.cluster != cluster {
		return nil, fmt.Errorf("the node belongs to cluster %s; a node moves to another cluster by a reinstall", cluster)
	}
	if _, err := pki.NodeFile(*n.Current(), t.bundle); err != nil {
		return nil, fmt.Errorf("the cluster CAs do not verify the node's certificate: %w", err)
	}
	if !t.issues(n.issuer()) {
		return nil, errors.New("the node issuer of the trust bundle does not issue this node's certificate")
	}
	for _, cert := range keep {
		if _, err := cert.Verify(x509.VerifyOptions{Roots: t.pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
			return nil, fmt.Errorf("the cluster CAs do not verify the certificate of %s, which would lose access: %w", cert.Subject.CommonName, err)
		}
	}
	return t, nil
}

// issuer is the node issuer certificate that follows the node's certificate in its chain.
func (n *NodeCertificate) issuer() *x509.Certificate {
	chain := n.Current().TLS.Certificate
	issuer, err := x509.ParseCertificate(chain[1])
	if err != nil {
		// VerifyNode parsed it when the certificate was loaded or replaced.
		panic(err)
	}
	return issuer
}

// Fingerprint returns the SHA-256 of the certificate served now.
func (n *NodeCertificate) Fingerprint() string {
	return pki.Fingerprint(n.Current().Leaf.Raw)
}

// GetCertificate serves the current certificate with its chain, followed by the cross
// certificates the node trusts during a rotation of the cluster CA: a client that trusts the old
// cluster CA alone verifies a node certificate of the new one through them.
func (n *NodeCertificate) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	cert := n.Current().TLS
	if cross := n.trust.Load().cross; len(cross) > 0 {
		cert.Certificate = append(slices.Clip(cert.Certificate), cross...)
	}
	return &cert, nil
}

// GetClientCertificate presents the current certificate with its chain to another node.
func (n *NodeCertificate) GetClientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	return &n.Current().TLS, nil
}

// Replace switches to a new certificate, after checking that it chains through a node issuer to a
// cluster CA, is valid now and names the node the current one names: a node never serves another
// node's certificate. It is written to STATE before it is served, so a restart keeps it.
func (n *NodeCertificate) Replace(chain, key string, now time.Time) error {
	_, err := n.ReplaceFrom(nil, chain, key, now)
	return err
}

// ReplaceFrom is Replace for a certificate obtained while from was current. It changes nothing
// and reports false once from was replaced in the meantime, as by a certificate chalkctl
// delivered, which is newer than what was asked for. A nil from replaces whatever is current.
func (n *NodeCertificate) ReplaceFrom(from *x509.Certificate, chain, key string, now time.Time) (bool, error) {
	replaced, err := n.replaceFrom(from, chain, key, now)
	if replaced {
		n.notify(true)
	}
	return replaced, err
}

func (n *NodeCertificate) replaceFrom(from *x509.Certificate, chain, key string, now time.Time) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if from != nil && n.Current().Leaf != from {
		return false, nil
	}
	cred, err := n.check(chain, key, now)
	if err != nil {
		return false, err
	}
	file, err := pki.NodeFile(cred, n.ClusterCA())
	if err != nil {
		return false, err
	}
	if err := atomicfile.WriteFile(n.path, file, 0o600); err != nil {
		return false, fmt.Errorf("record the node certificate: %w", err)
	}
	n.current.Store(&cred)
	return true, nil
}

// Check checks a new certificate as Replace does, without switching to it.
func (n *NodeCertificate) Check(chain, key string, now time.Time) error {
	_, err := n.check(chain, key, now)
	return err
}

func (n *NodeCertificate) check(chain, key string, now time.Time) (pki.NodeCredential, error) {
	cred, err := pki.VerifyNode(chain, key, n.ClusterCA(), now)
	if err != nil {
		return pki.NodeCredential{}, err
	}
	if name, want := cred.Leaf.Subject.CommonName, n.Current().Leaf.Subject.CommonName; name != want {
		return pki.NodeCredential{}, fmt.Errorf("the new node certificate is for %q, not for this node, %q", name, want)
	}
	// A node issuer of the node's own cluster, which a cluster CA it trusts signed, issues its
	// certificates: one of another cluster's would leave it a node its peers refuse. It need not be
	// one the node trusts node peers of yet, as a node that missed a rotation of the node issuer
	// until its finish takes a certificate of the new one before it trusts that one alone.
	if t := n.trust.Load(); t.cluster != "" {
		issuer, err := x509.ParseCertificate(cred.TLS.Certificate[1])
		if err != nil || pki.NodeIssuerCluster(issuer) != t.cluster {
			return pki.NodeCredential{}, fmt.Errorf("the new node certificate is not from a node issuer of cluster %s", t.cluster)
		}
	}
	return cred, nil
}

// errNoCertificate is returned by a static certificate source without a certificate.
var errNoCertificate = errors.New("chalkd has no certificate to serve")

// StaticCertificate serves one certificate, as chalkd does in maintenance mode.
func StaticCertificate(cert *tls.Certificate) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		if cert == nil {
			return nil, errNoCertificate
		}
		return cert, nil
	}
}
