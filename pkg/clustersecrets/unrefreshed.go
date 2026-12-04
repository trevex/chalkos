package clustersecrets

import (
	"slices"
	"strings"
	"time"
)

// Unrefreshed is the revocation of a node, which the flavor of its cluster lists as revoked, that a
// command run with --ignore-revoked did not refresh after it handed the node certificates or CA
// material. Until a refresh succeeds, pruning the cluster's revoked nodes may drop the node while
// what it got is still valid, so chalkctl prunes nothing for the cluster and retries the refresh
// first.
type Unrefreshed struct {
	Node string `json:"node"`
	// Listed is set when the flavor listed the node as revoked before it was handed what it got,
	// so a refresh that finds it dropped from the list since revokes it again. Otherwise whether
	// it was revoked was unknown, and a refresh first reads whether it is.
	Listed bool `json:"listed,omitempty"`
	// Recorded is when the failed refresh was recorded. A refresh that read the record before
	// another command recorded the revocation again clears only what it read, which the time
	// tells apart.
	Recorded time.Time `json:"recorded,omitzero"`
}

// PendingOf are the cluster's pending revocations; none for a cluster the file does not hold.
func (s Secrets) PendingOf(cluster string) []Unrefreshed {
	if c := s.Clusters[cluster]; c != nil {
		return c.PendingRevocations
	}
	return nil
}

// RecordRefreshes updates the cluster's pending revocations after a refresh of the revocations tried, of which those in
// left were not refreshed. Each of tried carries the time the record held it with when the
// refresh read the record, the zero time if it held none. RecordRefreshes drops an entry of
// tried unless it is left or another command recorded it again since, at another time; it lists
// each of left once, recorded at now, in place of an entry for the same node, and listed if
// either is; it keeps every other entry. It reports whether the record changed. The slice it
// replaces is left as it was. A cluster the file does not hold records nothing: chalkctl hands no
// flavor material to the nodes of a cluster without secrets.
func (s *Secrets) RecordRefreshes(cluster string, tried, left []Unrefreshed, now time.Time) bool {
	if s.Clusters[cluster] == nil {
		return false
	}
	s.own()
	c := s.Clusters[cluster]
	same := func(a Unrefreshed) func(Unrefreshed) bool {
		return func(b Unrefreshed) bool { return a.Node == b.Node }
	}
	left = slices.Clone(left)
	var record []Unrefreshed
	for _, u := range c.PendingRevocations {
		if i := slices.IndexFunc(left, same(u)); i >= 0 {
			// Left again: recorded anew below.
			left[i].Listed = left[i].Listed || u.Listed
			continue
		}
		if !slices.ContainsFunc(tried, func(t Unrefreshed) bool { return same(u)(t) && t.Recorded.Equal(u.Recorded) }) {
			record = append(record, u)
		}
	}
	for _, u := range left {
		if !slices.ContainsFunc(record, same(u)) {
			u.Recorded = now.UTC()
			record = append(record, u)
		}
	}
	slices.SortFunc(record, func(a, b Unrefreshed) int { return strings.Compare(a.Node, b.Node) })
	if slices.EqualFunc(record, c.PendingRevocations, func(a, b Unrefreshed) bool {
		return same(a)(b) && a.Listed == b.Listed && a.Recorded.Equal(b.Recorded)
	}) {
		return false
	}
	c.PendingRevocations = record
	return true
}

// UnrefreshedOf are the nodes of the cluster whose revocations are pending, in name order.
func (s Secrets) UnrefreshedOf(cluster string) []string {
	var names []string
	for _, u := range s.PendingOf(cluster) {
		names = append(names, u.Node)
	}
	return names
}
