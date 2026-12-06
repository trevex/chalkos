package atomicfile

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// TestLock refuses a second lock while the first is held, and takes it once that is released.
func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	f, err := Lock(path, 0o600, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path, 0o600, false); !errors.Is(err, ErrLocked) {
		t.Errorf("second Lock: err = %v, want ErrLocked", err)
	}
	f.Close()
	g, err := Lock(path, 0o600, true)
	if err != nil {
		t.Fatalf("Lock after release: %v", err)
	}
	g.Close()
}

// TestLockContext gives up once its context ends, and the lock it gets after giving up is
// released: a blocking Lock takes it once the holder leaves.
func TestLockContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	f, err := Lock(path, 0o600, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := LockContext(ctx, path, 0o600); !errors.Is(err, context.Canceled) {
		t.Errorf("LockContext after its context ended: err = %v, want context.Canceled", err)
	}
	f.Close()
	g, err := Lock(path, 0o600, true)
	if err != nil {
		t.Fatalf("Lock after release: %v", err)
	}
	g.Close()
}
