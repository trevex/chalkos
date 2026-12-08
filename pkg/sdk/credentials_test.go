package sdk_test

import (
	"crypto/x509"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
)

// TestAdminCertificateIsAnHourOfAdmin checks that AdminCertificate issues a certificate for the
// name given that grants the admin role and expires after AdminValidity.
func TestAdminCertificateIsAnHourOfAdmin(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	s := secretstest.Cluster(t, "lab", now)
	cert, err := sdk.AdminCertificate(s, "chalkctl", now)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Subject.CommonName != "chalkctl" {
		t.Errorf("name %q, want %q", leaf.Subject.CommonName, "chalkctl")
	}
	if got := leaf.NotAfter.Sub(now); got > sdk.AdminValidity || got < sdk.AdminValidity-time.Minute {
		t.Errorf("valid for %s, want %s", got, sdk.AdminValidity)
	}
	if role, ok := pki.RoleOf(leaf); !ok || role != pki.RoleAdmin {
		t.Errorf("role %q (ok=%v), want %q", role, ok, pki.RoleAdmin)
	}
}

// The admin certificate comes from the cluster CA of the secrets, and a node of another cluster
// does not accept it.
func TestAdminCertificateIsOfTheCluster(t *testing.T) {
	now := time.Now()
	prod := secretstest.Cluster(t, "prod", now)
	edge := secretstest.Cluster(t, "edge", now)
	cert, err := sdk.AdminCertificate(prod, "chalkctl", now)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := func(bundle string) *x509.CertPool {
		p, err := pki.BundlePool(bundle)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := pki.VerifyClient([]*x509.Certificate{leaf}, pool(prod.CABundle()), now); err != nil {
		t.Errorf("prod's CA refuses prod's admin: %v", err)
	}
	if _, err := pki.VerifyClient([]*x509.Certificate{leaf}, pool(edge.CABundle()), now); err == nil {
		t.Error("edge's CA accepts prod's admin")
	}
}
