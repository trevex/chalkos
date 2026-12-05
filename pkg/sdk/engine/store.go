package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/trevex/chalkos/pkg/atomicfile"
)

// Store keeps a cluster's run record with a version that moves on with every save, as
// rotation.Store does for secrets, and appends to the run's trail.
type Store interface {
	// Load returns the record and its version; nil and "" without one.
	Load(ctx context.Context) (rec *Record, version string, err error)
	// Save stores rec unless the stored version moved on from version, and returns the new
	// version; an error that wraps ErrConflict when it moved on.
	Save(ctx context.Context, rec *Record, version string) (string, error)
	// Trail appends e to the run's trail.
	Trail(ctx context.Context, e TrailEntry) error
}

// ErrConflict is Save's error when the record changed since it was loaded.
var ErrConflict = errors.New("the run record changed since it was loaded")

// TrailEntry is a line of a run's trail.
type TrailEntry struct {
	Time time.Time `json:"time"`
	Node string    `json:"node,omitempty"`
	Step string    `json:"step,omitempty"`
	Line string    `json:"line"`
}

// LockedError is OpenFileStore's error while another process holds the cluster's run lock.
type LockedError struct {
	// Path is the lock file, and Holder what its holder wrote in it, as "chalkctl upgrade
	// lab-20261202-43 (pid 41377)".
	Path, Holder string
}

func (e *LockedError) Error() string {
	return fmt.Sprintf("another command holds %s: %s; wait for it to end", e.Path, e.Holder)
}

// FileStore is a Store in a directory of run files: <cluster>.json, the record, and
// <cluster>.trail.jsonl, its trail. It holds <cluster>.lock from OpenFileStore until Close, so two
// commands on one cluster from one machine refuse each other, and writes the record with
// atomicfile.
type FileStore struct {
	dir, cluster string
	lock         *os.File
}

// OpenFileStore opens the run files of cluster in dir, which it creates, and takes the cluster's
// run lock, writing holder in the lock file for a command that finds it held: a *LockedError then.
func OpenFileStore(dir, cluster, holder string) (*FileStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("the run directory: %w", err)
	}
	path := filepath.Join(dir, cluster+".lock")
	lock, err := atomicfile.Lock(path, 0o600, false)
	if errors.Is(err, atomicfile.ErrLocked) {
		data, _ := os.ReadFile(path)
		return nil, &LockedError{Path: path, Holder: strings.TrimSpace(string(data))}
	}
	if err != nil {
		return nil, fmt.Errorf("the run lock: %w", err)
	}
	s := &FileStore{dir: dir, cluster: cluster, lock: lock}
	if err := s.SetHolder(holder); err != nil {
		lock.Close()
		return nil, err
	}
	return s, nil
}

// OpenFileStoreWait opens cluster's run store as OpenFileStore does, but waits for a lock another
// command holds instead of failing: waiting is called once, with what the lock file says of its
// holder, when it has to wait. It returns ctx's error once ctx ends first.
func OpenFileStoreWait(ctx context.Context, dir, cluster, holder string, waiting func(holder string)) (*FileStore, error) {
	s, err := OpenFileStore(dir, cluster, holder)
	locked, ok := errors.AsType[*LockedError](err)
	if !ok {
		return s, err
	}
	if waiting != nil {
		waiting(locked.Holder)
	}
	type opened struct {
		lock *os.File
		err  error
	}
	done := make(chan opened, 1)
	go func() {
		lock, err := atomicfile.Lock(filepath.Join(dir, cluster+".lock"), 0o600, true)
		done <- opened{lock, err}
	}()
	var o opened
	select {
	case o = <-done:
	case <-ctx.Done():
		// The lock the goroutine takes once the holder leaves is released at once.
		go func() {
			if o := <-done; o.err == nil {
				o.lock.Close()
			}
		}()
		return nil, ctx.Err()
	}
	if o.err != nil {
		return nil, fmt.Errorf("the run lock: %w", o.err)
	}
	// The holder may have left as ctx ended, readying both cases: an ended wait takes no lock.
	if err := ctx.Err(); err != nil {
		o.lock.Close()
		return nil, err
	}
	s = &FileStore{dir: dir, cluster: cluster, lock: o.lock}
	if err := s.SetHolder(holder); err != nil {
		o.lock.Close()
		return nil, err
	}
	return s, nil
}

// SetHolder replaces what the lock file says of its holder, as once the run's ID is known. It
// writes over the old text and then cuts what is left of it, so a command that finds the lock
// held never reads the file empty.
func (s *FileStore) SetHolder(holder string) error {
	data := []byte(holder + "\n")
	if _, err := s.lock.WriteAt(data, 0); err != nil {
		return err
	}
	if err := s.lock.Truncate(int64(len(data))); err != nil {
		return err
	}
	return s.lock.Sync()
}

// Close releases the run lock. The lock file stays, unlocked.
func (s *FileStore) Close() error { return s.lock.Close() }

// Dir is the directory of the run files.
func (s *FileStore) Dir() string { return s.dir }

func (s *FileStore) recordPath() string { return filepath.Join(s.dir, s.cluster+".json") }
func (s *FileStore) trailPath() string  { return filepath.Join(s.dir, s.cluster+".trail.jsonl") }

// version is the version of a record's content, a hash of it.
func version(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// readRecordFile reads the record at path and its version; nil and "" without one.
func readRecordFile(path string) (*Record, string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, "", fmt.Errorf("the run record %s: %w", path, err)
	}
	return &rec, version(data), nil
}

// Load reads the record.
func (s *FileStore) Load(context.Context) (*Record, string, error) {
	return readRecordFile(s.recordPath())
}

// Save replaces the record whole, synced, unless it moved on from version. A record of another run
// than the one it replaces drops the old run's trail, so the trail is the record's run's.
func (s *FileStore) Save(_ context.Context, rec *Record, v string) (string, error) {
	old, current, err := readRecordFile(s.recordPath())
	if err != nil {
		return "", err
	}
	if current != v {
		return "", ErrConflict
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	if err := atomicfile.WriteFile(s.recordPath(), data, 0o600); err != nil {
		return "", fmt.Errorf("the run record: %w", err)
	}
	if old != nil && rec.ID != "" && old.ID != rec.ID {
		if err := os.Remove(s.trailPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("the previous run's trail: %w", err)
		}
	}
	return version(data), nil
}

// Trail appends e to the trail file, synced.
func (s *FileStore) Trail(_ context.Context, e TrailEntry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.trailPath(), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

// ReadRecord reads the record of cluster in dir without the run lock, for a command that only
// shows it; nil without one.
func ReadRecord(dir, cluster string) (*Record, error) {
	rec, _, err := readRecordFile(filepath.Join(dir, cluster+".json"))
	return rec, err
}

// ReadTrail reads the trail of cluster's run in dir, which a FileStore wrote; none without one.
func ReadTrail(dir, cluster string) ([]TrailEntry, error) {
	data, err := os.ReadFile(filepath.Join(dir, cluster+".trail.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []TrailEntry
	for line := range bytes.Lines(data) {
		var e TrailEntry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("the run's trail: %w", err)
		}
		all = append(all, e)
	}
	return all, nil
}

// MemoryStore is a Store in memory, for a run whose record nothing reads later, and for tests.
type MemoryStore struct {
	mu      sync.Mutex
	rec     []byte
	version int
	// Trails are the trail's entries, in order.
	Trails []TrailEntry
}

func (m *MemoryStore) Load(context.Context) (*Record, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rec == nil {
		return nil, "", nil
	}
	var rec Record
	if err := json.Unmarshal(m.rec, &rec); err != nil {
		return nil, "", err
	}
	return &rec, fmt.Sprint(m.version), nil
}

func (m *MemoryStore) Save(_ context.Context, rec *Record, version string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current := ""
	if m.rec != nil {
		current = fmt.Sprint(m.version)
	}
	if current != version {
		return "", ErrConflict
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	m.rec = data
	m.version++
	return fmt.Sprint(m.version), nil
}

func (m *MemoryStore) Trail(_ context.Context, e TrailEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Trails = append(m.Trails, e)
	return nil
}
