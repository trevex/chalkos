package pki

import (
	"bytes"
	"crypto/x509"
	"errors"
	"testing"
	"time"
)

// A cluster CA is a ten-year root that may sign two CAs below it, the node issuer and the cross
// certificate of its successor above it, and names its
// cluster and month, which ClusterCACluster reads back.
func TestNewClusterCA(t *testing.T) {
	ca, err := NewClusterCA("prod", now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := ca.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cert.Subject.CommonName, "chalkos cluster CA prod 2026-10"; got != want {
		t.Errorf("subject = %q, want %q", got, want)
	}
	if !cert.IsCA || cert.MaxPathLen != 2 || cert.MaxPathLenZero {
		t.Errorf("IsCA %v, MaxPathLen %d, MaxPathLenZero %v; want a CA of path length 2", cert.IsCA, cert.MaxPathLen, cert.MaxPathLenZero)
	}
	if got := cert.NotAfter.Sub(now); got != CAValidity {
		t.Errorf("valid for %v, want %v", got, CAValidity)
	}
	if err := ValidateRoot(ca.Certificate); err != nil {
		t.Errorf("ValidateRoot: %v", err)
	}
	if got := ClusterCACluster(cert); got != "prod" {
		t.Errorf("ClusterCACluster = %q, want prod", got)
	}
	// The node issuer under it verifies as it does under a cluster CA.
	nodeIssuer, err := NewNodeIssuer(ca, "prod", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNodeIssuer(nodeIssuer.Certificate, ca.Certificate); err != nil {
		t.Errorf("VerifyNodeIssuer: %v", err)
	}
}

func TestNewClusterCARefusesABadName(t *testing.T) {
	for _, name := range []string{"", "a b", "tab\tname"} {
		if _, err := NewClusterCA(name, now); err == nil {
			t.Errorf("NewClusterCA(%q) succeeded", name)
		}
	}
}

func TestClusterCAClusterOfOtherSubjects(t *testing.T) {
	for _, cn := range []string{"chalkos cluster CA", "chalkos cluster CA prod", "chalkos cluster CA prod 26-10", "chalkos node issuer prod 2026-10"} {
		ca, err := NewCA(cn, now)
		if err != nil {
			t.Fatal(err)
		}
		cert, _, _ := ca.Parse()
		if got := ClusterCACluster(cert); got != "" {
			t.Errorf("ClusterCACluster(%q) = %q, want empty", cn, got)
		}
	}
}

// A node whose node issuer the new cluster CA signed, serving the cross certificate after its
// chain, verifies for a client that trusts the old cluster CA alone and for one that trusts the
// new one alone.
func TestCrossSign(t *testing.T) {
	old, err := NewClusterCA("prod", now)
	if err != nil {
		t.Fatal(err)
	}
	next, err := NewClusterCA("prod", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	cross, err := CrossSign(old, next.Certificate, 2, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	crossCert, err := ParseOneCertificate(cross)
	if err != nil {
		t.Fatal(err)
	}
	oldCert, _, _ := old.Parse()
	nextCert, _, _ := next.Parse()
	if !bytes.Equal(crossCert.RawSubject, nextCert.RawSubject) || !bytes.Equal(crossCert.RawSubjectPublicKeyInfo, nextCert.RawSubjectPublicKeyInfo) || crossCert.CheckSignatureFrom(oldCert) != nil {
		t.Fatal("the cross certificate is not the new cluster CA signed by the old one")
	}
	if err := CheckCrossSigned(crossCert, nextCert, oldCert); err != nil {
		t.Errorf("CheckCrossSigned: %v", err)
	}
	if err := CheckCrossSigned(crossCert, oldCert, nextCert); err == nil {
		t.Error("CheckCrossSigned took the cross certificate as the old cluster CA's")
	}
	issuer, err := NewNodeIssuer(next, "prod", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	node, err := IssueNode(issuer, NodeNames{CommonName: "n1"}, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	chain, err := ParseBundle(node.Certificate + cross)
	if err != nil {
		t.Fatal(err)
	}
	inter := x509.NewCertPool()
	for _, c := range chain[1:] {
		inter.AddCert(c)
	}
	for name, root := range map[string]*x509.Certificate{"old": oldCert, "new": nextCert} {
		roots := x509.NewCertPool()
		roots.AddCert(root)
		if _, err := chain[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, CurrentTime: now.Add(2 * time.Hour)}); err != nil {
			t.Errorf("a client of the %s cluster CA alone: %v", name, err)
		}
	}
}

// A cluster CA that allows one CA below it, as one made before cross-signing, cannot verify a
// node through a cross certificate, so it signs none.
func TestCrossSignRefusesAShortPathLength(t *testing.T) {
	old, err := newRootCA("chalkos cluster CA prod 2026-10", 1, now)
	if err != nil {
		t.Fatal(err)
	}
	next, err := NewClusterCA("prod", now)
	if err != nil {
		t.Fatal(err)
	}
	var short *PathTooShortError
	if _, err := CrossSign(old, next.Certificate, 2, now); !errors.As(err, &short) || short.PathLen != 1 || short.Need != 2 {
		t.Errorf("CrossSign = %v, want a refusal for the path length", err)
	}
}

// A material CA of path length one is cross-signed for one CA below it, and a client that trusts
// the old CA alone verifies a leaf of the new one through the cross certificate; a CA of path
// length zero cannot be.
func TestCrossSignAMaterialCA(t *testing.T) {
	old := must(NewCAFor("k", nil, 1, 365*24*time.Hour, now))
	next := must(NewCAFor("k", nil, 1, 365*24*time.Hour, now))
	cross, err := CrossSign(old, next.Certificate, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	crossCert := must(ParseOneCertificate(cross))
	if !crossCert.MaxPathLenZero || crossCert.MaxPathLen != 0 {
		t.Errorf("the cross certificate allows %d CAs below it, want none", crossCert.MaxPathLen)
	}
	leaf := must(IssueLeaf(next, Leaf{CommonName: "api", Server: true, Validity: time.Hour}, now))
	roots, inter := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(must(ParseCertificate([]byte(old.Certificate))))
	inter.AddCert(crossCert)
	cert := must(ParseCertificate([]byte(leaf.Certificate)))
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, CurrentTime: now}); err != nil {
		t.Fatalf("a client of the old CA: %v", err)
	}
	zero := must(NewCAFor("k", nil, 0, 365*24*time.Hour, now))
	var short *PathTooShortError
	if _, err := CrossSign(zero, next.Certificate, 1, now); !errors.As(err, &short) || short.PathLen != 0 || short.Need != 1 {
		t.Fatalf("a CA of path length zero: %v", err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
