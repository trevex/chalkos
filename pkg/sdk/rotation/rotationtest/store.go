package rotationtest

import (
	"context"
	"strconv"
	"sync"
	"testing"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
)

// Store is an in-memory rotation.Store, for tests that run a Driver.Step without a real secrets
// file. Load and Save copy the secrets they hand out and take in, as a real Store's do, and the
// version is a count of the saves, as a string. Conflict lets a test make the next Save fail
// without changing what a real store would do meanwhile.
type Store struct {
	mu      sync.Mutex
	secrets clustersecrets.Secrets
	version int

	// Conflict makes the next Save fail with ErrConflict, as a concurrent save would have,
	// without saving or moving the version on; it is cleared once that Save returns.
	Conflict bool
}

var _ rotation.Store = (*Store)(nil)

// NewStore holds a copy of s at version 0.
func NewStore(t *testing.T, s clustersecrets.Secrets) *Store {
	t.Helper()
	c, err := s.Clone()
	if err != nil {
		t.Fatal(err)
	}
	return &Store{secrets: c}
}

// Load returns a copy of the stored secrets and their version.
func (s *Store) Load(context.Context) (clustersecrets.Secrets, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.secrets.Clone()
	return c, strconv.Itoa(s.version), err
}

// Save stores a copy of secrets and moves the version on, unless Conflict refuses it, or version
// is not the one Load last returned.
func (s *Store) Save(_ context.Context, secrets clustersecrets.Secrets, version string, _ rotation.Transition) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Conflict {
		s.Conflict = false
		return rotation.ErrConflict
	}
	if version != strconv.Itoa(s.version) {
		return rotation.ErrConflict
	}
	c, err := secrets.Clone()
	if err != nil {
		return err
	}
	s.secrets = c
	s.version++
	return nil
}

// Secrets is a copy of what the store holds now.
func (s *Store) Secrets() clustersecrets.Secrets {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, _ := s.secrets.Clone()
	return c
}
