package chalkctl

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/pki"
	rotationtest "github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
	"github.com/trevex/chalkos/pkg/sdk/sdktest"
)

// nodeWithCertificate serves s with the node certificate in a store it can replace.
func (ta *testApp) nodeWithCertificate(t *testing.T, s *chalkd.Server, cert pki.CertKey) string {
	t.Helper()
	dir := filepath.Join(s.Paths.StateDir, "chalkd")
	writeFile(t, filepath.Join(dir, chalkd.NodeCertificateFile), cert.Certificate+cert.Key)
	writeFile(t, filepath.Join(dir, chalkd.CAFile), ta.secrets.OSCA.Certificate)
	var err error
	if s.Certificate, err = chalkd.LoadNodeCertificate(dir); err != nil {
		t.Fatal(err)
	}
	return sdktest.ServeTLS(t, s.Handler(), chalkd.TLSConfig(s.Certificate.GetCertificate, s.Certificate.ClientCAs))
}

func TestNodeRenewReachesAnExpiredNode(t *testing.T) {
	// Secrets from two years ago, whose node CA issued a certificate that expired since.
	past := time.Now().Add(-2 * pki.LeafValidity)
	ta := newTestAppAt(t, past)
	expired, err := pki.IssueNode(secretstest.NodeCA(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, past)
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
	if want := "n1 is retired, but StaticMachinePool lab lists it; remove it from the fleet documents"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("node renew = %v, want %q", err, want)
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
	if _, _, err := r.Renew(context.Background(), "n1"); err != nil {
		t.Fatalf("n1 before it is retired: %v", err)
	}
	if _, err := ta.secrets.Retire("n1"); err != nil {
		t.Fatal(err)
	}
	_, _, err = r.Renew(context.Background(), "n1")
	if want := "n1 is retired; a retired name can't be issued again. Give the machine a new name"; err == nil || err.Error() != want {
		t.Errorf("Renew = %v, want %q", err, want)
	}
}

// TestRunDoesNotRenewARevokedNode checks that a run issues a node whose certificate its cutoff
// revokes no new one, though the certificate is due: node reboot reaches the node, which revoke
// does not refuse by itself, and fails it with the renewer's refusal.
func TestRunDoesNotRenewARevokedNode(t *testing.T) {
	// Secrets from long ago, whose node CA issued a certificate that is due for renewal now.
	past := time.Now().Add(-pki.LeafValidity * 3 / 4)
	ta := newTestAppAt(t, past)
	due, err := pki.IssueNode(secretstest.NodeCA(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, past)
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
	due, err := pki.IssueNode(secretstest.NodeCA(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, past)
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
	// A node certificate of another cluster's node CA, for the right name.
	foreign, err := pki.IssueNode(secretstest.NodeCA(t, other.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	addr := other.nodeWithCertificate(t, s, foreign)
	if err := ta.run(context.Background(), ta.args([]string{"node", "renew", "n1"}, addr)); err == nil || !strings.Contains(err.Error(), "unknown authority") {
		t.Errorf("err = %v, want the node of another OS CA refused", err)
	}
}

// controlPlaneNode starts n1 as a Kubernetes control plane that holds its materials of the secrets
// file, with the node CA.
func controlPlaneNode(t *testing.T, ta *testApp) (*chalkd.Server, *fakeRunner, string) {
	t.Helper()
	withKind(t, ta, kubernetes.KindControlPlane)
	s, r := kubernetesNode(t, ta)
	p := kubernetesState(s)
	writeFile(t, p.Cluster, clusterFile(t, "controlplane"))
	holdMaterials(t, s, ta.secrets, kubernetes.KindControlPlane)
	declareMaterials(t, s)
	writeFile(t, filepath.Join(s.Paths.StateDir, "chalkd", chalkd.CAFile), ta.secrets.OSCA.Certificate)
	return s, r, ta.startNode(t, s)
}

// TestRotateNodeCAOnAControlPlane rotates the node CA of a cluster of one control plane, a chalkd
// with the Kubernetes flavor: its share holds the new node CA, it serves a certificate of it, and
// nothing restarts.
func TestRotateNodeCAOnAControlPlane(t *testing.T) {
	ta := newTestApp(t)
	s, r, addr := controlPlaneNode(t, ta)
	p := kubernetesState(s)

	// The secrets file is updated in place, its previous version kept beside it, and
	// secrets.pub.json written beside it.
	out := filepath.Join(ta.dir, "secrets.json")
	pub := filepath.Join(ta.dir, "secrets.pub.json")
	if err := ta.run(context.Background(), ta.args([]string{"rotate", "node-ca"}, "n1="+addr)); err != nil {
		t.Fatal(err)
	}
	// The phases write the file, and .prev stays the version from before the rotation.
	if prev, err := os.ReadFile(out + ".prev"); err != nil {
		t.Error(err)
	} else if s, err := clustersecrets.Read(prev, nil); err != nil || s.Rotating() || secretstest.NodeCA(t, s) != secretstest.NodeCA(t, ta.secrets) {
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
	if secretstest.NodeCA(t, rotated) == secretstest.NodeCA(t, ta.secrets) || rotated.Rotating() {
		t.Errorf("the node CA is the old one %v, the rotation still recorded %v", secretstest.NodeCA(t, rotated) == secretstest.NodeCA(t, ta.secrets), anyRotation(rotated))
	}
	if rotated.OSCA != ta.secrets.OSCA || string(rotated.RecoverySecret) != string(ta.secrets.RecoverySecret) || kubeOf(t, rotated).CA != kubeOf(t, ta.secrets).CA {
		t.Error("the rotation changed more than the node CA")
	}
	var public clustersecrets.Public
	pubData, _ := os.ReadFile(pub)
	if err := json.Unmarshal(pubData, &public); err != nil || public.Clusters["lab"].NodeCA != secretstest.NodeCA(t, rotated).Certificate || strings.Contains(string(pubData), "PRIVATE") {
		t.Errorf("public file: %v", err)
	}
	if got, err := p.ReadSecrets(); err != nil || got.NodeCA == nil || *got.NodeCA != secretstest.NodeCA(t, rotated) {
		t.Errorf("the node's materials do not hold the new node CA: %v", err)
	}
	if issuer := pki.Fingerprint(s.Certificate.Current().TLS.Certificate[1]); issuer != rotationtest.Fingerprint(t, secretstest.NodeCA(t, rotated).Certificate) {
		t.Error("n1 does not serve a certificate of the new node CA")
	}
	for _, want := range []string{"n1 renews node certificates with the new node CA", "n1 serves a certificate of the new node CA"} {
		if !strings.Contains(ta.stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, ta.stdout)
		}
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "systemctl restart") {
			t.Errorf("a new node CA restarted %s", c)
		}
	}
}

func TestStatusShowsCertificatesAndTime(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	cert, err := pki.IssueNode(secretstest.NodeCA(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	addr := ta.nodeWithCertificate(t, s, cert)
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	out := ta.stdout.String()
	leaf, _, _ := cert.Parse()
	for _, want := range []string{"certificates:\n", "  node   expires " + leaf.NotAfter.UTC().Format(time.DateOnly) + "\n", "  OS CA  expires ", "time: unknown: "} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

// Without --public-out the public file goes stale, which the message says.
func TestRotateNodeCANamesThePublicFile(t *testing.T) {
	ta := newTestApp(t)
	_, _, addr := controlPlaneNode(t, ta)
	out := filepath.Join(ta.dir, "secrets.rotated.json")
	if err := ta.run(context.Background(), ta.args([]string{"rotate", "node-ca", "--out", out}, "n1="+addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "secrets.pub.json still holds the previous public half") {
		t.Errorf("stdout = %q, want secrets.pub.json named", ta.stdout)
	}
}

// node renew without a node renews the nodes of the cluster whose certificates are due, and leaves
// the others.
func TestNodeRenewACluster(t *testing.T) {
	// The node CA is older than the due certificate, which would otherwise start with it.
	ta := newTestAppAt(t, time.Now().Add(-400*24*time.Hour))
	nodeCA := secretstest.NodeCA(t, ta.secrets)
	fresh, err := pki.IssueNode(nodeCA, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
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
	due, err := pki.IssueNode(nodeCA, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now().Add(-300*24*time.Hour))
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
	cert, err := pki.IssueNode(secretstest.NodeCA(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, issued)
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
		"issuer      CN=chalkos node CA lab " + issued.UTC().Format("2006-01") + "\n" +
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
	due, err := pki.IssueNode(secretstest.NodeCA(t, ta.secrets), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now().Add(-300*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := installedNode(t, ta, nil)
	dir := filepath.Join(s.Paths.StateDir, "chalkd")
	writeFile(t, filepath.Join(dir, chalkd.NodeCertificateFile), due.Certificate+due.Key)
	writeFile(t, filepath.Join(dir, chalkd.CAFile), ta.secrets.OSCA.Certificate)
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
