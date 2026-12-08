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
	s.RecordPending([]PendingRevocation{{Name: "w7", Retired: true}, {Name: "cp2"}}, recorded)
	want := []PendingRevocation{{Name: "cp2", Recorded: recorded}, {Name: "w7", Retired: true, Recorded: recorded}}
	if got := s.PendingRevocations; !slices.Equal(got, want) {
		t.Fatalf("PendingRevocations = %v, want %v", got, want)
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
	if !slices.Equal(read.PendingRevocations, want) {
		t.Errorf("read back %v, want %v", read.PendingRevocations, want)
	}
	if !s.ClearPending("cp2") || s.ClearPending("cp2") {
		t.Error("ClearPending does not report what it dropped")
	}
	if got := s.PendingRevocations; len(got) != 1 || got[0].Name != "w7" {
		t.Errorf("after ClearPending: %v", got)
	}
}
