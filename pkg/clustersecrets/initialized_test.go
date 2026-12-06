package clustersecrets_test

import (
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
)

// A cluster's bootstrap is recorded once: the same ID again changes nothing, another is refused,
// and the record is the cluster's part of the file, which a copy does not share.
func TestInitialized(t *testing.T) {
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	if s.InitializedOf("lab") != nil {
		t.Fatal("a new cluster is initialized")
	}
	before, copied := clustersecrets.Part(s, "lab"), s
	if err := s.SetInitialized("lab", "8f3a", now); err != nil {
		t.Fatal(err)
	}
	if i := s.InitializedOf("lab"); i == nil || i.ID != "8f3a" || copied.InitializedOf("lab") != nil {
		t.Fatalf("recorded %+v; the copy %+v", i, copied.InitializedOf("lab"))
	}
	if clustersecrets.Part(s, "lab") == before {
		t.Error("the record is no part of the cluster's entry")
	}
	if err := s.SetInitialized("lab", "8f3a", now.Add(time.Hour)); err != nil || !s.InitializedOf("lab").At.Equal(now.UTC()) {
		t.Errorf("the same ID again: %v, at %s", err, s.InitializedOf("lab").At)
	}
	if err := s.SetInitialized("lab", "77aa", now); err == nil || !strings.Contains(err.Error(), "with the ID 8f3a, not 77aa") {
		t.Errorf("another ID: %v", err)
	}
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	read, err := clustersecrets.Read(data, nil)
	if err != nil || read.InitializedOf("lab") == nil || read.InitializedOf("lab").ID != "8f3a" {
		t.Errorf("read back: %+v, %v", read.InitializedOf("lab"), err)
	}
}
