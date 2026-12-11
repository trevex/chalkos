package engine

import (
	"context"
	"crypto/x509"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// testRenewer issues node certificates from a node issuer and counts them; checked is the
// certificate it reports it checked the node's, nil for none.
type testRenewer struct {
	t          *testing.T
	nodeIssuer pki.CertKey
	issued     []string
	checked    *x509.Certificate
}

func newTestRenewer(t *testing.T) *testRenewer {
	t.Helper()
	clusterCA, err := pki.NewClusterCA("lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	nodeIssuer, err := pki.NewNodeIssuer(clusterCA, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return &testRenewer{t: t, nodeIssuer: nodeIssuer}
}

func (r *testRenewer) Renew(_ context.Context, node string) ([]byte, []byte, *x509.Certificate, error) {
	r.issued = append(r.issued, node)
	cert, err := pki.IssueNode(r.nodeIssuer, pki.NodeNames{CommonName: node}, time.Now())
	return []byte(cert.Certificate), []byte(cert.Key), r.checked, err
}

// withCertificate gives the node a node certificate of the lifetime, which began the time ago.
func withCertificate(n *fakeNode, ago, lifetime time.Duration) {
	start := time.Now().Add(-ago)
	n.cert = &nodev1.CertificateStatus{Name: client.NameNode, Fingerprint: "old", NotBefore: timestamppb.New(start), NotAfter: timestamppb.New(start.Add(lifetime))}
}

// deliverWith runs a delivery of config v2 to every node with the renewer, which may be nil.
func (l *lab) deliverWith(out *lines, r Renewer) (*Record, error) {
	e := l.engineOf(out)
	e.Renewer = r
	rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, All: l.names(), Nodes: l.names()})
	if err != nil {
		return nil, err
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		return rec, err
	}
	return rec, e.Run(ctx)
}

func TestRunRenewsADueCertificate(t *testing.T) {
	l := newLab(t, "w1", "w2")
	// w1's certificate is three quarters through its year; w2's a quarter.
	withCertificate(l.nodes["w1"], 9*30*24*time.Hour, pki.LeafValidity)
	withCertificate(l.nodes["w2"], 3*30*24*time.Hour, pki.LeafValidity)
	r := newTestRenewer(t)
	var out lines
	rec, err := l.deliverWith(&out, r)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.issued, []string{"w1"}) {
		t.Errorf("issued %v, want w1's alone", r.issued)
	}
	if fp := l.nodes["w1"].cert.Fingerprint; fp == "old" {
		t.Error("w1 kept its old certificate")
	}
	if l.nodes["w2"].cert.Fingerprint != "old" {
		t.Error("w2's certificate, not due, was replaced")
	}
	for _, name := range []string{"w1", "w2"} {
		if l.nodes[name].config != "v2" {
			t.Errorf("%s runs %q, want the delivery after its certificate", name, l.nodes[name].config)
		}
	}
	if !strings.Contains(out.String(), "w1: renewed its node certificate, due since ") {
		t.Errorf("lines:\n%s", &out)
	}
	if rec.Plan[0].Nodes["w1"].State != Done {
		t.Errorf("w1 is %s", rec.Plan[0].Nodes["w1"].State)
	}
}

// A run delivers a renewed certificate only to a node that presents the certificate the renewer
// checked against the node's cutoff: the delivery dials the node anew, and another instance
// answering by its name gets no key.
func TestRunDeliversARenewalOnlyToTheNodeChecked(t *testing.T) {
	l := newLab(t, "w1")
	withCertificate(l.nodes["w1"], 9*30*24*time.Hour, pki.LeafValidity)
	r := newTestRenewer(t)
	checked, err := pki.IssueNode(r.nodeIssuer, pki.NodeNames{CommonName: "w1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if r.checked, err = pki.ParseCertificate([]byte(checked.Certificate)); err != nil {
		t.Fatal(err)
	}
	var out lines
	// The lab reaches its nodes over sockets without TLS, so no handshake presents the one checked.
	_, err = l.deliverWith(&out, r)
	if want := "no TLS connection to pin the node's certificate on"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("run = %v, want %q\n%s", err, want, &out)
	}
	if l.nodes["w1"].cert.Fingerprint != "old" {
		t.Error("a node that does not present the checked certificate got the new key")
	}
}

func TestRunWithoutARenewer(t *testing.T) {
	l := newLab(t, "w1")
	withCertificate(l.nodes["w1"], 11*30*24*time.Hour, pki.LeafValidity)
	var out lines
	if _, err := l.deliverWith(&out, nil); err != nil {
		t.Fatal(err)
	}
	if l.nodes["w1"].cert.Fingerprint != "old" {
		t.Error("a run without a renewer replaced a due certificate")
	}
}

// A resume reads the node's status anew: a certificate the resumed run delivered is not due, so
// it is not issued again.
func TestResumeAfterEnsureCertificate(t *testing.T) {
	l := newLab(t, "w1")
	withCertificate(l.nodes["w1"], 9*30*24*time.Hour, pki.LeafValidity)
	r := newTestRenewer(t)
	var out lines
	if _, err := l.deliverWith(&out, r); err != nil {
		t.Fatal(err)
	}
	if _, err := l.deliverWith(&out, r); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.issued, []string{"w1"}) {
		t.Errorf("issued %v, want w1's once", r.issued)
	}
}

// A node that runs no config, whose certificate is due, still gets its config delivered: chalkd
// refuses a certificate alone there, so the renewal follows the delivery.
func TestRunDeliversConfigBeforeTheRenewal(t *testing.T) {
	l := newLab(t, "w1")
	l.nodes["w1"].config = ""
	withCertificate(l.nodes["w1"], 9*30*24*time.Hour, pki.LeafValidity)
	r := newTestRenewer(t)
	var out lines
	if _, err := l.deliverWith(&out, r); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if l.nodes["w1"].config != "v2" {
		t.Errorf("w1 runs %q, want the delivered config", l.nodes["w1"].config)
	}
	if l.nodes["w1"].cert.Fingerprint == "old" {
		t.Error("w1's certificate was not renewed after its delivery")
	}
}

// A reboot of a node that runs no config, whose certificate is due, goes through: the renewal
// chalkd refuses there is left to a later run.
func TestRebootWithARefusedRenewal(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].config = ""
	withCertificate(l.nodes["w1"], 9*30*24*time.Hour, pki.LeafValidity)
	var out lines
	e := l.engineOf(&out)
	e.Renewer = newTestRenewer(t)
	if _, err := l.run(context.Background(), e, &MemoryStore{}, Request{Kind: KindReboot, Nodes: []string{"w1"}, All: l.names(), Until: UntilReboot, Timeout: 5 * time.Second}); err != nil {
		t.Fatalf("the reboot failed: %v\n%s", err, &out)
	}
	if l.nodes["w1"].cert.Fingerprint != "old" || !strings.Contains(out.String(), "w1: node certificate not renewed") {
		t.Errorf("w1's renewal: fingerprint %s, lines:\n%s", l.nodes["w1"].cert.Fingerprint, &out)
	}
}

// A reboot whose renewal after it fails, as when the node does not present the certificate the
// renewer checked, keeps the record that the node rebooted: a resume waits for that boot and
// reboots the node no second time.
func TestResumeAfterAFailedRenewalDoesNotRebootAgain(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	withCertificate(l.nodes["w1"], 9*30*24*time.Hour, pki.LeafValidity)
	r := newTestRenewer(t)
	checked, err := pki.IssueNode(r.nodeIssuer, pki.NodeNames{CommonName: "w1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if r.checked, err = pki.ParseCertificate([]byte(checked.Certificate)); err != nil {
		t.Fatal(err)
	}
	store := &MemoryStore{}
	req := Request{Kind: KindReboot, Nodes: []string{"w1"}, Named: []string{"w1"}, All: l.names(), Until: UntilReboot, Timeout: 5 * time.Second}
	var out lines
	e := l.engineOf(&out)
	e.Renewer = r
	if _, err := l.run(context.Background(), e, store, req); err == nil {
		t.Fatalf("the reboot passed though its renewal failed\n%s", &out)
	}
	rec, _, _ := store.Load(context.Background())
	r.checked = nil
	out = lines{}
	e = l.engineOf(&out)
	e.Renewer = r
	e.Store = store
	req.Resume = rec
	planned, err := e.Plan(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Resume(context.Background(), planned)
	if err == nil {
		err = e.Run(ctx)
	}
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := l.nodes["w1"]; n.called("Reboot") != 1 || n.cert.Fingerprint == "old" {
		t.Errorf("w1 got %v, certificate %s\n%s", n.calls, n.cert.Fingerprint, &out)
	}
}

// skipRenewer answers NotRenewed for every node.
type skipRenewer struct{}

func (skipRenewer) Renew(_ context.Context, node string) ([]byte, []byte, *x509.Certificate, error) {
	return nil, nil, nil, &NotRenewed{Reason: node + " is revoked; its certificate is not renewed"}
}

// A node the renewer answers NotRenewed for keeps its certificate with a warning, and the run goes
// on with it and the other nodes.
func TestRunSkipsARenewalTheRenewerDeclines(t *testing.T) {
	l := newLab(t, "w1", "w2")
	withCertificate(l.nodes["w1"], 9*30*24*time.Hour, pki.LeafValidity)
	withCertificate(l.nodes["w2"], 9*30*24*time.Hour, pki.LeafValidity)
	var out lines
	rec, err := l.deliverWith(&out, skipRenewer{})
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	for _, name := range []string{"w1", "w2"} {
		if l.nodes[name].cert.Fingerprint != "old" || l.nodes[name].config != "v2" || rec.Plan[0].Nodes[name].State != Done {
			t.Errorf("%s: certificate %s, config %q, state %s", name, l.nodes[name].cert.Fingerprint, l.nodes[name].config, rec.Plan[0].Nodes[name].State)
		}
		if want := name + " is revoked; its certificate is not renewed"; !strings.Contains(out.String(), want) {
			t.Errorf("lines:\n%s\nwant %q", &out, want)
		}
	}
}
