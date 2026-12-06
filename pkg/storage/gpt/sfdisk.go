package gpt

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// DefaultLockWait is how long Sfdisk waits for a disk's lock when LockWait is zero.
const DefaultLockWait = 30 * time.Second

// lockRetry is how often Sfdisk tries again to take a disk's lock another program holds.
const lockRetry = 250 * time.Millisecond

// Sfdisk runs sfdisk on one disk with the disk's BSD lock, as systemd-repart takes it and as udev
// waits for before it probes the disk. sfdisk takes the lock before it reads or writes anything.
// While another program holds it, sfdisk runs again for a bounded time instead of waiting
// unbounded: its callers hold locks of their own, such as chalkd's, that other requests wait for.
type Sfdisk struct {
	Run tool.Runner
	// Disk is the disk's device.
	Disk string
	// LockWait is how long a run waits for the disk's lock; DefaultLockWait when zero.
	LockWait time.Duration
}

// Exec runs sfdisk with the arguments, which name the disk where sfdisk expects it.
func (s Sfdisk) Exec(ctx context.Context, args ...string) ([]byte, error) {
	wait := s.LockWait
	if wait == 0 {
		wait = DefaultLockWait
	}
	var out []byte
	// The lock wait bounds the retries, not a run: sfdisk that writes the table is not killed.
	err := poll.Until(ctx, "", wait, lockRetry, func(context.Context) error {
		var err error
		out, err = tool.Run(ctx, s.Run, "sfdisk", append([]string{"--lock=nonblock"}, args...)...)
		if err != nil && !locked(err) {
			return poll.Permanent{Err: err}
		}
		return err
	})
	switch {
	case err == nil || !locked(err):
		return out, err
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	return nil, fmt.Errorf("another program kept %s locked for %v: %w", s.Disk, wait, err)
}

// locked tells whether sfdisk failed because another program holds the disk's lock.
func locked(err error) bool {
	return strings.Contains(err.Error(), "already locked")
}

// ReadTable reads the disk's GPT.
func (s Sfdisk) ReadTable(ctx context.Context) ([]Partition, error) {
	out, err := s.Exec(ctx, "--json", s.Disk)
	if err != nil {
		return nil, fmt.Errorf("read the partition table of %s: %w", s.Disk, err)
	}
	return ParseTable(s.Disk, out)
}
