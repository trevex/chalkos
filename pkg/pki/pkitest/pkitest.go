// Package pkitest issues the cluster's CAs for tests.
package pkitest

import (
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// NodeCA returns a new node CA of cluster lab, valid from now, issued by a new cluster CA of lab.
func NodeCA(t testing.TB, now time.Time) pki.CertKey {
	t.Helper()
	clusterCA, err := pki.NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	nodeCA, err := pki.NewNodeCA(clusterCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	return nodeCA
}
