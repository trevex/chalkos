package pki

import (
	"crypto/x509"
	"strings"
	"testing"
)

func TestSignAndVerifyList(t *testing.T) {
	osCA := newTestCA(t)
	cert, err := ParseCertificate([]byte(osCA.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	list := []byte(`{"version":13,"entries":[{"name":"cp2","issuedBefore":"2026-12-02T09:14:00Z"}]}`)
	sig, err := SignList(osCA, list)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyList([]*x509.Certificate{cert}, list, sig); err != nil {
		t.Fatalf("VerifyList: %v", err)
	}

	const refused = "the list's signature does not verify under any trusted OS CA"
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

	// During an OS CA rotation a list signed by the accepted (old) CA verifies when the old
	// certificate is among those given.
	newCA, err := NewOSCA(now)
	if err != nil {
		t.Fatal(err)
	}
	newCert, err := ParseCertificate([]byte(newCA.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyList([]*x509.Certificate{newCert}, list, sig); err == nil {
		t.Error("a list signed by another OS CA verified")
	}
	if err := VerifyList([]*x509.Certificate{newCert, cert}, list, sig); err != nil {
		t.Errorf("list signed by the accepted OS CA: %v", err)
	}

	// A node CA's key is no OS CA key.
	nodeCA, err := NewNodeCA(osCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	nodeSig, err := SignList(nodeCA, list)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyList([]*x509.Certificate{cert}, list, nodeSig); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Errorf("list signed by a node CA: err = %v", err)
	}
}
