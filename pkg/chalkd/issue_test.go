package chalkd

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// holdNodeIssuer keeps ca, with its key, among the materials of s's node.
func holdNodeIssuer(t *testing.T, s *Server, ca pki.CertKey) {
	t.Helper()
	if err := materials.Write(materialsDir(s.Paths.StateDir), &nodev1.Materials{Cluster: "lab", Materials: []*nodev1.Material{
		{Name: materials.NodeIssuer, Type: string(materials.X509CA), Current: []byte(ca.Certificate + ca.Key)},
	}}); err != nil {
		t.Fatal(err)
	}
}

// certificateRequest is a PKCS #10 request for a new ECDSA P-256 key, of the common name.
func certificateRequest(t *testing.T, name string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	req, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: name}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

// nodePeer is the context of a call by the node of the certificate, of the role node.
func nodePeer(t *testing.T, cert pki.CertKey) context.Context {
	t.Helper()
	leaf, err := pki.ParseCertificate([]byte(cert.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	return rpc.WithPeer(asRole(pki.RoleNode), leaf)
}

func TestIssueNodeCertificate(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	s.Certificate = loadedCertificate(t, c, c.node)
	w1, err := pki.IssueNode(c.nodeIssuer, pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ask := func(request []byte) (*nodev1.IssueNodeCertificateResponse, error) {
		return s.IssueNodeCertificate(nodePeer(t, w1), &nodev1.IssueNodeCertificateRequest{CertificateRequest: request})
	}

	if _, err := ask(certificateRequest(t, "w1")); reasonOf(err) != reason.NotAnIssuer || codeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("a node without the node issuer: %v", err)
	}
	// A node issuer of another cluster is not one the node's trust issues with.
	other, err := pki.NewNodeIssuer(c.ca, "other", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	holdNodeIssuer(t, s, other)
	if _, err := ask(certificateRequest(t, "w1")); reasonOf(err) != reason.NotAnIssuer {
		t.Errorf("a node holding another node issuer: %v", err)
	}

	holdNodeIssuer(t, s, c.nodeIssuer)
	resp, err := ask(certificateRequest(t, "someone-else"))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := pki.ParseCertificate([]byte(resp.CertificateChain))
	if err != nil {
		t.Fatal(err)
	}
	if !pki.NamesOf(leaf).Equal(pki.NamesOf(mustLeaf(t, w1))) {
		t.Errorf("issued for %+v, want w1's own names whatever the request names", pki.NamesOf(leaf))
	}
	if !strings.Contains(resp.CertificateChain, strings.TrimSpace(c.nodeIssuer.Certificate)) {
		t.Error("the chain lacks the node issuer")
	}
	if _, err := ask([]byte("nonsense")); reasonOf(err) != reason.BadCertificateRequest || codeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a bad request: %v", err)
	}
	if _, err := s.IssueNodeCertificate(asRole(pki.RoleNode), &nodev1.IssueNodeCertificateRequest{}); codeOf(err) != connect.CodePermissionDenied {
		t.Errorf("a call without a peer: %v", err)
	}
}

func mustLeaf(t *testing.T, ck pki.CertKey) *x509.Certificate {
	t.Helper()
	leaf, err := pki.ParseCertificate([]byte(ck.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

// TestIssueOwnFromTheHeldNodeIssuer renews a node that holds its cluster's node issuer from it.
func TestIssueOwnFromTheHeldNodeIssuer(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	s.Certificate = loadedCertificate(t, c, c.node)
	if _, err := s.IssueOwn(context.Background(), certificateRequest(t, "n1")); err == nil || !strings.Contains(err.Error(), "run chalkctl node renew") {
		t.Errorf("a node that cannot renew: %v", err)
	}
	holdNodeIssuer(t, s, c.nodeIssuer)
	chain, err := s.IssueOwn(context.Background(), certificateRequest(t, "n1"))
	if err != nil {
		t.Fatal(err)
	}
	if leaf, _ := pki.ParseCertificate([]byte(chain)); leaf == nil || leaf.Subject.CommonName != "n1" {
		t.Errorf("issued %v", leaf)
	}
}

// TestIssueOwnThroughAPeer renews a node that holds no node issuer through the chalkd at the
// Endpoint its image names, which holds one.
func TestIssueOwnThroughAPeer(t *testing.T) {
	c := newCreds(t)
	issuer, _ := newTestServer(t, normal, vda)
	issuer.Certificate = loadedCertificate(t, c, c.node)
	holdNodeIssuer(t, issuer, c.nodeIssuer)
	addr := serve(t, issuer, c, c.pool)
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}

	s, _ := configServer(t)
	w2, err := pki.IssueNode(c.nodeIssuer, pki.NodeNames{CommonName: "w2", DNSNames: []string{"w2"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s.Certificate = loadedCertificate(t, c, w2)
	if got, err := s.Renews(); err != nil || got {
		t.Errorf("Renews before the image names a node to renew through: %v, %v", got, err)
	}
	writeContract(t, s, contract.NodeCertificateFile, `{"renewVia": {"endpoint": "'issuers'", "port": "chalkd"}}`)
	if got, err := s.Renews(); err != nil || !got {
		t.Errorf("Renews: %v, %v", got, err)
	}
	text := baseConfig + fmt.Sprintf(`---
apiVersion: chalkos.dev/v1alpha1
kind: Endpoint
metadata: {name: issuers}
spec: {addresses: [%s], ports: [{name: chalkd, port: %s}]}
`, host, port)
	stored, err := configure("n1", text, s.Loader.Contract.Schemas, config.Target{Platform: "metal"})
	if err != nil {
		t.Fatal(err)
	}
	if err := slot.Write(slotOf(t, s), stored); err != nil {
		t.Fatal(err)
	}
	chain, err := s.IssueOwn(context.Background(), certificateRequest(t, "w2"))
	if err != nil {
		t.Fatal(err)
	}
	if leaf, _ := pki.ParseCertificate([]byte(chain)); leaf == nil || !pki.NamesOf(leaf).Equal(pki.NamesOf(mustLeaf(t, w2))) {
		t.Errorf("issued %v", leaf)
	}
}
