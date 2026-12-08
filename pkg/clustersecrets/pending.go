package clustersecrets

import (
	"slices"
	"strings"
	"time"
)

// PendingRevocation is an entry whose flavor part failed on the cluster; the cluster's next
// command, rotate and prune-revoked run it again first.
type PendingRevocation struct {
	Name     string    `json:"name"`
	Retired  bool      `json:"retired,omitempty"`
	Recorded time.Time `json:"recorded"`
}

// RecordPending records entries as pending at now, each in place of a pending entry of the same
// name.
func (s *Secrets) RecordPending(entries []PendingRevocation, now time.Time) {
	if len(entries) == 0 {
		return
	}
	s.own()
	for _, e := range entries {
		s.PendingRevocations = slices.DeleteFunc(s.PendingRevocations, func(p PendingRevocation) bool { return p.Name == e.Name })
		e.Recorded = now.UTC()
		s.PendingRevocations = append(s.PendingRevocations, e)
	}
	slices.SortFunc(s.PendingRevocations, func(a, b PendingRevocation) int { return strings.Compare(a.Name, b.Name) })
}

// ClearPending drops the pending entry of name, once its flavor part succeeded. It reports whether
// there was one.
func (s *Secrets) ClearPending(name string) bool {
	if !slices.ContainsFunc(s.PendingRevocations, func(p PendingRevocation) bool { return p.Name == name }) {
		return false
	}
	s.own()
	s.PendingRevocations = slices.DeleteFunc(s.PendingRevocations, func(p PendingRevocation) bool { return p.Name == name })
	if len(s.PendingRevocations) == 0 {
		s.PendingRevocations = nil
	}
	return true
}

// pendingNames are the names pending.
func (s Secrets) pendingNames() map[string]bool {
	names := map[string]bool{}
	for _, p := range s.PendingRevocations {
		names[p.Name] = true
	}
	return names
}
