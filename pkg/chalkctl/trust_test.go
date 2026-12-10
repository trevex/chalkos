package chalkctl

import (
	"context"
	"crypto/tls"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/clientfile"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/install"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// beginRotation starts rotating kind in the test cluster's secrets file.
func (ta *testApp) beginRotation(t *testing.T, kind clustersecrets.Target) {
	t.Helper()
	if err := ta.secrets.BeginRotation(kind, secretstest.Declarations(), time.Now()); err != nil {
		t.Fatal(err)
	}
	data, err := ta.secrets.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ta.dir, "secrets.json"), string(data))
}

// TestClientFilesAndInstallsTrustBothClusterCAs checks that while the cluster CA rotates, client
// files verify nodes by both cluster CAs and installed nodes trust both.
func TestClientFilesAndInstallsTrustBothClusterCAs(t *testing.T) {
	ta := newTestApp(t)
	ta.beginRotation(t, clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetCA})
	bundle := ta.secrets.CABundle()
	if certs, _ := pki.ParseBundle(bundle); len(certs) != 2 {
		t.Fatalf("the secrets file trusts %d cluster CAs, want 2", len(certs))
	}

	out := filepath.Join(ta.dir, "alice.json")
	if err := ta.run(context.Background(), []string{"client", "new", "--name", "alice", "--role", "reader", "--out", out}); err != nil {
		t.Fatal(err)
	}
	c, err := clientfile.Read(out)
	if err != nil {
		t.Fatal(err)
	}
	if c.ClusterCA != bundle {
		t.Error("the client file does not hold both cluster CAs")
	}

	s := sdktest.Maintenance()
	var got install.Request
	s.InPlace = func(_ context.Context, req install.Request, _ []byte) error { got = req; return nil }
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--insecure"}, addr)); err != nil {
		t.Fatal(err)
	}
	if string(got.CA) != bundle {
		t.Error("the installed node does not get both cluster CAs")
	}
	if _, err := pki.VerifyNode(string(got.NodeCertificate), string(got.NodeKey), bundle, time.Now()); err != nil {
		t.Error(err)
	}
}

// TestInstallFromAnImageOfAnotherBootstrapCA fails closed when the maintenance image accepts
// installers of a Bootstrap CA that issued no certificate chalkctl has, and names that CA.
func TestInstallFromAnImageOfAnotherBootstrapCA(t *testing.T) {
	ta := newTestApp(t)
	s := sdktest.Maintenance()
	s.InPlace = func(context.Context, install.Request, []byte) error { t.Error("installed"); return nil }
	other, err := pki.NewCA("acme bootstrap 2037", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	self, _ := pki.SelfSigned("chalkd", time.Now())
	pair, _ := tls.X509KeyPair([]byte(self.Certificate), []byte(self.Key))
	pool, _ := pki.BundlePool(other.Certificate)
	s.ClientCAs = chalkd.StaticCAs(pool)
	addr := sdktest.ServeTLS(t, s.Handler(), chalkd.TLSConfig(chalkd.StaticCertificate(&pair), s.ClientCAs))
	for _, pin := range [][]string{{"--insecure"}, {"--fingerprint", pki.Fingerprint(pair.Certificate[0])}} {
		err := ta.run(context.Background(), ta.args(append([]string{"install", "n1"}, pin...), addr))
		if !errors.Is(err, sdk.ErrBootstrapRefused) || !strings.Contains(err.Error(), "accepts installers of the Bootstrap CA acme bootstrap 2037") {
			t.Errorf("%v: err = %v, want the image's Bootstrap CA named", pin, err)
		}
	}
}
