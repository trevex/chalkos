package chalkbuild

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// newBootstrapCA runs bootstrap-ca new into dir with a new age identity, which it writes to
// dir/age.key, and returns the identity file's path.
func newBootstrapCA(t *testing.T, dir string) string {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	idFile := filepath.Join(dir, "age.key")
	if err := os.WriteFile(idFile, []byte(id.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "bootstrap")
	status, stdout, stderr := run("bootstrap-ca", "new", "--name", "acme bootstrap 2027", "--out", out, "--recipient", id.Recipient().String())
	if status != 0 {
		t.Fatalf("bootstrap-ca new = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	pemPath, keyPath := filepath.Join(out, "bootstrap-ca.pem"), filepath.Join(out, "bootstrap-ca.key.age")
	for _, want := range []string{"wrote " + pemPath + " (acme bootstrap 2027, fingerprint ", ", expires " + time.Now().Add(pki.CAValidity).UTC().Format(time.DateOnly) + ")\n",
		"wrote " + keyPath + ", encrypted to " + id.Recipient().String() + "\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("bootstrap-ca new printed %q, want %q in it", stdout, want)
		}
	}
	return idFile
}

// TestBootstrapCANew writes the Bootstrap CA's certificate alone and its key encrypted with age.
func TestBootstrapCANew(t *testing.T) {
	dir := t.TempDir()
	idFile := newBootstrapCA(t, dir)
	certPEM, err := os.ReadFile(filepath.Join(dir, "bootstrap", "bootstrap-ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(certPEM), "PRIVATE KEY") {
		t.Fatal("bootstrap-ca.pem holds a private key")
	}
	cas, err := pki.ParseCABundle(string(certPEM))
	if err != nil || len(cas) != 1 || cas[0].Subject.CommonName != "acme bootstrap 2027" {
		t.Fatalf("bootstrap-ca.pem = %v, %v", cas, err)
	}
	encrypted, err := os.ReadFile(filepath.Join(dir, "bootstrap", "bootstrap-ca.key.age"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encrypted), "PRIVATE KEY") {
		t.Fatal("bootstrap-ca.key.age is not encrypted")
	}
	ids, err := clustersecrets.ParseIdentities(mustRead(t, idFile), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := clustersecrets.DecryptAge(encrypted, func() ([]age.Identity, error) { return ids, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := (pki.CertKey{Certificate: string(certPEM), Key: string(key)}).Parse(); err != nil {
		t.Errorf("the key does not belong to the certificate: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dir, "bootstrap", "bootstrap-ca.key.age")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("bootstrap-ca.key.age: %v, %v", info, err)
	}
	// The CA is made once: a second run refuses to replace it.
	if status, _, stderr := run("bootstrap-ca", "new", "--name", "again", "--out", filepath.Join(dir, "bootstrap"), "--recipient", "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"); status != 1 || !strings.Contains(stderr, "exists") {
		t.Errorf("a second bootstrap-ca new = %d, %q", status, stderr)
	}
}

// TestBootstrapCANewNeedsRecipient refuses a CA whose key would be written unencrypted.
func TestBootstrapCANewNeedsRecipient(t *testing.T) {
	if status, _, stderr := run("bootstrap-ca", "new", "--name", "acme", "--out", t.TempDir()); status != 2 || !strings.Contains(stderr, "--recipient") {
		t.Errorf("bootstrap-ca new without --recipient = %d, %q", status, stderr)
	}
}

// TestBootstrapCAClient issues an installer's client certificate and key in one file, an admin of
// the Bootstrap CA for a year by default and for --ttl when given.
func TestBootstrapCAClient(t *testing.T) {
	dir := t.TempDir()
	idFile := newBootstrapCA(t, dir)
	ca := filepath.Join(dir, "bootstrap", "bootstrap-ca.pem")
	caKey := filepath.Join(dir, "bootstrap", "bootstrap-ca.key.age")
	for _, c := range []struct {
		file     string
		ttl      []string
		lifetime time.Duration
	}{
		{"prod-installer.pem", nil, 365 * 24 * time.Hour},
		{"short.pem", []string{"--ttl", "24h"}, 24 * time.Hour},
	} {
		out := filepath.Join(dir, c.file)
		name := strings.TrimSuffix(c.file, ".pem")
		args := append([]string{"bootstrap-ca", "client", "--ca", ca, "--ca-key", caKey, "--identity", idFile, "--name", name, "--out", out}, c.ttl...)
		status, stdout, stderr := run(args...)
		want := "wrote " + out + ": bootstrap client " + name + " of acme bootstrap 2027, expires " + time.Now().Add(c.lifetime).UTC().Format(time.DateOnly) + "\n"
		if status != 0 || stdout != want {
			t.Fatalf("bootstrap-ca client = %d, stdout %q, stderr %q; want %q", status, stdout, stderr, want)
		}
		cert, err := tls.LoadX509KeyPair(out, out)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		cas, err := pki.ParseCABundle(string(mustRead(t, ca)))
		if err != nil {
			t.Fatal(err)
		}
		pool := x509.NewCertPool()
		pool.AddCert(cas[0])
		chains, err := pki.VerifyClient([]*x509.Certificate{leaf}, pool, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if role, ok := pki.ClientRole(chains); !ok || role != pki.RoleAdmin {
			t.Errorf("%s grants %q, want admin", c.file, role)
		}
		if leaf.Subject.CommonName != name {
			t.Errorf("%s is of %q", c.file, leaf.Subject.CommonName)
		}
		if got := leaf.NotAfter.Sub(time.Now()); got > c.lifetime || got < c.lifetime-time.Minute {
			t.Errorf("%s expires in %v, want %v", c.file, got, c.lifetime)
		}
		if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", c.file, info, err)
		}
	}
}

// TestBootstrapCAClientWrongIdentity names the key file it cannot decrypt.
func TestBootstrapCAClientWrongIdentity(t *testing.T) {
	dir := t.TempDir()
	newBootstrapCA(t, dir)
	other, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(dir, "other.key")
	if err := os.WriteFile(otherFile, []byte(other.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	caKey := filepath.Join(dir, "bootstrap", "bootstrap-ca.key.age")
	status, _, stderr := run("bootstrap-ca", "client", "--ca", filepath.Join(dir, "bootstrap", "bootstrap-ca.pem"), "--ca-key", caKey, "--identity", otherFile, "--name", "x", "--out", filepath.Join(dir, "x.pem"))
	if status != 1 || !strings.Contains(stderr, caKey) {
		t.Errorf("bootstrap-ca client with another identity = %d, %q", status, stderr)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
