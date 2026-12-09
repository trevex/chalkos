package clustersecrets_test

import (
	"cmp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
)

// PublicValues give the value that issues and those trusted, as an output can hold them: the
// next value joins both once every node accepts it, the switch changes neither, and the finish
// drops the old one from the trusted.
func TestPublicValuesFollowIssuerOf(t *testing.T) {
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	d := secretstest.Declarations()
	certs := func(vs []clustersecrets.Value) []string {
		var out []string
		for _, v := range vs {
			out = append(out, cmp.Or(v.Certificate, v.PublicKey))
		}
		slices.Sort(out)
		return out
	}
	check := func(at, name, issuing string, trusted ...string) {
		t.Helper()
		got, tr, err := s.PublicValues(name)
		if err != nil {
			t.Fatalf("%s: %v", at, err)
		}
		if cmp.Or(got.Certificate, got.PublicKey) != issuing {
			t.Errorf("%s: %s issues from another value", at, name)
		}
		slices.Sort(trusted)
		if !slices.Equal(certs(tr), trusted) {
			t.Errorf("%s: %s trusts %d values, want %d", at, name, len(tr), len(trusted))
		}
	}
	old := s.Materials["ca"].Current.Certificate
	check("before", "ca", old, old)
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: "cas"}, d, now); err != nil {
		t.Fatal(err)
	}
	next := s.Materials["ca"].Next.Certificate
	check("accept, not applied", "ca", old, old)
	if err := s.RecordApplied(now); err != nil {
		t.Fatal(err)
	}
	check("accept applied", "ca", next, old, next)
	if err := s.SwitchRotation(); err != nil {
		t.Fatal(err)
	}
	check("switch", "ca", next, old, next)
	for _, step := range []func() error{func() error { return s.RecordApplied(now) }, s.RefreshRotation, func() error { return s.RecordApplied(now) }, s.FinishRotation} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	check("finish", "ca", next, next)

	// A signing key's are public keys; another type has none.
	if v, _, err := s.PublicValues("tokenKey"); err != nil || !strings.HasPrefix(v.PublicKey, "-----BEGIN PUBLIC KEY-----") {
		t.Errorf("tokenKey: %+v, %v", v, err)
	}
	if _, _, err := s.PublicValues("encryptionKey"); err == nil {
		t.Error("a named-symmetric-key has public values")
	}
}
