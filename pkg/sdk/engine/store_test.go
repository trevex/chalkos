package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/testwait"
)

// A second store of one cluster is refused while the first is open and names its holder; it
// opens once the first closed.
func TestFileStoreLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runs")
	first, err := OpenFileStore(dir, "lab", "chalkctl upgrade (pid 41377)")
	if err != nil {
		t.Fatal(err)
	}
	if err := first.SetHolder("chalkctl upgrade lab-20261202-43 (pid 41377)"); err != nil {
		t.Fatal(err)
	}
	_, err = OpenFileStore(dir, "lab", "chalkctl config apply (pid 2)")
	var locked *LockedError
	if !errors.As(err, &locked) || err.Error() != "another command holds "+filepath.Join(dir, "lab.lock")+": chalkctl upgrade lab-20261202-43 (pid 41377); wait for it to end" {
		t.Errorf("second open: %v", err)
	}
	if other, err := OpenFileStore(dir, "prod", "x"); err != nil {
		t.Errorf("another cluster's store: %v", err)
	} else {
		other.Close()
	}
	first.Close()
	second, err := OpenFileStore(dir, "lab", "chalkctl config apply (pid 2)")
	if err != nil {
		t.Fatalf("after the first closed: %v", err)
	}
	second.Close()
}

// Save writes the record whole and moves the version on; a save with a stale version is refused
// with ErrConflict and changes nothing.
func TestFileStoreSave(t *testing.T) {
	ctx := context.Background()
	s, err := OpenFileStore(t.TempDir(), "lab", "test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rec, version, err := s.Load(ctx)
	if rec != nil || version != "" || err != nil {
		t.Fatalf("an empty store loads %v, %q, %v", rec, version, err)
	}
	first := &Record{APIVersion: APIVersion, Cluster: "lab", Fence: RecordFence{Cluster: "lab", Generation: 1}}
	v1, err := s.Save(ctx, first, "")
	if err != nil {
		t.Fatal(err)
	}
	second := *first
	second.Fence.Generation = 2
	v2, err := s.Save(ctx, &second, v1)
	if err != nil || v2 == v1 {
		t.Fatalf("second save: %q, %v", v2, err)
	}
	if _, err := s.Save(ctx, first, v1); !errors.Is(err, ErrConflict) {
		t.Errorf("a save with a stale version: %v", err)
	}
	got, version, err := s.Load(ctx)
	if err != nil || got.Fence.Generation != 2 || version != v2 {
		t.Errorf("load %+v, %q, %v", got, version, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(s.recordPath()))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("a temporary file is left: %s", e.Name())
		}
	}
	if read, err := ReadRecord(filepath.Dir(s.recordPath()), "lab"); err != nil || read.Fence.Generation != 2 {
		t.Errorf("ReadRecord: %+v, %v", read, err)
	}
}

// The trail appends one JSON object per line.
func TestFileStoreTrail(t *testing.T) {
	ctx := context.Background()
	s, err := OpenFileStore(t.TempDir(), "lab", "test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 12, 2, 10, 41, 7, 0, time.UTC)
	for _, line := range []string{"w1 reboot dispatched", "w1 runs c3e8d1, found healthy"} {
		if err := s.Trail(ctx, TrailEntry{Time: at, Node: "w1", Line: line}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(s.trailPath())
	want := `{"time":"2026-12-02T10:41:07Z","node":"w1","line":"w1 reboot dispatched"}` + "\n" +
		`{"time":"2026-12-02T10:41:07Z","node":"w1","line":"w1 runs c3e8d1, found healthy"}` + "\n"
	if err != nil || string(data) != want {
		t.Errorf("trail %q, %v", data, err)
	}
}

// A MemoryStore refuses a save with a stale version, as a FileStore does.
func TestMemoryStoreSave(t *testing.T) {
	ctx := context.Background()
	m := &MemoryStore{}
	v1, err := m.Save(ctx, &Record{APIVersion: APIVersion, Fence: RecordFence{Cluster: "lab", Generation: 1}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Save(ctx, &Record{}, ""); !errors.Is(err, ErrConflict) {
		t.Errorf("a save with a stale version: %v", err)
	}
	if rec, v, err := m.Load(ctx); err != nil || v != v1 || rec.Fence.Generation != 1 {
		t.Errorf("load %+v, %q, %v", rec, v, err)
	}
}

// ReadTrail reads the trail back; a record of another run drops it, one of the same run keeps it.
func TestFileStoreTrailOfTheRun(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := OpenFileStore(dir, "lab", "test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if trail, err := ReadTrail(dir, "lab"); err != nil || trail != nil {
		t.Errorf("without a trail: %v, %v", trail, err)
	}
	v, err := s.Save(ctx, &Record{ID: "lab-1"}, "")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 2, 10, 41, 7, 0, time.UTC)
	if err := s.Trail(ctx, TrailEntry{Time: at, Line: "w1 reboot dispatched"}); err != nil {
		t.Fatal(err)
	}
	if v, err = s.Save(ctx, &Record{ID: "lab-1", State: Stopped}, v); err != nil {
		t.Fatal(err)
	}
	if trail, err := ReadTrail(dir, "lab"); err != nil || len(trail) != 1 || trail[0].Line != "w1 reboot dispatched" || !trail[0].Time.Equal(at) {
		t.Errorf("the run's trail: %+v, %v", trail, err)
	}
	if _, err = s.Save(ctx, &Record{ID: "lab-2"}, v); err != nil {
		t.Fatal(err)
	}
	if trail, err := ReadTrail(dir, "lab"); err != nil || len(trail) != 0 {
		t.Errorf("the next run's trail: %+v, %v", trail, err)
	}
}

// hangingStore is a store whose trail does not answer until its caller gives up.
type hangingStore struct{ *MemoryStore }

func (hangingStore) Trail(ctx context.Context, _ TrailEntry) error {
	<-ctx.Done()
	return ctx.Err()
}

// A trail that hangs holds the run up for its bound alone: the run finishes, warns once and saves
// its record.
func TestTrailOfAStoreThatHangs(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, "")
		c, e, out := acmeLab(t, d, acmeNodes(2, "")...)
		var warnings lines
		e.Warn = warnings.say
		store := hangingStore{&MemoryStore{}}
		e.Store = store
		if _, err := runAll(t, e, acmeUpgrade(c, acmeImage(t, d))); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := warnings.String(); got != "the run's trail: context deadline exceeded" {
			t.Errorf("warnings %q", got)
		}
		if rec, _, _ := store.Load(t.Context()); rec == nil || rec.State != Succeeded {
			t.Errorf("record %+v", rec)
		}
	})
}

// OpenFileStoreWait waits for the run lock another store holds, naming the holder once, and opens
// once it is closed; it gives up when its context ends first.
func TestOpenFileStoreWait(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runs")
	first, err := OpenFileStore(dir, "lab", "chalkctl rotate lab/serviceAccountKey (pid 7)")
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan string, 1)
	closed := make(chan struct{})
	opened := make(chan error, 1)
	go func() {
		s, err := OpenFileStoreWait(context.Background(), dir, "lab", "chalkctl rotate os-ca (pid 8)", func(holder string) { waited <- holder })
		select {
		case <-closed:
		default:
			err = errors.New("opened while the first store held the lock")
		}
		if s != nil {
			s.Close()
		}
		opened <- err
	}()
	if holder := <-waited; holder != "chalkctl rotate lab/serviceAccountKey (pid 7)" {
		t.Errorf("waiting for %q", holder)
	}
	close(closed)
	first.Close()
	if err := <-opened; err != nil {
		t.Fatal(err)
	}

	held, err := OpenFileStore(dir, "lab", "chalkctl upgrade (pid 9)")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	ctx, cancel := context.WithCancel(context.Background())
	_, err = OpenFileStoreWait(ctx, dir, "lab", "chalkctl rotate os-ca (pid 10)", func(string) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("OpenFileStoreWait after its context ended = %v", err)
	}
}
