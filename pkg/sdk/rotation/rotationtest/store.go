package rotationtest

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
)

// Store is an in-memory rotation.Store, for tests that run a Driver.Step without a real secrets
// file. Load and Save copy the secrets they hand out and take in, as a real Store's do, and the
// version is a count of the saves, as a string. Conflict and Fail let a test make the next Save
// fail without changing what a real store would do meanwhile. A test sets them between Steps.
type Store struct {
	mu          sync.Mutex
	secrets     clustersecrets.Secrets
	version     int
	transitions []rotation.Transition

	// Conflict makes the next Save fail with ErrConflict, as a concurrent save would have,
	// without saving or moving the version on; it is cleared once that Save returns.
	Conflict bool
	// Fail, when set, makes the next Save fail with it without saving, as a store that did not
	// answer; it is cleared once that Save returns.
	Fail error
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

// Save stores a copy of secrets and moves the version on, unless Conflict or Fail refuses it, or
// version is not the one Load last returned.
func (s *Store) Save(_ context.Context, secrets clustersecrets.Secrets, version string, t rotation.Transition) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Fail; err != nil {
		s.Fail = nil
		return err
	}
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
	s.transitions = append(s.transitions, t)
	return nil
}

// Secrets is a copy of what the store holds now.
func (s *Store) Secrets() clustersecrets.Secrets {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, _ := s.secrets.Clone()
	return c
}

// Transitions are the transitions of the saves stored, in order.
func (s *Store) Transitions() []rotation.Transition {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.transitions)
}

// FileStore is a rotation.Store over a plaintext secrets file on disk, as chalkctl's: each Save
// locks the file, reads it again and writes the run's part into it, the cluster's entry or the OS
// CA's for "". Before each write it waits on Gate, when set, so a test can interleave two runs'
// saves, and it sends each save's transition on Saved, when set, once it is written.
type FileStore struct {
	Path    string
	Cluster string
	Gate    chan struct{}
	Saved   chan rotation.Transition

	mu sync.Mutex
	// read is the store version of the copy last loaded.
	read uint64
}

var _ rotation.Store = (*FileStore)(nil)

// Load reads the file under its lock; the version is the digest of the run's part.
func (f *FileStore) Load(context.Context) (clustersecrets.Secrets, string, error) {
	s, err := clustersecrets.ReadLocked(clustersecrets.Wait{}, f.Path, clustersecrets.JSONCodec{})
	if err != nil {
		return clustersecrets.Secrets{}, "", err
	}
	f.mu.Lock()
	f.read = s.StoreVersion
	f.mu.Unlock()
	return s, clustersecrets.Part(s, f.Cluster), nil
}

// Save writes the run's part of s into the file as it is now, moving its store version on, once
// Gate lets it.
func (f *FileStore) Save(ctx context.Context, s clustersecrets.Secrets, version string, t rotation.Transition) error {
	if f.Gate != nil {
		select {
		case <-f.Gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	read := f.read
	f.mu.Unlock()
	err := clustersecrets.Update(clustersecrets.Wait{Ctx: ctx}, f.Path, clustersecrets.JSONCodec{}, func(fresh *clustersecrets.Secrets) error {
		merged, err := clustersecrets.Merge(*fresh, s, f.Cluster, version, read)
		if err != nil {
			return errors.Join(err, rotation.ErrConflict)
		}
		merged.StoreVersion = fresh.StoreVersion + 1
		*fresh = merged
		return nil
	})
	if err == nil && f.Saved != nil {
		f.Saved <- t
	}
	return err
}
