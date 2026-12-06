package atomicfile

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// ErrLocked means another process holds the lock.
var ErrLocked = errors.New("another process holds the lock")

// Lock opens or creates, with perm, the file at path, not following a symbolic link, and locks it
// exclusively until it is closed, so a crash leaves no lock behind. With wait unset it fails with
// ErrLocked while another process holds the lock.
func Lock(path string, perm fs.FileMode, wait bool) (*os.File, error) {
	f, err := openLock(path, perm)
	if err != nil {
		return nil, err
	}
	if err := Flock(f, wait); err != nil {
		f.Close()
		return nil, flockError(path, err)
	}
	return f, nil
}

// LockContext locks the file at path as Lock does with wait set, but gives up with ctx's error
// once ctx ends first. A flock wait cannot be cut short, so a wait that gave up leaves a goroutine
// blocked on the lock, which releases it once it gets it; the file is opened before LockContext
// returns, so that goroutine changes nothing on disk.
func LockContext(ctx context.Context, path string, perm fs.FileMode) (*os.File, error) {
	f, err := openLock(path, perm)
	if err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- Flock(f, true) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		go func() {
			<-done
			f.Close()
		}()
		return nil, ctx.Err()
	}
	if err != nil {
		f.Close()
		return nil, flockError(path, err)
	}
	// The holder may have left as ctx ended, readying both cases: an ended wait takes no lock.
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func openLock(path string, perm fs.FileMode) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, perm)
}

func flockError(path string, err error) error {
	if err == ErrLocked {
		return err
	}
	return &fs.PathError{Op: "flock", Path: path, Err: err}
}

// Flock takes an exclusive lock on the open file f; with wait unset it fails with ErrLocked.
func Flock(f *os.File, wait bool) error {
	how := unix.LOCK_EX
	if !wait {
		how |= unix.LOCK_NB
	}
	err := unix.Flock(int(f.Fd()), how)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrLocked
	}
	return err
}
