package runsetup_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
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
	cert, key, err := runsetup.Renewer{Setup: setup}.Renew(t.Context(), "n1")
	if err != nil || len(cert) == 0 || len(key) == 0 {
		t.Fatalf("Renew = %d bytes, %d bytes, %v", len(cert), len(key), err)
	}
	if _, err := s.Retire("n1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := (runsetup.Renewer{Setup: setup}).Renew(t.Context(), "n1"); err == nil || !strings.HasPrefix(err.Error(), "n1 is retired") {
		t.Errorf("Renew of a retired name = %v", err)
	}
	without := &runsetup.Setup{Nodes: sim, Cluster: c}
	if without.Renews() {
		t.Error("renews without secrets")
	}
	if _, _, err := (runsetup.Renewer{Setup: without}).Renew(t.Context(), "n1"); err == nil {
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
