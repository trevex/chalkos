package kube_test

import (
	"slices"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource/kube"
)

// A new cluster's trust is its first generation, its cluster CA, empty lists of version one and
// the expiries of its CAs.
func TestTrustStatusOfNewSecrets(t *testing.T) {
	s := secretstest.Cluster(t, "prod", time.Now())
	got, err := kube.TrustStatus(s, secretstest.Declarations())
	if err != nil {
		t.Fatal(err)
	}
	ca, err := pki.ParseCertificate([]byte(s.CA.Current.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	if got.Generation != 1 || !slices.Equal(got.CAFingerprints, []string{pki.Fingerprint(ca.Raw)}) || got.RevocationsVersion != 1 {
		t.Errorf("trust = generation %d, fingerprints %v, revocations version %d", got.Generation, got.CAFingerprints, got.RevocationsVersion)
	}
	if got.Revoked != nil || got.Retired != nil || got.Pending != nil || got.Rotation != nil {
		t.Errorf("trust of new secrets = %+v", got)
	}
	var targets []string
	for _, e := range got.Expiries {
		targets = append(targets, e.Target)
	}
	if want := []string{"prod/ca", "prod/node-issuer", "prod/cas"}; !slices.Equal(targets, want) {
		t.Errorf("expiry targets = %v, want %v", targets, want)
	}
	if e := got.Expiries[0]; !e.NotAfter.Time.Equal(ca.NotAfter) || !e.RenewAt.Time.Equal(pki.RenewAt(ca)) {
		t.Errorf("the cluster CA's expiry = %+v", e)
	}
}

// The trust names the revoked and retired names, the pending revocations, the rotation that runs
// and every cluster CA nodes trust, the one that issues first.
func TestTrustStatusOfAChangedCluster(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	s := secretstest.Cluster(t, "prod", now)
	cutoff, err := s.Revoke("web-1", "lost", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Retire("web-2"); err != nil {
		t.Fatal(err)
	}
	s.RecordPending([]clustersecrets.PendingRevocation{{Name: "web-2", Retired: true}}, now)
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "prod", Name: clustersecrets.TargetCA}, secretstest.Declarations(), now); err != nil {
		t.Fatal(err)
	}
	got, err := kube.TrustStatus(s, secretstest.Declarations())
	if err != nil {
		t.Fatal(err)
	}
	if got.Generation != int64(s.TrustGeneration) || got.RevocationsVersion != 2 {
		t.Errorf("generation %d, revocations version %d", got.Generation, got.RevocationsVersion)
	}
	if len(got.Revoked) != 1 || got.Revoked[0].Name != "web-1" || got.Revoked[0].Reason != "lost" || !got.Revoked[0].IssuedBefore.Time.Equal(cutoff.IssuedBefore) {
		t.Errorf("revoked = %+v", got.Revoked)
	}
	if !slices.Equal(got.Retired, []string{"web-2"}) {
		t.Errorf("retired = %v", got.Retired)
	}
	if len(got.Pending) != 1 || got.Pending[0].Name != "web-2" || !got.Pending[0].Retired || !got.Pending[0].Recorded.Time.Equal(now) {
		t.Errorf("pending = %+v", got.Pending)
	}
	if r := got.Rotation; r == nil || r.Target != "prod/ca" || r.Phase != string(clustersecrets.PhaseAccept) || r.Applied || !r.Begun.Time.Equal(now) {
		t.Errorf("rotation = %+v", got.Rotation)
	}
	want, err := pki.Fingerprints(s.CABundle())
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != 2 || !slices.Equal(got.CAFingerprints, want) {
		t.Errorf("fingerprints = %v, want the current and the next cluster CA %v", got.CAFingerprints, want)
	}
}
