package clustersecrets_test

import (
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
)

// A cluster's bootstrap is recorded once: the same ID again changes nothing, another is refused,
// and the record is part of what a run owns, which a copy does not share.
func TestInitialized(t *testing.T) {
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	if s.Initialized != nil {
		t.Fatal("a new cluster is initialized")
	}
	before, copied := clustersecrets.Part(s), s
	if err := s.SetInitialized("8f3a", now); err != nil {
		t.Fatal(err)
	}
	if i := s.Initialized; i == nil || i.ID != "8f3a" || copied.Initialized != nil {
		t.Fatalf("recorded %+v; the copy %+v", i, copied.Initialized)
	}
	if clustersecrets.Part(s) == before {
		t.Error("the record is no part of the run's part")
	}
	if err := s.SetInitialized("8f3a", now.Add(time.Hour)); err != nil || !s.Initialized.At.Equal(now.UTC()) {
		t.Errorf("the same ID again: %v, at %s", err, s.Initialized.At)
	}
	if err := s.SetInitialized("77aa", now); err == nil || !strings.Contains(err.Error(), "with the ID 8f3a, not 77aa") {
		t.Errorf("another ID: %v", err)
	}
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	read, err := clustersecrets.Read(data, nil)
	if err != nil || read.Initialized == nil || read.Initialized.ID != "8f3a" {
		t.Errorf("read back: %+v, %v", read.Initialized, err)
	}
}
