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

// InitializedOf is the cluster's bootstrap the secrets record; nil before it, and for a cluster
// they do not hold.
func (s Secrets) InitializedOf(cluster string) *Initialized {
	c, ok := s.Clusters[cluster]
	if !ok || c == nil || c.Initialized == nil {
		return nil
	}
	i := *c.Initialized
	return &i
}

// SetInitialized records the cluster's bootstrap with the ID at now. The same ID again changes
// nothing; another ID is refused, as a cluster re-created behind the secrets file's back.
func (s *Secrets) SetInitialized(cluster, id string, now time.Time) error {
	if _, err := s.ClusterOf(cluster); err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("cluster %s: the bootstrap gave no cluster ID", cluster)
	}
	switch i := s.InitializedOf(cluster); {
	case i != nil && i.ID == id:
		return nil
	case i != nil:
		return fmt.Errorf("cluster %s is recorded as initialized at %s with the ID %s, not %s; chalkctl never bootstraps an initialized cluster again",
			cluster, i.At.UTC().Format(time.RFC3339), i.ID, id)
	}
	s.own()
	s.Clusters[cluster].Initialized = &Initialized{ID: id, At: now.UTC()}
	return nil
}
