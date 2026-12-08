package clustersecrets

import (
	"fmt"
	"time"
)

// Initialized is a cluster's bootstrap: the ID its flavor's bootstrap gave the cluster, such as
// an etcd cluster ID, and when it was recorded. chalkctl never bootstraps a cluster again once
// the secrets file records it.
type Initialized struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

// SetInitialized records the cluster's bootstrap with the ID at now. The same ID again changes
// nothing; another ID is refused, as a cluster re-created behind the secrets file's back.
func (s *Secrets) SetInitialized(id string, now time.Time) error {
	if id == "" {
		return fmt.Errorf("cluster %s: the bootstrap gave no cluster ID", s.Cluster)
	}
	switch i := s.Initialized; {
	case i != nil && i.ID == id:
		return nil
	case i != nil:
		return fmt.Errorf("cluster %s is recorded as initialized at %s with the ID %s, not %s; chalkctl never bootstraps an initialized cluster again",
			s.Cluster, i.At.UTC().Format(time.RFC3339), i.ID, id)
	}
	s.Initialized = &Initialized{ID: id, At: now.UTC()}
	return nil
}
