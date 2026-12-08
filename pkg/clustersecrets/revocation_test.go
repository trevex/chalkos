package clustersecrets

import (
	"bytes"
	"crypto/x509"
	"slices"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/pki"
)

func TestGenerateStartsTheLists(t *testing.T) {
	s, err := Generate("lab", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if s.TrustGeneration != 1 {
		t.Errorf("trust generation %d, want 1", s.TrustGeneration)
	}
	rev, err := s.RevocationList()
	if err != nil || rev.Version != 1 || len(rev.Entries) != 0 {
		t.Errorf("revocations %+v, %v; want version 1, empty", rev, err)
	}
	ret, err := s.RetiredList()
	if err != nil || ret.Version != 1 || len(ret.Names) != 0 {
		t.Errorf("retired %+v, %v; want version 1, empty", ret, err)
	}
	if string(s.Revocations.List) != `{"version":1,"entries":[]}` || string(s.Retired.List) != `{"version":1,"names":[]}` {
		t.Errorf("lists %s and %s", s.Revocations.List, s.Retired.List)
	}
}

func TestRevokeWritesACutoff(t *testing.T) {
	s := generate(t)
	gen := s.TrustGeneration
	at := now.Add(1500 * time.Millisecond)
	e, err := s.Revoke("cp2", "disk replaced; reinstalling", at)
	if err != nil {
		t.Fatal(err)
	}
	// The cutoff is the second after the revoke's, so a certificate issued within that second is
	// refused too.
	want := Revocation{Name: "cp2", IssuedBefore: now.Add(2 * time.Second), Reason: "disk replaced; reinstalling"}
	if e != want {
		t.Errorf("Revoke = %+v, want %+v", e, want)
	}
	rev, err := s.RevocationList()
	if err != nil {
		t.Fatal(err)
	}
	if rev.Version != 2 || !slices.Equal(rev.Entries, []Revocation{want}) || s.Revocations.Version != 2 {
		t.Errorf("revocations %+v", rev)
	}
	if s.TrustGeneration != gen+1 {
		t.Errorf("trust generation %d, want %d", s.TrustGeneration, gen+1)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("the list does not validate: %v", err)
	}
	later := now.Add(time.Hour)
	if _, err := s.Revoke("cp2", "again", later); err != nil {
		t.Fatal(err)
	}
	rev, _ = s.RevocationList()
	if len(rev.Entries) != 1 || !rev.Entries[0].IssuedBefore.Equal(later.Add(time.Second)) || rev.Version != 3 {
		t.Errorf("a second revoke: %+v", rev)
	}
	if cutoff, ok := s.CutoffOf("cp2"); !ok || !cutoff.Equal(later.Add(time.Second)) {
		t.Errorf("CutoffOf = %v, %v", cutoff, ok)
	}
}

// TestRevokeKeepsALaterCutoff never moves a cutoff back: one moved past a certificate handed to
// the revoked node stays, so revoking again within that second still refuses the certificate.
func TestRevokeKeepsALaterCutoff(t *testing.T) {
	s := generate(t)
	if _, err := s.Revoke("cp2", "", now); err != nil {
		t.Fatal(err)
	}
	issued := now.Add(2 * time.Second)
	moved, ok, err := s.MoveCutoff("cp2", issued)
	if err != nil || !ok {
		t.Fatalf("MoveCutoff = %v, %v", ok, err)
	}
	e, err := s.Revoke("cp2", "again", issued)
	if err != nil {
		t.Fatal(err)
	}
	if !e.IssuedBefore.Equal(moved.IssuedBefore) || e.Reason != "again" {
		t.Errorf("Revoke = %+v, want the cutoff %v kept with the new reason", e, moved.IssuedBefore)
	}
}

func TestRetire(t *testing.T) {
	s := generate(t)
	gen := s.TrustGeneration
	for _, name := range []string{"w7", "bootstrap-cp"} {
		if changed, err := s.Retire(name); err != nil || !changed {
			t.Fatalf("Retire(%s) = %v, %v", name, changed, err)
		}
	}
	ret, err := s.RetiredList()
	if err != nil {
		t.Fatal(err)
	}
	if ret.Version != 3 || !slices.Equal(ret.Names, []string{"bootstrap-cp", "w7"}) || s.TrustGeneration != gen+2 {
		t.Errorf("retired %+v at generation %d", ret, s.TrustGeneration)
	}
	if changed, err := s.Retire("w7"); err != nil || changed || s.TrustGeneration != gen+2 {
		t.Errorf("retiring a retired name: %v, %v, generation %d", changed, err, s.TrustGeneration)
	}
	if !s.IsRetired("w7") || s.IsRetired("w8") {
		t.Error("IsRetired")
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestUnrevoke(t *testing.T) {
	s := generate(t)
	if _, err := s.Revoke("cp2", "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Retire("w7"); err != nil {
		t.Fatal(err)
	}
	gen := s.TrustGeneration
	if err := s.Unrevoke("cp2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.CutoffOf("cp2"); ok || s.TrustGeneration != gen+1 || s.Revocations.Version != 3 {
		t.Errorf("after Unrevoke: generation %d, version %d", s.TrustGeneration, s.Revocations.Version)
	}
	if err := s.Unrevoke("w7"); err == nil || err.Error() != "w7 is retired, and retired names can't be restored; a replacement node needs a new name" {
		t.Errorf("Unrevoke of a retired name: %v", err)
	}
	if err := s.Unrevoke("cp9"); err == nil || err.Error() != "cp9 is not revoked" {
		t.Errorf("Unrevoke of a name without an entry: %v", err)
	}
}

func TestPruneRevocations(t *testing.T) {
	s := generate(t)
	old := now.Add(-pki.LeafValidity - time.Hour)
	for name, at := range map[string]time.Time{"old": old, "pending": old, "young": now.Add(-time.Hour)} {
		if _, err := s.Revoke(name, "", at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Retire("w7"); err != nil {
		t.Fatal(err)
	}
	s.RecordPending([]PendingRevocation{{Name: "pending"}}, now)
	gen := s.TrustGeneration
	pruned, err := s.PruneRevocations(now)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pruned, []string{"old"}) || s.TrustGeneration != gen+1 {
		t.Errorf("pruned %v at generation %d", pruned, s.TrustGeneration)
	}
	for _, name := range []string{"pending", "young"} {
		if _, ok := s.CutoffOf(name); !ok {
			t.Errorf("%s was pruned", name)
		}
	}
	if !s.IsRetired("w7") {
		t.Error("a retired name was pruned")
	}
	if pruned, err := s.PruneRevocations(now); err != nil || pruned != nil || s.TrustGeneration != gen+1 {
		t.Errorf("a prune of nothing: %v, %v", pruned, err)
	}
}

// TestPruneWaitsForTheLongestClientLifetime keeps a cutoff until the longest client certificate
// issued could have expired: a client issued for two years outlives a node certificate's year.
func TestPruneWaitsForTheLongestClientLifetime(t *testing.T) {
	s := generate(t)
	const month = 30 * 24 * time.Hour
	if !s.RaiseClientLifetime(2 * 365 * 24 * time.Hour) {
		t.Fatal("a two-year client did not raise the recorded lifetime")
	}
	if _, err := s.Revoke("dashboard", "", now); err != nil {
		t.Fatal(err)
	}
	if pruned, err := s.PruneRevocations(now.Add(13 * month)); err != nil || pruned != nil {
		t.Errorf("a prune 13 months on: %v, %v; want the cutoff kept", pruned, err)
	}
	if pruned, err := s.PruneRevocations(now.Add(25 * month)); err != nil || !slices.Equal(pruned, []string{"dashboard"}) {
		t.Errorf("a prune 25 months on: %v, %v; want dashboard pruned", pruned, err)
	}
}

func TestRaiseClientLifetimeNeverLowersIt(t *testing.T) {
	s := generate(t)
	if !s.RaiseClientLifetime(48*time.Hour) || s.RaiseClientLifetime(24*time.Hour) || s.RaiseClientLifetime(48*time.Hour) {
		t.Error("RaiseClientLifetime reported a change that is none")
	}
	if got := time.Duration(s.LongestClientLifetime); got != 48*time.Hour {
		t.Errorf("recorded %v, want 48h", got)
	}
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"longestClientLifetime": "48h0m0s"`)) {
		t.Errorf("the file does not keep the lifetime as a duration:\n%s", data)
	}
	read, err := ReadJSON(data)
	if err != nil || read.LongestClientLifetime != s.LongestClientLifetime {
		t.Errorf("read back %v, %v", time.Duration(read.LongestClientLifetime), err)
	}
}

// rotateThrough runs a rotation of the target through every phase, recording each applied, and
// calls after with each step's index once it ran.
func rotateThrough(t *testing.T, s *Secrets, name, cluster string, after func(i int)) {
	t.Helper()
	applied := func() error { return s.RecordApplied(now) }
	steps := []func() error{
		func() error { return begin(s, name, cluster, now) },
		applied,
		s.SwitchRotation,
		applied,
		s.RefreshRotation,
		applied,
		s.FinishRotation,
		applied,
		s.EndRotation,
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		after(i)
	}
}

func TestTrustGenerationMoves(t *testing.T) {
	for _, tc := range []struct{ name, cluster string }{{TargetCA, "lab"}, {TargetNodeIssuer, "lab"}} {
		t.Run(tc.name, func(t *testing.T) {
			s := generate(t)
			moves := []bool{true, false, true, false, false, false, true, false, true}
			gen := s.TrustGeneration
			rotateThrough(t, &s, tc.name, tc.cluster, func(i int) {
				if moved := s.TrustGeneration == gen+1; moved != moves[i] {
					t.Errorf("step %d moved the generation %d → %d", i, gen, s.TrustGeneration)
				}
				gen = s.TrustGeneration
			})
			if err := s.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
	s := generate(t)
	gen := s.TrustGeneration
	rotateThrough(t, &s, "cas", "lab", func(int) {})
	if s.TrustGeneration != gen {
		t.Error("a rotation of the cluster's CAs moved the trust generation")
	}
}

func TestCASwitchSignsTheListsAnew(t *testing.T) {
	s := generate(t)
	if _, err := s.Revoke("cp2", "", now); err != nil {
		t.Fatal(err)
	}
	// Once the rotation ends, the file trusts the new cluster CA alone, and each step's Validate
	// verified the lists under the cluster CAs it trusted then.
	rotateThrough(t, &s, TargetCA, "lab", func(int) {})
	if _, ok := s.CutoffOf("cp2"); !ok {
		t.Error("the switch lost the revocation")
	}
}

func TestValidateRefusesABadSignature(t *testing.T) {
	s := generate(t)
	s.Revocations.Signature = append([]byte(nil), s.Revocations.Signature...)
	s.Revocations.Signature[len(s.Revocations.Signature)/2] ^= 1
	err := s.Validate()
	if want := "revocations: the list's signature does not verify under any trusted cluster CA"; err == nil || err.Error() != want {
		t.Errorf("Validate = %v, want %q", err, want)
	}
	s = generate(t)
	other, err := pki.NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := Secrets{CA: caMaterial(other)}.sign(1, Retired{Version: 1, Names: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	s.Retired = signed
	if err := s.Validate(); err == nil || err.Error() != "retired: the list's signature does not verify under any trusted cluster CA" {
		t.Errorf("a list signed by another cluster CA: %v", err)
	}
}

// The lists are signed by the cluster CA of their file, and another cluster's CA does not verify
// them.
func TestListsAreSignedByTheClusterCA(t *testing.T) {
	s, _ := Generate("prod", "", now)
	if _, err := s.Revoke("w7", "disk", now); err != nil {
		t.Fatal(err)
	}
	ca, _ := pki.ParseCertificate([]byte(s.CA.Current.Certificate))
	if err := pki.VerifyList([]*x509.Certificate{ca}, s.Revocations.List, s.Revocations.Signature); err != nil {
		t.Errorf("VerifyList: %v", err)
	}
	other, _ := Generate("edge", "", now)
	oca, _ := pki.ParseCertificate([]byte(other.CA.Current.Certificate))
	if pki.VerifyList([]*x509.Certificate{oca}, s.Revocations.List, s.Revocations.Signature) == nil {
		t.Error("another cluster's CA verifies prod's list")
	}
}
