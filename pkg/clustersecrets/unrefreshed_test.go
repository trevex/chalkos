package clustersecrets

import (
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	readAt   = time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	laterAt  = readAt.Add(time.Hour)
	recordAt = readAt.Add(2 * time.Hour)
)

// TestRecordRefreshes drops the revocations tried that are not left, lists those left once,
// recorded now, and keeps the others, which another command recorded.
func TestRecordRefreshes(t *testing.T) {
	s := pending(map[string][]Unrefreshed{
		"lab": {
			{Node: "w1", Listed: true, Recorded: readAt},
			{Node: "w2", Recorded: readAt},
		},
		"edge": {{Node: "w1", Recorded: readAt}},
	})
	before := slices.Clone(s.PendingOf("lab"))
	changed := s.RecordRefreshes("lab",
		[]Unrefreshed{{Node: "w1", Recorded: readAt}, {Node: "w2", Recorded: readAt}, {Node: "w3"}},
		[]Unrefreshed{{Node: "w2", Listed: true}, {Node: "w3"}},
		recordAt,
	)
	want := []Unrefreshed{
		{Node: "w2", Listed: true, Recorded: recordAt},
		{Node: "w3", Recorded: recordAt},
	}
	if !changed || !slices.Equal(s.PendingOf("lab"), want) {
		t.Errorf("changed %v, recorded %v; want true and %v", changed, s.PendingOf("lab"), want)
	}
	if edge := s.PendingOf("edge"); len(edge) != 1 || !edge[0].Recorded.Equal(readAt) {
		t.Errorf("recording lab changed edge: %v", edge)
	}
	if before[0].Node != "w1" || !before[0].Listed {
		t.Error("RecordRefreshes changed the slice it replaced")
	}
	if s.RecordRefreshes("lab", nil, nil, recordAt) {
		t.Error("recording nothing changed the record")
	}
	s.RecordRefreshes("lab", want, nil, recordAt)
	if s.PendingOf("lab") != nil {
		t.Errorf("recorded %v, want none", s.PendingOf("lab"))
	}
	if s.RecordRefreshes("nope", nil, want, recordAt) {
		t.Error("recorded the revocations of a cluster the file does not hold")
	}
}

// TestRecordRefreshesKeepsALaterFailure keeps a failure another command recorded after the
// refresh read the record, whether the record held the revocation then or not: the refresh
// tried what the node had been handed before, not what it was handed since.
func TestRecordRefreshesKeepsALaterFailure(t *testing.T) {
	later := []Unrefreshed{
		{Node: "w1", Recorded: laterAt},
		{Node: "w2", Listed: true, Recorded: laterAt},
	}
	s := pending(map[string][]Unrefreshed{"lab": slices.Clone(later)})
	// w1 was recorded when the refresh read the record, w2 was not.
	if s.RecordRefreshes("lab", []Unrefreshed{{Node: "w1", Recorded: readAt}, {Node: "w2"}}, nil, recordAt) {
		t.Errorf("recorded %v, want %v kept", s.PendingOf("lab"), later)
	}
}

// TestRecordRefreshesKeepsListed keeps a revocation marked listed when a refresh that failed
// records it again without the mark.
func TestRecordRefreshesKeepsListed(t *testing.T) {
	s := pending(map[string][]Unrefreshed{"lab": {{Node: "w1", Listed: true, Recorded: laterAt}}})
	s.RecordRefreshes("lab", []Unrefreshed{{Node: "w1"}}, []Unrefreshed{{Node: "w1"}}, recordAt)
	if want := []Unrefreshed{{Node: "w1", Listed: true, Recorded: recordAt}}; !slices.Equal(s.PendingOf("lab"), want) {
		t.Errorf("recorded %v, want %v", s.PendingOf("lab"), want)
	}
}

// TestUnrefreshedRoundTrip keeps the record in the cluster's part of the secrets file, under
// camelCase names, and leaves it out while it is empty.
func TestUnrefreshedRoundTrip(t *testing.T) {
	s := generate(t)
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "pendingRevocations") {
		t.Error("an empty record is written")
	}
	s.Clusters["lab"].PendingRevocations = []Unrefreshed{{Node: "w1", Listed: true, Recorded: readAt}}
	if data, err = s.Encode(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"pendingRevocations": [`) || !strings.Contains(string(data), `"listed": true`) ||
		!strings.Contains(string(data), `"recorded": "2026-11-01T08:00:00Z"`) {
		t.Errorf("the record is not written as pendingRevocations:\n%s", data)
	}
	read, err := Read(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(read.PendingOf("lab"), s.PendingOf("lab")) {
		t.Errorf("read back %v, want %v", read.PendingOf("lab"), s.PendingOf("lab"))
	}
}

func TestUnrefreshedOf(t *testing.T) {
	s := pending(map[string][]Unrefreshed{"lab": {{Node: "w1"}, {Node: "w2"}}, "edge": {{Node: "r1"}}})
	if got := s.UnrefreshedOf("lab"); !slices.Equal(got, []string{"w1", "w2"}) {
		t.Errorf("lab: %v, want w1 and w2", got)
	}
	if got := s.UnrefreshedOf("other"); got != nil {
		t.Errorf("other: %v, want none", got)
	}
}

// pending is a secrets file whose clusters hold the pending revocations alone.
func pending(clusters map[string][]Unrefreshed) Secrets {
	s := Secrets{Clusters: map[string]*Cluster{}}
	for name, p := range clusters {
		s.Clusters[name] = &Cluster{PendingRevocations: p}
	}
	return s
}
