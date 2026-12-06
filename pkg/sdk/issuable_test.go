package sdk

import (
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
)

// TestIssuableName refuses a retired name and a name whose cutoff lies ahead, and passes others.
func TestIssuableName(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	s := secretstest.Cluster(t, "lab", now)
	if _, err := s.Retire("w7"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revoke("cp2", "disk replaced", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := IssuableName(s, "w7", now); err == nil || err.Error() != "w7 is retired; a retired name can't be issued again. Give the machine a new name" {
		t.Errorf("w7: %v", err)
	}
	want := "cp2's cutoff " + now.Add(time.Hour+time.Second).Format(time.RFC3339) + " lies ahead; it is renewed after it"
	if err := IssuableName(s, "cp2", now); err == nil || err.Error() != want {
		t.Errorf("cp2: %v, want %q", err, want)
	}
	for _, at := range []time.Time{now.Add(time.Hour + time.Second), now.Add(2 * time.Hour)} {
		if err := IssuableName(s, "cp2", at); err != nil {
			t.Errorf("cp2 at %s: %v", at, err)
		}
	}
	if err := IssuableName(s, "cp1", now); err != nil {
		t.Errorf("cp1: %v", err)
	}
}
