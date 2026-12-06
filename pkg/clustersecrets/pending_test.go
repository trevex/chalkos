package clustersecrets

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPendingRevocations(t *testing.T) {
	s := generate(t)
	recorded := now.Add(time.Hour)
	s.RecordPending("lab", []PendingRevocation{{Name: "w7", Retired: true}, {Name: "cp2"}}, recorded)
	want := []PendingRevocation{{Name: "cp2", Recorded: recorded}, {Name: "w7", Retired: true, Recorded: recorded}}
	if got := s.PendingOf("lab"); !slices.Equal(got, want) {
		t.Fatalf("PendingOf = %v, want %v", got, want)
	}
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"pendingRevocations": [`) || !strings.Contains(string(data), `"retired": true`) {
		t.Errorf("pending revocations are not written as pendingRevocations:\n%s", data)
	}
	read, err := Read(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(read.PendingOf("lab"), want) {
		t.Errorf("read back %v, want %v", read.PendingOf("lab"), want)
	}
	if !s.ClearPending("lab", "cp2") || s.ClearPending("lab", "cp2") {
		t.Error("ClearPending does not report what it dropped")
	}
	if got := s.PendingOf("lab"); len(got) != 1 || got[0].Name != "w7" {
		t.Errorf("after ClearPending: %v", got)
	}
	s.RecordPending("nope", []PendingRevocation{{Name: "x"}}, recorded)
	if s.PendingOf("nope") != nil {
		t.Error("recorded for a cluster the file does not hold")
	}
}
