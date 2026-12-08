package pki

import (
	"crypto/x509"
	"strings"
	"testing"
)

func TestSignAndVerifyList(t *testing.T) {
	clusterCA := newTestCA(t)
	cert, err := ParseCertificate([]byte(clusterCA.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	list := []byte(`{"version":13,"entries":[{"name":"cp2","issuedBefore":"2026-12-02T09:14:00Z"}]}`)
	sig, err := SignList(clusterCA, list)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyList([]*x509.Certificate{cert}, list, sig); err != nil {
		t.Fatalf("VerifyList: %v", err)
	}

	const refused = "the list's signature does not verify under any trusted cluster CA"
	flipped := func(b []byte) []byte {
		c := append([]byte(nil), b...)
		c[len(c)/2] ^= 1
		return c
	}
	if err := VerifyList([]*x509.Certificate{cert}, flipped(list), sig); err == nil || err.Error() != refused {
		t.Errorf("flipped list: err = %v, want %q", err, refused)
	}
	if err := VerifyList([]*x509.Certificate{cert}, list, flipped(sig)); err == nil || err.Error() != refused {
		t.Errorf("flipped signature: err = %v, want %q", err, refused)
	}

	// During a cluster CA rotation a list signed by the accepted (old) CA verifies when the old
	// certificate is among those given.
	newCA, err := NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	newCert, err := ParseCertificate([]byte(newCA.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyList([]*x509.Certificate{newCert}, list, sig); err == nil {
		t.Error("a list signed by another cluster CA verified")
	}
	if err := VerifyList([]*x509.Certificate{newCert, cert}, list, sig); err != nil {
		t.Errorf("list signed by the accepted cluster CA: %v", err)
	}

	// A node issuer's key is no cluster CA key.
	nodeIssuer, err := NewNodeIssuer(clusterCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	nodeSig, err := SignList(nodeIssuer, list)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyList([]*x509.Certificate{cert}, list, nodeSig); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Errorf("list signed by a node issuer: err = %v", err)
	}
}
