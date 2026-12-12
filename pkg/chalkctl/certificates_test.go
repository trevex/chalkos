package chalkctl

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"

	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	rotationtest "github.com/chalkos-dev/chalkos/pkg/sdk/rotation/rotationtest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// nodeWithCertificate serves s with the node certificate in a store it can replace.
func (ta *testApp) nodeWithCertificate(t *testing.T, s *chalkd.Server, cert pki.CertKey) string {
	t.Helper()
	dir := filepath.Join(s.Paths.StateDir, "chalkd")
	writeFile(t, filepath.Join(dir, installstate.NodeCertificateFile), cert.Certificate+cert.Key)
	writeFile(t, filepath.Join(dir, installstate.CAFile), ta.secrets.CA.Current.Certificate)
	var err error
	if s.Certificate, err = chalkd.LoadNodeCertificate(dir); err != nil {
		t.Fatal(err)
	}
	return sdktest.ServeTLS(t, s.Handler(), chalkd.TLSConfig(s.Certificate.GetCertificate, s.Certificate.ClientCAs))
}

func TestNodeRenewReachesAnExpiredNode(t *testing.T) {
	// Secrets from two years ago, whose node issuer issued a certificate that expired since.
	past := time.Now().Add(-2 * pki.LeafValidity)
	ta := newTestAppAt(t, past)
	expired, err := pki.IssueNode(secretstest.NodeIssuer(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, past)
	if err != nil {
		t.Fatal(err)
	}
	s, r := installedNode(t, ta, nil)
	addr := ta.nodeWithCertificate(t, s, expired)

	// Every other command verifies the node's certificate with its dates.
	for _, cmd := range [][]string{{"status", "n1"}, {"config", "apply", "n1"}, {"node", "reboot", "n1"}} {
		if err := ta.run(context.Background(), ta.args(cmd, addr)); err == nil || !strings.Contains(err.Error(), "expired") {
			t.Errorf("%s reached a node whose certificate expired: %v", cmd[0], err)
		}
	}
	if err := ta.run(context.Background(), ta.args([]string{"node", "renew", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "n1 serves a new node certificate") {
		t.Errorf("stdout = %q", ta.stdout)
	}
	leaf := s.Certificate.Current().Leaf
	if !leaf.NotAfter.After(time.Now().Add(pki.LeafValidity - time.Hour)) {
		t.Errorf("the new certificate expires %v", leaf.NotAfter)
	}
	if len(leaf.IPAddresses) != 1 || leaf.IPAddresses[0].String() != "10.0.0.11" {
		t.Errorf("the new certificate is for %v, want the node's static address", leaf.IPAddresses)
	}
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Errorf("status after the renewal: %v", err)
	}
	// Only the certificate was delivered: the identity and storage stayed as they were.
	for _, c := range r.calls {
		if !strings.HasPrefix(c, "systemctl list-units") && c != "chronyc -n -c tracking" {
			t.Errorf("node renew ran %s", c)
		}
	}
}

// TestNodeRenewRefusesARetiredName issues a retired node no certificate.
func TestNodeRenewRefusesARetiredName(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	addr := ta.startNode(t, s)
	before := s.Certificate.Fingerprint()
	if _, err := ta.secrets.Retire("n1"); err != nil {
		t.Fatal(err)
	}
	ta.saveSecrets(t)
	err := ta.run(context.Background(), ta.args([]string{"node", "renew", "n1"}, addr))
	// The pool's file is named as the cluster files were loaded, an absolute path here.
	if want := "n1 is retired, but MachinePool lab ("; err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "chalkos.yaml) declares it; remove it from the cluster files") {
		t.Errorf("node renew = %v, want %q and the pool's file", err, want)
	}
	if s.Certificate.Fingerprint() != before {
		t.Error("a retired node got a new certificate")
	}
}

// TestRunDoesNotRenewARetiredNode checks that a run's renewer issues a retired node no
// certificate: the engine fails the node with the renewer's error.
func TestRunDoesNotRenewARetiredNode(t *testing.T) {
	ta := newTestApp(t)
	c, err := ta.loadAt(context.Background(), ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	r := nodeRenewer{s: nodeSet{cluster: c, creds: &credentials{secrets: &ta.secrets}}}
	if _, _, _, err := r.Renew(context.Background(), "n1"); err != nil {
		t.Fatalf("n1 before it is retired: %v", err)
	}
	if _, err := ta.secrets.Retire("n1"); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = r.Renew(context.Background(), "n1")
	if want := "n1 is retired; a retired name can't be issued again. Give the machine a new name"; err == nil || err.Error() != want {
		t.Errorf("Renew = %v, want %q", err, want)
	}
}

// TestRunDoesNotRenewARevokedNode checks that a run issues a node whose certificate its cutoff
// revokes no new one, though the certificate is due: node reboot reaches the node, which revoke
// does not refuse by itself, and fails it with the renewer's refusal.
func TestRunDoesNotRenewARevokedNode(t *testing.T) {
	// Secrets from long ago, whose node issuer issued a certificate that is due for renewal now.
	past := time.Now().Add(-pki.LeafValidity * 3 / 4)
	ta := newTestAppAt(t, past)
	due, err := pki.IssueNode(secretstest.NodeIssuer(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, past)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := installedNode(t, ta, nil)
	addr := ta.nodeWithCertificate(t, s, due)
	ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("n1", "", time.Now())
		return err
	})
	before := s.Certificate.Fingerprint()
	err = ta.run(context.Background(), ta.args([]string{"node", "reboot", "n1"}, addr))
	if want := "n1: n1 is revoked: its certificate was issued "; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("node reboot = %v, want %q", err, want)
	}
	if s.Certificate.Fingerprint() != before {
		t.Error("the run gave the revoked node a new certificate")
	}
}

// TestRunIgnoringRevokedSkipsTheRenewal checks that config apply --ignore-revoked delivers to a
// revoked node whose certificate is due, warns that it renews no certificate there, and issues
// none: the cutoff stays where it is.
func TestRunIgnoringRevokedSkipsTheRenewal(t *testing.T) {
	past := time.Now().Add(-pki.LeafValidity * 3 / 4)
	ta := newTestAppAt(t, past)
	due, err := pki.IssueNode(secretstest.NodeIssuer(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, past)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.nodeWithCertificate(t, s, due)
	ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("n1", "", time.Now())
		return err
	})
	cutoff, _ := ta.readSecrets(t).CutoffOf("n1")
	before := s.Certificate.Fingerprint()
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--ignore-revoked"}, addr)); err != nil {
		t.Fatalf("config apply --ignore-revoked: %v\n%s", err, ta.stderr)
	}
	if want := "chalkctl: warning: n1 is revoked; its certificate is not renewed (--ignore-revoked)\n"; !strings.Contains(ta.stderr.String(), want) {
		t.Errorf("standard error:\n%s\nwant %q", ta.stderr, want)
	}
	if s.Certificate.Fingerprint() != before {
		t.Error("the run gave the revoked node a new certificate")
	}
	if got, _ := ta.readSecrets(t).CutoffOf("n1"); !got.Equal(cutoff) {
		t.Errorf("the cutoff moved from %v to %v", cutoff, got)
	}
}

func TestNodeRenewVerifiesTheNode(t *testing.T) {
	ta := newTestApp(t)
	other := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	// A node certificate of another cluster's node issuer, for the right name.
	foreign, err := pki.IssueNode(secretstest.NodeIssuer(t, other.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	addr := other.nodeWithCertificate(t, s, foreign)
	if err := ta.run(context.Background(), ta.args([]string{"node", "renew", "n1"}, addr)); err == nil || !strings.Contains(err.Error(), "unknown authority") {
		t.Errorf("err = %v, want the node of another cluster CA refused", err)
	}
}

// rotatingNode starts n1, a node of a plain image that trusts the cluster CA of the secrets file.
func rotatingNode(t *testing.T, ta *testApp) (*chalkd.Server, *fakeRunner, string) {
	t.Helper()
	s, r := installedNode(t, ta, nil)
	writeFile(t, filepath.Join(s.Paths.StateDir, "chalkd", installstate.CAFile), ta.secrets.CA.Current.Certificate)
	return s, r, ta.startNode(t, s)
}

// TestRotateNodeIssuerOnANode rotates the node issuer of a cluster of one node, a chalkd of a plain
// image: it serves a certificate of the new node issuer, and nothing restarts.
func TestRotateNodeIssuerOnANode(t *testing.T) {
	ta := newTestApp(t)
	s, r, addr := rotatingNode(t, ta)

	// The secrets file is updated in place, its previous version kept beside it, and lab.pub.json
	// written beside it.
	out := filepath.Join(ta.dir, "secrets.json")
	pub := filepath.Join(ta.dir, "lab.pub.json")
	if err := ta.run(context.Background(), ta.args([]string{"rotate", "node-issuer"}, "n1="+addr)); err != nil {
		t.Fatal(err)
	}
	// The phases write the file, and .prev stays the version from before the rotation.
	if prev, err := os.ReadFile(out + ".prev"); err != nil {
		t.Error(err)
	} else if s, err := clustersecrets.Read(prev, nil); err != nil || s.Rotating() || secretstest.NodeIssuer(t, s) != secretstest.NodeIssuer(t, ta.secrets) {
		t.Errorf("secrets.json.prev is not the secrets file from before the rotation: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := clustersecrets.Read(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if secretstest.NodeIssuer(t, rotated) == secretstest.NodeIssuer(t, ta.secrets) || rotated.Rotating() {
		t.Errorf("the node issuer is the old one %v, the rotation still recorded %v", secretstest.NodeIssuer(t, rotated) == secretstest.NodeIssuer(t, ta.secrets), anyRotation(rotated))
	}
	if rotated.CA.Current.CertKey() != ta.secrets.CA.Current.CertKey() || string(rotated.RecoverySecret) != string(ta.secrets.RecoverySecret) ||
		rotated.Materials["ca"].Current.Certificate != ta.secrets.Materials["ca"].Current.Certificate {
		t.Error("the rotation changed more than the node issuer")
	}
	var public clustersecrets.Public
	pubData, _ := os.ReadFile(pub)
	if err := json.Unmarshal(pubData, &public); err != nil || len(public.NodeIssuer) == 0 || public.NodeIssuer[0] != secretstest.NodeIssuer(t, rotated).Certificate || strings.Contains(string(pubData), "PRIVATE") {
		t.Errorf("public file: %v", err)
	}
	if issuer := pki.Fingerprint(s.Certificate.Current().TLS.Certificate[1]); issuer != rotationtest.Fingerprint(t, secretstest.NodeIssuer(t, rotated).Certificate) {
		t.Error("n1 does not serve a certificate of the new node issuer")
	}
	for _, want := range []string{"no node renews node certificates itself", "n1 serves a certificate of the new node issuer"} {
		if !strings.Contains(ta.stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, ta.stdout)
		}
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "systemctl restart") {
			t.Errorf("a new node issuer restarted %s", c)
		}
	}
}

func TestStatusShowsCertificatesAndTime(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	cert, err := pki.IssueNode(secretstest.NodeIssuer(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	addr := ta.nodeWithCertificate(t, s, cert)
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	out := ta.stdout.String()
	leaf, _, _ := cert.Parse()
	for _, want := range []string{"certificates:\n", "  node        expires " + leaf.NotAfter.UTC().Format(time.DateOnly) + "\n", "  cluster CA  expires ", "time: unknown: "} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

// Without --public-out the public file goes stale, which the message says.
func TestRotateNodeIssuerNamesThePublicFile(t *testing.T) {
	ta := newTestApp(t)
	_, _, addr := rotatingNode(t, ta)
	out := filepath.Join(ta.dir, "secrets.rotated.json")
	if err := ta.run(context.Background(), ta.args([]string{"rotate", "node-issuer", "--out", out}, "n1="+addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "lab.pub.json still holds the previous public half") {
		t.Errorf("stdout = %q, want lab.pub.json named", ta.stdout)
	}
}

// node renew without a node renews the nodes of the cluster whose certificates are due, and leaves
// the others.
func TestNodeRenewACluster(t *testing.T) {
	// The node issuer is older than the due certificate, which would otherwise start with it.
	ta := newTestAppAt(t, time.Now().Add(-400*24*time.Hour))
	nodeIssuer := secretstest.NodeIssuer(t, ta.secrets)
	fresh, err := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s, _ := installedNode(t, ta, nil)
	addr := ta.nodeWithCertificate(t, s, fresh)
	if err := ta.run(context.Background(), ta.args([]string{"node", "renew"}, "n1="+addr)); err != nil {
		t.Fatal(err)
	}
	if out := ta.stdout.String(); !strings.HasPrefix(out, "n1: not due until ") || s.Certificate.Current().Leaf.SerialNumber.Cmp(mustLeaf(t, fresh).SerialNumber) != 0 {
		t.Errorf("stdout = %q, want n1 left alone", out)
	}
	ta.stdout.Reset()
	due, err := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now().Add(-300*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Certificate.Replace(due.Certificate, due.Key, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := ta.run(context.Background(), ta.args([]string{"node", "renew", "--cluster", "lab"}, "n1="+addr)); err != nil {
		t.Fatal(err)
	}
	want := "renewed n1: its certificate was due from " + pki.RenewAt(mustLeaf(t, due)).UTC().Format(time.RFC3339)
	if out := ta.stdout.String(); !strings.Contains(out, want) || !strings.Contains(out, "n1 serves a new node certificate") {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if s.Certificate.Current().Leaf.NotBefore.Before(time.Now().Add(-2 * time.Hour)) {
		t.Error("n1 still serves the due certificate")
	}
}

func TestNodeCertificate(t *testing.T) {
	ta := newTestApp(t)
	issued := time.Now().Truncate(time.Second)
	cert, err := pki.IssueNode(secretstest.NodeIssuer(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, issued)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := installedNode(t, ta, nil)
	addr := ta.nodeWithCertificate(t, s, cert)
	if err := ta.run(context.Background(), ta.args([]string{"node", "certificate", "n1"}, "n1="+addr)); err != nil {
		t.Fatal(err)
	}
	leaf := mustLeaf(t, cert)
	rfc := func(at time.Time) string { return at.UTC().Format(time.RFC3339) }
	want := "subject     CN=n1,O=node\n" +
		"issuer      CN=chalkos node issuer lab " + issued.UTC().Format("2006-01") + "\n" +
		"notBefore   " + rfc(leaf.NotBefore) + "   (backdated 1h for clock skew)\n" +
		"issuedAt    " + rfc(issued) + "   (notBefore + 1h)\n" +
		"notAfter    " + rfc(leaf.NotAfter) + "   renewal from " + rfc(pki.RenewAt(leaf)) + "\n"
	if got := ta.stdout.String(); got != want {
		t.Errorf("stdout =\n%s\nwant\n%s", got, want)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), ta.args([]string{"node", "certificate", "n1", "-o", "json"}, "n1="+addr)); err != nil {
		t.Fatal(err)
	}
	if got := ta.stdout.String(); !strings.Contains(got, `"issuedAt": "`+rfc(issued)+`"`) || !strings.Contains(got, `"renewAt"`) {
		t.Errorf("json = %s", got)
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

// A due node whose renewal fails is not said to be renewed.
func TestNodeRenewSaysRenewedOnlyOnceDelivered(t *testing.T) {
	ta := newTestAppAt(t, time.Now().Add(-400*24*time.Hour))
	due, err := pki.IssueNode(secretstest.NodeIssuer(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now().Add(-300*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := installedNode(t, ta, nil)
	dir := filepath.Join(s.Paths.StateDir, "chalkd")
	writeFile(t, filepath.Join(dir, installstate.NodeCertificateFile), due.Certificate+due.Key)
	writeFile(t, filepath.Join(dir, installstate.CAFile), ta.secrets.CA.Current.Certificate)
	if s.Certificate, err = chalkd.LoadNodeCertificate(dir); err != nil {
		t.Fatal(err)
	}
	// The node refuses every delivery.
	refusing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/ApplyConfig") {
			http.Error(w, "refused", http.StatusServiceUnavailable)
			return
		}
		s.Handler().ServeHTTP(w, r)
	})
	addr := sdktest.ServeTLS(t, refusing, chalkd.TLSConfig(s.Certificate.GetCertificate, s.Certificate.ClientCAs))
	if err := ta.run(context.Background(), ta.args([]string{"node", "renew"}, "n1="+addr)); err == nil {
		t.Fatal("a refused renewal succeeded")
	}
	if out := ta.stdout.String(); strings.Contains(out, "renewed") {
		t.Errorf("stdout = %q, want no renewal reported", out)
	}
}
