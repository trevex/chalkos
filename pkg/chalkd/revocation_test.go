package chalkd

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// signedList signs the list's JSON with clusterCA's key, as the secrets file keeps it.
func signedList(t *testing.T, clusterCA pki.CertKey, version uint64, list any) *nodev1.SignedList {
	t.Helper()
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := pki.SignList(clusterCA, data)
	if err != nil {
		t.Fatal(err)
	}
	return &nodev1.SignedList{Version: version, List: data, Signature: sig}
}

// revocationsOf is a revocation list of the version, signed by clusterCA.
func revocationsOf(t *testing.T, clusterCA pki.CertKey, version uint64, entries ...clustersecrets.Revocation) *nodev1.SignedList {
	t.Helper()
	return signedList(t, clusterCA, version, clustersecrets.Revocations{Version: version, Entries: entries})
}

// retiredOf is a list of retired names of the version, signed by clusterCA.
func retiredOf(t *testing.T, clusterCA pki.CertKey, version uint64, names ...string) *nodev1.SignedList {
	t.Helper()
	return signedList(t, clusterCA, version, clustersecrets.Retired{Version: version, Names: names})
}

// withLists is the bundle with the trust generation and lists given.
func withLists(b *nodev1.TrustBundle, generation uint64, revocations, retired *nodev1.SignedList) *nodev1.TrustBundle {
	b = proto.Clone(b).(*nodev1.TrustBundle)
	b.Generation, b.Revocations, b.Retired = generation, revocations, retired
	return b
}

// TestTrustKeepsTheHighestLists checks that a node keeps the higher version of each list it held
// and was given, and the highest generation, while it takes the bundle's other fields; an equal
// version takes the bytes that came, as a cluster CA's switch signs the lists anew; and trust.json
// keeps all of it across a restart.
func TestTrustKeepsTheHighestLists(t *testing.T) {
	c := newCreds(t)
	dir := nodeCertificateDir(t, c)
	n, err := LoadNodeCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().UTC().Truncate(time.Second)
	rev13 := revocationsOf(t, c.ca, 13, clustersecrets.Revocation{Name: "cp2", IssuedBefore: cutoff})
	if err := n.ReplaceTrust(withLists(c.trust(), 5, rev13, retiredOf(t, c.ca, 4, "w7"))); err != nil {
		t.Fatal(err)
	}
	next, _ := pki.NewNodeIssuer(c.ca, "lab", time.Now())
	older := c.trust()
	older.NodeIssuer = []byte(pki.Bundle(c.nodeIssuer.Certificate, next.Certificate))
	if err := n.ReplaceTrust(withLists(older, 3, revocationsOf(t, c.ca, 12), retiredOf(t, c.ca, 2))); err != nil {
		t.Fatal(err)
	}
	got := n.Trust()
	if got.Generation != 5 || got.Revocations.GetVersion() != 13 || got.Retired.GetVersion() != 4 || len(n.NodeIssuers()) != 2 {
		t.Errorf("after an older bundle: generation %d, revocations v%d, retired v%d, %d node issuers; want 5, v13, v4 and the bundle's 2",
			got.Generation, got.Revocations.GetVersion(), got.Retired.GetVersion(), len(n.NodeIssuers()))
	}
	// ECDSA signs anew with other bytes.
	again := revocationsOf(t, c.ca, 13, clustersecrets.Revocation{Name: "cp2", IssuedBefore: cutoff})
	if err := n.ReplaceTrust(withLists(older, 6, again, retiredOf(t, c.ca, 4, "w7"))); err != nil {
		t.Fatal(err)
	}
	if got := n.Trust(); !bytes.Equal(got.Revocations.GetSignature(), again.Signature) || got.Generation != 6 {
		t.Errorf("an equal version kept the held signature, or generation %d is not 6", got.Generation)
	}
	loaded, err := LoadNodeCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(loaded.Trust(), n.Trust()) {
		t.Errorf("after a restart the node trusts %v, want %v", loaded.Trust(), n.Trust())
	}
}

// TestTrustRefusesADivergedList checks that a bundle whose list has the version of the node's but
// other contents, as from a diverged copy of the secrets file, is refused, by ReplaceTrust and
// CheckTrust alike, and changes nothing: taking it would roll back the node's revocation.
func TestTrustRefusesADivergedList(t *testing.T) {
	c := newCreds(t)
	n, err := LoadNodeCertificate(nodeCertificateDir(t, c))
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().UTC().Truncate(time.Second)
	held := withLists(c.trust(), 5, revocationsOf(t, c.ca, 6, clustersecrets.Revocation{Name: "cp2", IssuedBefore: cutoff}), retiredOf(t, c.ca, 4, "w7"))
	if err := n.ReplaceTrust(held); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		bundle *nodev1.TrustBundle
		want   string
	}{
		"revocations": {withLists(c.trust(), 6, revocationsOf(t, c.ca, 6, clustersecrets.Revocation{Name: "w1", IssuedBefore: cutoff}), retiredOf(t, c.ca, 4, "w7")),
			"revocations v6: the bundle's list differs from the one the node holds at the same version; the secrets file is a diverged copy"},
		"retired": {withLists(c.trust(), 6, revocationsOf(t, c.ca, 6, clustersecrets.Revocation{Name: "cp2", IssuedBefore: cutoff}), retiredOf(t, c.ca, 4)),
			"retired v4: the bundle's list differs from the one the node holds at the same version; the secrets file is a diverged copy"},
	} {
		if err := n.CheckTrust(tc.bundle); err == nil || err.Error() != tc.want {
			t.Errorf("%s: CheckTrust = %v, want %q", name, err, tc.want)
		}
		if err := n.ReplaceTrust(tc.bundle); err == nil || err.Error() != tc.want {
			t.Errorf("%s: ReplaceTrust = %v, want %q", name, err, tc.want)
		}
		if got := n.Trust(); !proto.Equal(got, held) {
			t.Errorf("%s: the node trusts %v after the refusal, want %v", name, got, held)
		}
	}
}

// TestTrustRefusesClusterCAsThatDropTheKeptListsSigner checks that a bundle whose lists are older
// than the node's is refused when its cluster CAs do not verify the lists the node keeps, as the
// node could not load trust.json after a restart; the bundle with the lists signed anew is taken.
func TestTrustRefusesClusterCAsThatDropTheKeptListsSigner(t *testing.T) {
	c := newCreds(t)
	dir := nodeCertificateDir(t, c)
	n, err := LoadNodeCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := pki.NewClusterCA("lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	otherNodeIssuer, err := pki.NewNodeIssuer(other, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	both := &nodev1.TrustBundle{
		ClusterCa: []byte(pki.Bundle(c.ca.Certificate, other.Certificate)), Cluster: "lab",
		NodeIssuer: []byte(pki.Bundle(c.nodeIssuer.Certificate, otherNodeIssuer.Certificate)),
	}
	if err := n.ReplaceTrust(withLists(both, 5, revocationsOf(t, c.ca, 13), retiredOf(t, c.ca, 4))); err != nil {
		t.Fatal(err)
	}
	renewed, err := pki.IssueNode(otherNodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Replace(renewed.Certificate, renewed.Key, time.Now()); err != nil {
		t.Fatal(err)
	}
	only := &nodev1.TrustBundle{ClusterCa: []byte(other.Certificate), Cluster: "lab", NodeIssuer: []byte(otherNodeIssuer.Certificate)}
	before := n.Trust()
	err = n.ReplaceTrust(withLists(only, 6, revocationsOf(t, other, 12), retiredOf(t, other, 4)))
	want := "revocations v13: the list's signature does not verify under any trusted cluster CA"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("ReplaceTrust: %v, want a refusal with %q", err, want)
	}
	if !proto.Equal(n.Trust(), before) {
		t.Error("a refused bundle changed the node's trust")
	}
	if err := n.ReplaceTrust(withLists(only, 6, revocationsOf(t, other, 13), retiredOf(t, other, 4))); err != nil {
		t.Fatalf("the bundle with the lists signed anew: %v", err)
	}
	if _, err := LoadNodeCertificate(dir); err != nil {
		t.Errorf("after a restart: %v", err)
	}
}

// TestTrustRefusesAnUnsignedList checks that a list no cluster CA of the bundle signed refuses the
// whole bundle, and that a trust.json holding one does not load.
func TestTrustRefusesAnUnsignedList(t *testing.T) {
	c := newCreds(t)
	dir := nodeCertificateDir(t, c)
	n, err := LoadNodeCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := pki.NewClusterCA("lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, installstate.TrustFile))
	bad := withLists(c.trust(), 2, revocationsOf(t, other, 13), retiredOf(t, c.ca, 1))
	want := "revocations v13: the list's signature does not verify under any trusted cluster CA"
	if err := n.ReplaceTrust(bad); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("ReplaceTrust: %v, want %q", err, want)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, installstate.TrustFile)); !bytes.Equal(before, after) || n.Trust().Generation != 0 {
		t.Error("a refused bundle changed the node's trust")
	}
	file, err := installstate.TrustJSON(bad)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, installstate.TrustFile), string(file))
	if _, err := LoadNodeCertificate(dir); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("LoadNodeCertificate: %v, want %q", err, want)
	}
}

// revokedNode serves a node of cluster lab whose lists revoke cp2 at cutoff and retire w7, and
// returns its address and the log.
func revokedNode(t *testing.T, c creds, cutoff time.Time) (*Server, string, *bytes.Buffer) {
	t.Helper()
	s, _ := newTestServer(t, normal, vda)
	writeIdentity(t, s, "{}")
	var err error
	if s.Certificate, err = LoadNodeCertificate(nodeCertificateDir(t, c)); err != nil {
		t.Fatal(err)
	}
	b := withLists(c.trust(), 2,
		revocationsOf(t, c.ca, 13, clustersecrets.Revocation{Name: "cp2", IssuedBefore: cutoff}, clustersecrets.Revocation{Name: "alice", IssuedBefore: cutoff}),
		retiredOf(t, c.ca, 4, "w7"))
	if err := s.Certificate.ReplaceTrust(b); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return s, serveTLS(t, s.Handler(), TLSConfig(s.Certificate.GetCertificate, s.Certificate.ClientCAs)), &logged
}

// nodePair issues a node certificate of the node issuer at issued.
func nodePair(t *testing.T, nodeIssuer pki.CertKey, name string, issued time.Time) *tls.Certificate {
	t.Helper()
	ck, err := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: name}, issued)
	if err != nil {
		t.Fatal(err)
	}
	pair, _ := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	return &pair
}

// TestRevokedPeerRefused checks that a node peer whose certificate was issued before its name's
// cutoff is refused, and one issued after it is a node peer again.
func TestRevokedPeerRefused(t *testing.T) {
	// Under a CA younger than its signing time a certificate is issued when the CA was.
	c := newCredsAt(t, time.Now().Add(-2*time.Hour))
	issued := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	cutoff := issued.Add(30 * time.Minute)
	_, addr, logged := revokedNode(t, c, cutoff)
	conn := dial(t, addr, nodePair(t, c.nodeIssuer, "cp2", issued))
	if got := call(conn, "Info"); got != connect.CodeUnauthenticated {
		t.Errorf("a revoked peer's Info: %v, want unauthenticated", got)
	}
	conn.Close()
	nodeIssuerCert, _ := pki.ParseCertificate([]byte(c.nodeIssuer.Certificate))
	want := "rejected peer cp2 (issuer " + nodeIssuerCert.Subject.CommonName + "): issued " + issued.Format(time.RFC3339) +
		", before the cutoff " + cutoff.Format(time.RFC3339) + " (revocations v13)"
	if !strings.Contains(logged.String(), want) {
		t.Errorf("the log %q lacks %q", logged.String(), want)
	}
	// A node peer gets what the node role gets.
	conn = dial(t, addr, nodePair(t, c.nodeIssuer, "cp2", cutoff.Add(time.Minute)))
	defer conn.Close()
	if got := call(conn, "Info"); got != connect.CodePermissionDenied {
		t.Errorf("cp2 issued after the cutoff: Info %v, want permission_denied", got)
	}
}

// TestRetiredPeerRefused checks that a node peer of a retired name is refused whenever it was
// issued.
func TestRetiredPeerRefused(t *testing.T) {
	c := newCreds(t)
	_, addr, logged := revokedNode(t, c, time.Now().Add(-time.Hour))
	conn := dial(t, addr, nodePair(t, c.nodeIssuer, "w7", time.Now()))
	defer conn.Close()
	if got := call(conn, "Info"); got != connect.CodeUnauthenticated {
		t.Errorf("a retired peer's Info: %v, want unauthenticated", got)
	}
	if want := "rejected peer w7 (issuer "; !strings.Contains(logged.String(), want) || !strings.Contains(logged.String(), "): w7 is retired (retired v4)") {
		t.Errorf("the log %q lacks the retired peer", logged.String())
	}
}

// TestRevokedClientRefused checks that the revocation list refuses a cluster CA client certificate
// by its subject name too.
func TestRevokedClientRefused(t *testing.T) {
	// Under a CA younger than its signing time a certificate is issued when the CA was.
	c := newCredsAt(t, time.Now().Add(-2*time.Hour))
	issued := time.Now().Add(-time.Hour)
	_, addr, logged := revokedNode(t, c, issued.Add(30*time.Minute))
	ck, err := pki.IssueClient(c.ca, "alice", pki.RoleAdmin, 2*time.Hour, issued)
	if err != nil {
		t.Fatal(err)
	}
	pair, _ := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	conn := dial(t, addr, &pair)
	defer conn.Close()
	if got := call(conn, "Info"); got != connect.CodeUnauthenticated {
		t.Errorf("a revoked admin's Info: %v, want unauthenticated", got)
	}
	if !strings.Contains(logged.String(), "rejected peer alice (issuer ") {
		t.Errorf("the log %q lacks alice", logged.String())
	}
	// Other clients pass.
	fresh, _ := adminOf(t, c.ca)
	admin := dial(t, addr, fresh)
	defer admin.Close()
	if _, err := admin.Info(context.Background(), &nodev1.InfoRequest{}); err != nil {
		t.Errorf("an admin that is not revoked: %v", err)
	}
}

// TestIssuable checks what an issuer asks before it signs a name: retired names never, and a
// name whose cutoff lies ahead only after it.
func TestIssuable(t *testing.T) {
	c := newCreds(t)
	now := time.Now().UTC().Truncate(time.Second)
	s, _, _ := revokedNode(t, c, now.Add(time.Hour))
	n := s.Certificate
	if err := n.Issuable("w7", now); err == nil || err.Error() != "w7 is retired (retired v4); a replacement node needs a new name" {
		t.Errorf("w7: %v", err)
	}
	want := "cp2's cutoff " + now.Add(time.Hour).Format(time.RFC3339) + " lies ahead; it is renewed after it"
	if err := n.Issuable("cp2", now); err == nil || err.Error() != want {
		t.Errorf("cp2: %v, want %q", err, want)
	}
	if err := n.Issuable("cp2", now.Add(2*time.Hour)); err != nil {
		t.Errorf("cp2 after its cutoff: %v", err)
	}
	if err := n.Issuable("cp1", now); err != nil {
		t.Errorf("cp1: %v", err)
	}
}

// TestStatusReportsTrustState checks that Status reports the node's cluster, trust generation,
// list versions and current node issuer, and nothing of the kind on a node without a certificate.
func TestStatusReportsTrustState(t *testing.T) {
	c := newCreds(t)
	s, _, _ := revokedNode(t, c, time.Now())
	resp, err := s.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	nodeIssuer, _ := pki.ParseCertificate([]byte(c.nodeIssuer.Certificate))
	want := &nodev1.TrustState{Cluster: "lab", Generation: 2, RevocationsVersion: 13, RetiredVersion: 4, NodeIssuerFingerprint: pki.Fingerprint(nodeIssuer.Raw)}
	if !proto.Equal(resp.TrustState, want) {
		t.Errorf("trust state %v, want %v", resp.TrustState, want)
	}
	s.Certificate = nil
	if resp, err := s.Status(context.Background(), &nodev1.StatusRequest{}); err != nil || resp.TrustState != nil {
		t.Errorf("without a node certificate: %v, %v", resp.GetTrustState(), err)
	}
}
