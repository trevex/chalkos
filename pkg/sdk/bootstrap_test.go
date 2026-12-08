package sdk_test

import (
	"crypto/tls"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
)

// bootstrapClient is a bootstrap client of ca, as an image builder issues one.
func bootstrapClient(t *testing.T, ca pki.CertKey, name string) tls.Certificate {
	t.Helper()
	ck, err := pki.IssueClient(ca, name, pki.RoleAdmin, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

// TestCheckImageBootstrapCA passes an image without a Bootstrap CA and one whose Bootstrap CA
// issued one of the client certificates, and refuses an image of another Bootstrap CA, naming it.
// Without client certificates it checks an admin certificate of the secrets' cluster CA that
// issues, so a cluster CA the secrets accept besides it during a rotation does not do.
func TestCheckImageBootstrapCA(t *testing.T) {
	s := generateSecrets(t)
	other := generateSecrets(t)
	bootstrap, err := pki.NewCA("acme bootstrap 2027", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	client := bootstrapClient(t, bootstrap, "prod-installer")
	admin, err := sdk.AdminCertificate(s, "sdk-test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		image   string
		clients []tls.Certificate
	}{
		{"no Bootstrap CA", "", []tls.Certificate{*admin}},
		{"the bootstrap client's CA", bootstrap.Certificate, []tls.Certificate{client, *admin}},
		{"the cluster CA, with the admin certificate", s.CA.Current.Certificate, []tls.Certificate{client, *admin}},
		{"several CAs, one of them the bootstrap client's", pki.Bundle(other.CA.Current.Certificate, bootstrap.Certificate), []tls.Certificate{client}},
	} {
		if err := sdk.CheckImageBootstrapCA(schema.Metadata{BootstrapCA: tc.image}, tc.clients); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}

	err = sdk.CheckImageBootstrapCA(schema.Metadata{BootstrapCA: bootstrap.Certificate}, []tls.Certificate{*admin})
	if !errors.Is(err, sdk.ErrBootstrapRefused) || !strings.Contains(err.Error(), "acme bootstrap 2027") {
		t.Fatalf("an image of another Bootstrap CA: %v, want ErrBootstrapRefused naming it", err)
	}
	fp, _ := pki.Fingerprints(bootstrap.Certificate)
	if !strings.Contains(err.Error(), fp[0][:8]) {
		t.Errorf("the refusal %q names no fingerprint of the image's Bootstrap CA", err)
	}

	rotating := s
	rotating.CA.Accepted = []clustersecrets.Value{{Certificate: other.CA.Current.Certificate}}
	rotatingAdmin, err := sdk.AdminCertificate(rotating, "sdk-test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := sdk.CheckImageBootstrapCA(schema.Metadata{BootstrapCA: other.CA.Current.Certificate}, []tls.Certificate{*rotatingAdmin}); !errors.Is(err, sdk.ErrBootstrapRefused) {
		t.Errorf("a cluster CA accepted besides the one that issues: %v, want ErrBootstrapRefused", err)
	}
	if err := sdk.CheckImageBootstrapCA(schema.Metadata{BootstrapCA: "not PEM"}, []tls.Certificate{*admin}); err == nil || errors.Is(err, sdk.ErrBootstrapRefused) {
		t.Errorf("a Bootstrap CA that is no certificate: %v, want an error other than ErrBootstrapRefused", err)
	}
}

// TestCheckImageBootstrapCAWithAnIntermediate checks a bootstrap client issued by an intermediate
// of the image's Bootstrap CA, with the intermediate in its chain. chalkd gives a client the role
// its certificate names only when the CA it verifies against issued it directly: an image that
// carries the intermediate accepts it as an admin, and one that carries the root alone would take
// it for a node, which installs nothing, so the check refuses it.
func TestCheckImageBootstrapCAWithAnIntermediate(t *testing.T) {
	now := time.Now()
	root, err := pki.NewCA("acme bootstrap 2027", now)
	if err != nil {
		t.Fatal(err)
	}
	intermediate, err := pki.NewNodeIssuer(root, "prod", now)
	if err != nil {
		t.Fatal(err)
	}
	client := bootstrapClient(t, intermediate, "prod-installer")
	ic, err := pki.ParseCertificate([]byte(intermediate.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	client.Certificate = append(client.Certificate, ic.Raw)

	if err := sdk.CheckImageBootstrapCA(schema.Metadata{BootstrapCA: intermediate.Certificate}, []tls.Certificate{client}); err != nil {
		t.Errorf("an image that carries the intermediate: %v", err)
	}
	if err := sdk.CheckImageBootstrapCA(schema.Metadata{BootstrapCA: root.Certificate}, []tls.Certificate{client}); !errors.Is(err, sdk.ErrBootstrapRefused) {
		t.Errorf("an image that carries the root alone: %v, want ErrBootstrapRefused", err)
	}
	leafOnly := client
	leafOnly.Certificate = leafOnly.Certificate[:1]
	if err := sdk.CheckImageBootstrapCA(schema.Metadata{BootstrapCA: intermediate.Certificate}, []tls.Certificate{leafOnly}); err != nil {
		t.Errorf("the leaf alone, to an image that carries its issuer: %v", err)
	}
}
