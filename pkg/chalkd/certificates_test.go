package chalkd

import (
	"crypto/x509"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/pki"
)

func TestCertificateProblems(t *testing.T) {
	now := time.Now()
	cert := func(from, until time.Duration) *x509.Certificate {
		return &x509.Certificate{NotBefore: now.Add(from), NotAfter: now.Add(until)}
	}
	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{"leaf early", leafProblem(cert(-time.Hour, 300*24*time.Hour), now), ""},
		{"leaf in its last third", leafProblem(cert(-250*24*time.Hour, 100*24*time.Hour), now), "less than a third of its lifetime remains"},
		{"leaf expired", leafProblem(cert(-400*24*time.Hour, -time.Hour), now), "expired"},
		{"CA with years left", caProblem(cert(0, 2*pki.CAWarning), now, pki.CAWarning), ""},
		{"CA within its warning", caProblem(cert(0, pki.CAWarning-time.Hour), now, pki.CAWarning), "expires " + now.Add(pki.CAWarning-time.Hour).UTC().Format(time.DateOnly)},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
