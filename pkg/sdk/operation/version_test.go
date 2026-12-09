package operation_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/operation"
)

// A version holds fingerprints of public values alone; it changes when the accept phase is
// applied and at the finish, and at no other transition.
func TestVersionsChangeTwicePerRotation(t *testing.T) {
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	names := []string{"tokenKey", "ca"}
	versions := func() []operation.MaterialVersion {
		t.Helper()
		v, err := operation.Versions(s, names)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := versions()
	if len(before) != 2 || before[0].Name != "ca" || before[1].Name != "tokenKey" {
		t.Fatalf("versions %+v, want ca and tokenKey in name order", before)
	}
	if v := before[0]; !strings.HasPrefix(v.Issuer, "sha256:") || len(v.Issuer) != len("sha256:")+12 || !slices.Equal(v.Trust, []string{v.Issuer}) {
		t.Fatalf("ca before the rotation: %+v", v)
	}
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: "cas"}, secretstest.Declarations(), now); err != nil {
		t.Fatal(err)
	}
	if got := operation.Changed(before, versions()); len(got) != 0 {
		t.Fatalf("the begin changed %v", got)
	}
	if err := s.RecordApplied(now); err != nil {
		t.Fatal(err)
	}
	accepted := versions()
	if got := operation.Changed(before, accepted); !slices.Equal(got, []string{"ca"}) {
		t.Fatalf("the accept phase applied changed %v, want ca", got)
	}
	for _, step := range []func() error{s.SwitchRotation, func() error { return s.RecordApplied(now) }, s.RefreshRotation, func() error { return s.RecordApplied(now) }} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
		if got := operation.Changed(accepted, versions()); len(got) != 0 {
			t.Fatalf("phase %s changed %v", s.Rotation.Phase, got)
		}
	}
	if err := s.FinishRotation(); err != nil {
		t.Fatal(err)
	}
	if got := operation.Changed(accepted, versions()); !slices.Equal(got, []string{"ca"}) {
		t.Fatalf("the finish changed %v, want ca", got)
	}
}

// A material the cluster no longer holds counts as changed; one recorded is compared alone.
func TestChangedByName(t *testing.T) {
	ca := operation.MaterialVersion{Name: "ca", Issuer: "sha256:5b1d0e2a9c41", Trust: []string{"sha256:5b1d0e2a9c41"}}
	key := operation.MaterialVersion{Name: "tokenKey", Issuer: "sha256:aaaaaaaaaaaa", Trust: []string{"sha256:aaaaaaaaaaaa"}}
	if got := operation.Changed([]operation.MaterialVersion{ca}, []operation.MaterialVersion{ca, key}); len(got) != 0 {
		t.Errorf("a material not recorded counted: %v", got)
	}
	if got := operation.Changed([]operation.MaterialVersion{ca, key}, []operation.MaterialVersion{ca}); !slices.Equal(got, []string{"tokenKey"}) {
		t.Errorf("a material gone: %v", got)
	}
	if _, err := operation.Versions(secretstest.Cluster(t, "lab", time.Now()), []string{"encryptionKey"}); err == nil {
		t.Error("a named-symmetric-key has a version")
	}
}
