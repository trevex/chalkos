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

// PendingOf are the cluster's pending revocations, in name order; none for a cluster the file
// does not hold.
func (s Secrets) PendingOf(cluster string) []PendingRevocation {
	if c := s.Clusters[cluster]; c != nil {
		return c.PendingRevocations
	}
	return nil
}

// RecordPending records entries as pending on the cluster at now, each in place of a pending
// entry of the same name. A cluster the file does not hold records nothing.
func (s *Secrets) RecordPending(cluster string, entries []PendingRevocation, now time.Time) {
	if s.Clusters[cluster] == nil || len(entries) == 0 {
		return
	}
	s.own()
	c := s.Clusters[cluster]
	for _, e := range entries {
		c.PendingRevocations = slices.DeleteFunc(c.PendingRevocations, func(p PendingRevocation) bool { return p.Name == e.Name })
		e.Recorded = now.UTC()
		c.PendingRevocations = append(c.PendingRevocations, e)
	}
	slices.SortFunc(c.PendingRevocations, func(a, b PendingRevocation) int { return strings.Compare(a.Name, b.Name) })
}

// ClearPending drops the cluster's pending entry of name, once its flavor part succeeded. It
// reports whether there was one.
func (s *Secrets) ClearPending(cluster, name string) bool {
	if !slices.ContainsFunc(s.PendingOf(cluster), func(p PendingRevocation) bool { return p.Name == name }) {
		return false
	}
	s.own()
	c := s.Clusters[cluster]
	c.PendingRevocations = slices.DeleteFunc(c.PendingRevocations, func(p PendingRevocation) bool { return p.Name == name })
	if len(c.PendingRevocations) == 0 {
		c.PendingRevocations = nil
	}
	return true
}

// pendingNames are the names pending on any cluster.
func (s Secrets) pendingNames() map[string]bool {
	names := map[string]bool{}
	for _, c := range s.Clusters {
		if c == nil {
			continue
		}
		for _, p := range c.PendingRevocations {
			names[p.Name] = true
		}
	}
	return names
}
