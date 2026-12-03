package engine

import "time"

// Lease is an executor's hold of a cluster, which a run checks before every side effect: a run
// whose lease lapsed sends nothing more.
type Lease interface {
	// Check fails once the lease lapsed at now, wall clock without the monotonic reading, so a
	// suspended machine finds its lease lapsed when it wakes.
	Check(now time.Time) error
}

// FileLease is the lease of a FileStore's run lock, which a process holds while it lives: it
// never lapses. The nodes' fences stop runs from other machines.
type FileLease struct{}

func (FileLease) Check(time.Time) error { return nil }
