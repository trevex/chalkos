// Package pkitest issues the cluster's CAs for tests.
package pkitest

import (
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// NodeIssuer returns a new node issuer of cluster lab, valid from now, issued by a new cluster CA
// of lab.
func NodeIssuer(t testing.TB, now time.Time) pki.CertKey {
	t.Helper()
	clusterCA, err := pki.NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	nodeIssuer, err := pki.NewNodeIssuer(clusterCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	return nodeIssuer
}
