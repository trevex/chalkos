package pki

import "testing"

// A cluster CA is a ten-year root that may sign one CA below it, the node issuer, and names its
// cluster and month, which ClusterCACluster reads back.
func TestNewClusterCA(t *testing.T) {
	ca, err := NewClusterCA("prod", now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := ca.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cert.Subject.CommonName, "chalkos cluster CA prod 2026-10"; got != want {
		t.Errorf("subject = %q, want %q", got, want)
	}
	if !cert.IsCA || cert.MaxPathLen != 1 || cert.MaxPathLenZero {
		t.Errorf("IsCA %v, MaxPathLen %d, MaxPathLenZero %v; want a CA of path length 1", cert.IsCA, cert.MaxPathLen, cert.MaxPathLenZero)
	}
	if got := cert.NotAfter.Sub(now); got != CAValidity {
		t.Errorf("valid for %v, want %v", got, CAValidity)
	}
	if err := ValidateRoot(ca.Certificate); err != nil {
		t.Errorf("ValidateRoot: %v", err)
	}
	if got := ClusterCACluster(cert); got != "prod" {
		t.Errorf("ClusterCACluster = %q, want prod", got)
	}
	// The node issuer under it verifies as it does under a cluster CA.
	nodeIssuer, err := NewNodeIssuer(ca, "prod", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNodeIssuer(nodeIssuer.Certificate, ca.Certificate); err != nil {
		t.Errorf("VerifyNodeIssuer: %v", err)
	}
}

func TestNewClusterCARefusesABadName(t *testing.T) {
	for _, name := range []string{"", "a b", "tab\tname"} {
		if _, err := NewClusterCA(name, now); err == nil {
			t.Errorf("NewClusterCA(%q) succeeded", name)
		}
	}
}

func TestClusterCAClusterOfOtherSubjects(t *testing.T) {
	for _, cn := range []string{"chalkos cluster CA", "chalkos cluster CA prod", "chalkos cluster CA prod 26-10", "chalkos node issuer prod 2026-10"} {
		ca, err := NewCA(cn, now)
		if err != nil {
			t.Fatal(err)
		}
		cert, _, _ := ca.Parse()
		if got := ClusterCACluster(cert); got != "" {
			t.Errorf("ClusterCACluster(%q) = %q, want empty", cn, got)
		}
	}
}
