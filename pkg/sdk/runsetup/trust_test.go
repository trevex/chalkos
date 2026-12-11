package runsetup_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// TestPushTrustReportsWhoGotIt pushes to a node that does not answer and one that refuses the
// call, as a node without UpdateTrust does.
func TestPushTrustReportsWhoGotIt(t *testing.T) {
	_, sim := lab(t, "n1", "n2")
	sim.Nodes["n2"].Down = true
	s := secretstest.Cluster(t, "lab", time.Now())
	r, err := runsetup.PushTrust(t.Context(), sim, s, []string{"n1", "n2"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Asked != 2 || len(r.Pushed) != 0 || !slices.Equal(r.Unreachable, []string{"n2"}) || r.Failed["n1"] == nil {
		t.Errorf("report = %+v", r)
	}
	if want := []string{"pushed to 0 of 2 nodes (n2: unreachable; it gets the lists with its next delivery)"}; !slices.Equal(r.Lines(), want) {
		t.Errorf("lines = %q, want %q", r.Lines(), want)
	}
	if err := r.Refused(); err == nil || !strings.Contains(err.Error(), "the trust bundle was refused") {
		t.Errorf("Refused = %v", err)
	}
	var all runsetup.PushReport
	all.Add(r)
	all.Add(r)
	if all.Asked != 4 || len(all.Unreachable) != 2 || len(all.Failed) != 1 {
		t.Errorf("Add = %+v", all)
	}
}

// TestPushReportLines names the connections the nodes closed, by peer, and the nodes that missed
// the push.
func TestPushReportLines(t *testing.T) {
	r := runsetup.PushReport{Asked: 3, Pushed: []string{"n1"}, Unreachable: []string{"n3", "n2"},
		Closed: map[string]map[string]int{"cp2": {"n1": 2}, "admin": {"n1": 1}}}
	want := []string{
		"pushed to 1 of 3 nodes (n2: unreachable, n3: unreachable; they get the lists with their next delivery)",
		"chalkd closed 1 connection authenticated as admin (on n1)",
		"chalkd closed 2 connections authenticated as cp2 (on n1)",
	}
	if !slices.Equal(r.Lines(), want) {
		t.Errorf("lines =\n%q\nwant\n%q", r.Lines(), want)
	}
	if r.Refused() != nil {
		t.Errorf("Refused = %v", r.Refused())
	}
}

// TestUnreachable tells a node that did not answer from one that refused.
func TestUnreachable(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{client.Unsent(errors.New("dial")), true},
		{connect.NewError(connect.CodeUnavailable, "down"), true},
		{connect.NewError(connect.CodeDeadlineExceeded, "slow"), true},
		{connect.NewError(connect.CodePermissionDenied, "no"), false},
	} {
		if got := runsetup.Unreachable(tc.err); got != tc.want {
			t.Errorf("Unreachable(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// TestCatchUpTrust gives the bundle of the secrets, none without them.
func TestCatchUpTrust(t *testing.T) {
	c, sim := lab(t, "n1")
	s := secretstest.Cluster(t, "lab", time.Now())
	if (&runsetup.Setup{Nodes: sim, Cluster: c}).CatchUpTrust() != nil {
		t.Error("a bundle without secrets")
	}
	if (&runsetup.Setup{Nodes: sim, Cluster: c, Secrets: &s}).CatchUpTrust() == nil {
		t.Error("no bundle with secrets")
	}
}

// TestRenewer issues a node certificate from the cluster's node issuer, none to a retired name, and
// renews nothing without secrets.
func TestRenewer(t *testing.T) {
	c, sim := lab(t, "n1")
	s := secretstest.Cluster(t, "lab", time.Now())
	setup := &runsetup.Setup{Nodes: sim, Cluster: c, Secrets: &s}
	if !setup.Renews() {
		t.Fatal("a cluster whose images share no node issuer is not renewed")
	}
	cert, key, _, err := runsetup.Renewer{Setup: setup}.Renew(t.Context(), "n1")
	if err != nil || len(cert) == 0 || len(key) == 0 {
		t.Fatalf("Renew = %d bytes, %d bytes, %v", len(cert), len(key), err)
	}
	if _, err := s.Retire("n1"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := (runsetup.Renewer{Setup: setup}).Renew(t.Context(), "n1"); err == nil || !strings.HasPrefix(err.Error(), "n1 is retired") {
		t.Errorf("Renew of a retired name = %v", err)
	}
	without := &runsetup.Setup{Nodes: sim, Cluster: c}
	if without.Renews() {
		t.Error("renews without secrets")
	}
	if _, _, _, err := (runsetup.Renewer{Setup: without}).Renew(t.Context(), "n1"); err == nil {
		t.Error("Renew without secrets issued a certificate")
	}
}

// RenewNode issues a node a certificate of its cluster's node issuer for its names and delivers
// it under the caller's token; the node keeps the config it runs.
func TestRenewNodeDelivers(t *testing.T) {
	ctx := client.WithFence(t.Context(), client.Fence{Cluster: "lab", Generation: 1})
	c, sim := lab(t, "n1")
	sim.Nodes["n1"].Version = "v1"
	s := secretstest.Cluster(t, "lab", time.Now())
	st := &runsetup.Setup{Nodes: sim.View("test"), Cluster: c, Secrets: &s}
	leaf, err := st.RenewNode(ctx, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Subject.CommonName != "n1" {
		t.Fatalf("issued for %q", leaf.Subject.CommonName)
	}
	if !slices.Contains(sim.Events(), "apply n1 node certificate") {
		t.Fatalf("no delivery in %q", sim.Events())
	}
	if v := sim.Nodes["n1"].Version; v != "v1" {
		t.Fatalf("the node runs config %q after the delivery, want v1", v)
	}
	if _, err := s.Retire("n1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RenewNode(ctx, "n1"); err == nil || !strings.HasPrefix(err.Error(), "n1 is retired") {
		t.Fatalf("RenewNode of a retired name = %v", err)
	}
}

// instance is one machine that answers as a node, with the certificate it serves; applied is
// set once it took a node certificate.
type instance struct {
	nodev1connect.UnimplementedNodeServiceHandler
	name    string
	applied atomic.Bool
}

func (n *instance) Info(context.Context, *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	return &nodev1.InfoResponse{Mode: nodev1.Mode_MODE_NORMAL, NodeName: n.name}, nil
}

func (n *instance) ApplyConfig(_ context.Context, req *nodev1.ApplyConfigRequest) (*nodev1.ApplyConfigResponse, error) {
	if len(req.NodeKey) > 0 {
		n.applied.Store(true)
	}
	return &nodev1.ApplyConfigResponse{}, nil
}

// serveInstance serves an instance of node with cert and returns it and its address.
func serveInstance(t *testing.T, node string, cert pki.CertKey) (*instance, string) {
	t.Helper()
	pair, err := tls.X509KeyPair([]byte(cert.Certificate), []byte(cert.Key))
	if err != nil {
		t.Fatal(err)
	}
	n := &instance{name: node}
	server := connect.NewServer()
	nodev1connect.RegisterNodeServiceHandler(server, n)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	return n, sdktest.ServeTLS(t, mux, &tls.Config{Certificates: []tls.Certificate{pair}})
}

// TestRenewNodeDeliversOnlyToTheNodeChecked checks that RenewNode gives the new key only to the
// instance whose certificate passed its name's cutoff: when the name reaches another instance for
// the delivery, one with an older certificate the cluster's trust still accepts, that instance
// gets no key.
func TestRenewNodeDeliversOnlyToTheNodeChecked(t *testing.T) {
	c, _ := lab(t, "n1")
	s := secretstest.Cluster(t, "lab", time.Now())
	issuer := s.NodeIssuer.Current.CertKey()
	names := pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}
	old, err := pki.IssueNode(issuer, names, time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revoke("n1", "", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	current, err := pki.IssueNode(issuer, names, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sdk.AdminCertificate(s, "runsetup-test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	checked, checkedAddr := serveInstance(t, "n1", current)
	other, otherAddr := serveInstance(t, "n1", old)
	// The first dial reaches the instance that passes the cutoff, every later one the other.
	addrs := []string{checkedAddr, otherAddr}
	nodes := runsetup.Nodes{Dial: func(ctx context.Context, node string) (*client.Conn, error) {
		addr := addrs[0]
		if len(addrs) > 1 {
			addrs = addrs[1:]
		}
		conn, _, err := sdk.DialInstalled(ctx, addr, s, node, admin)
		return conn, err
	}}
	st := &runsetup.Setup{Nodes: nodes, Cluster: c, Secrets: &s}
	_, err = st.RenewNode(client.WithFence(t.Context(), client.Fence{Cluster: "lab", Generation: 1}), "n1")
	if other.applied.Load() {
		t.Fatal("an instance whose certificate the cutoff check never saw got the new key")
	}
	if want := "n1: the node answering the delivery presents another certificate"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("RenewNode = %v, want %q", err, want)
	}
	if checked.applied.Load() {
		t.Fatal("the checked instance got a key it was not dialled for")
	}
}
