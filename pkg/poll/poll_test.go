package poll

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

func TestUntilPasses(t *testing.T) {
	n := 0
	err := Until(context.Background(), "it", time.Second, time.Millisecond, func(context.Context) error {
		if n++; n < 3 {
			return errors.New("not yet")
		}
		return nil
	})
	if err != nil || n != 3 {
		t.Errorf("err = %v after %d checks, want success after 3", err, n)
	}
}

// Once the time is up the error is the last check's, naming what was waited for.
func TestUntilTimesOut(t *testing.T) {
	n := 0
	err := Until(context.Background(), "the disk", 30*time.Millisecond, 10*time.Millisecond, func(context.Context) error {
		n++
		return errors.New("busy")
	})
	if err == nil || err.Error() != "waiting for the disk: busy" || n < 2 {
		t.Errorf("err = %v after %d checks", err, n)
	}
}

// A timeout of 0 or less, a time already past, checks once; without what the error is the check's.
func TestUntilPastChecksOnce(t *testing.T) {
	for _, timeout := range []time.Duration{0, -time.Second} {
		n := 0
		busy := errors.New("busy")
		err := Until(context.Background(), "", timeout, time.Hour, func(context.Context) error {
			n++
			return busy
		})
		if err != busy || n != 1 {
			t.Errorf("timeout %v: err = %v after %d checks, want the check's error after one", timeout, err, n)
		}
	}
}

// A context that ends before the timeout ends the wait, keeping the last check's error and the
// cause.
func TestUntilContextEndsFirst(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := Until(ctx, "the disk", time.Hour, 10*time.Millisecond, func(context.Context) error { return errors.New("busy") })
	if !errors.Is(err, context.DeadlineExceeded) || err.Error() != "waiting for the disk: busy: context deadline exceeded" {
		t.Errorf("err = %v", err)
	}
}

// A check that blocks in a call gets a context that ends at the timeout, so the wait does not
// overrun it.
func TestUntilBoundsABlockedCheck(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		start := time.Now()
		err := Until(context.Background(), "the node", time.Minute, time.Second, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Minute {
			t.Errorf("err = %v after %v, want the deadline after a minute", err, time.Since(start))
		}
	})
}

// A check the timeout cut short leaves the error of the check before it.
func TestUntilKeepsTheErrorBeforeACutCheck(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		n := 0
		err := Until(context.Background(), "", time.Minute, time.Second, func(ctx context.Context) error {
			if n++; n == 1 {
				return errors.New("busy")
			}
			<-ctx.Done()
			return ctx.Err()
		})
		if err == nil || err.Error() != "busy" {
			t.Errorf("err = %v, want the first check's", err)
		}
	})
}

// A permanent error ends the wait at once with the error it wraps.
func TestUntilPermanent(t *testing.T) {
	n := 0
	refused := errors.New("refused")
	err := Until(context.Background(), "it", time.Hour, time.Millisecond, func(context.Context) error {
		n++
		return Permanent{Err: refused}
	})
	if err != refused || n != 1 {
		t.Errorf("err = %v after %d checks, want the wrapped error after one", err, n)
	}
}

func TestUntilDonePasses(t *testing.T) {
	n := 0
	err := UntilDone(context.Background(), "it", time.Millisecond, func(context.Context) error {
		if n++; n < 3 {
			return errors.New("not yet")
		}
		return nil
	})
	if err != nil || n != 3 {
		t.Errorf("err = %v after %d checks, want success after 3", err, n)
	}
}

// UntilDone checks until ctx ends, keeping the last check's error and the cause.
func TestUntilDoneContextEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	n := 0
	err := UntilDone(ctx, "etcd to stop", 10*time.Millisecond, func(context.Context) error {
		n++
		return errors.New("it listens")
	})
	if !errors.Is(err, context.DeadlineExceeded) || err.Error() != "waiting for etcd to stop: it listens: context deadline exceeded" || n < 2 {
		t.Errorf("err = %v after %d checks", err, n)
	}
}

// A check whose error carries the context's end already is not followed by it again.
func TestUntilDoneContextEndsInTheCheck(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := UntilDone(ctx, "", time.Hour, func(context.Context) error { return ctx.Err() })
	if err != context.Canceled {
		t.Errorf("err = %v, want the check's", err)
	}
}

// A permanent error ends UntilDone at once with the error it wraps.
func TestUntilDonePermanent(t *testing.T) {
	refused := errors.New("refused")
	err := UntilDone(context.Background(), "it", time.Hour, func(context.Context) error { return Permanent{Err: refused} })
	if err != refused {
		t.Errorf("err = %v, want the wrapped error", err)
	}
}

// A sustained condition counts once it held for the window, and a reset starts the window again.
func TestSustained(t *testing.T) {
	if s := (&Sustained{}); !s.Holds() {
		t.Error("a condition without a window does not count at once")
	}
	s := &Sustained{Window: 20 * time.Millisecond}
	if s.Holds() {
		t.Error("the condition counts at its first look")
	}
	time.Sleep(30 * time.Millisecond)
	if !s.Holds() {
		t.Error("the condition does not count after the window")
	}
	s.Reset()
	if s.Holds() {
		t.Error("the condition counts at once after a reset")
	}
}

// A check that asks for its next look later is looked at again after its delay, not the interval;
// a delay past the deadline ends the wait there with the check's error.
func TestLater(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		start := time.Now()
		var looks []time.Duration
		err := Until(t.Context(), "", time.Minute, time.Second, func(context.Context) error {
			looks = append(looks, time.Since(start))
			if len(looks) == 1 {
				return Later{After: 7 * time.Second, Err: errors.New("x")}
			}
			return nil
		})
		if err != nil || len(looks) != 2 || looks[1] != 7*time.Second {
			t.Errorf("err = %v, looks at %v; want the second look after 7s", err, looks)
		}

		start = time.Now()
		checks := 0
		err = Until(t.Context(), "", 5*time.Second, time.Second, func(context.Context) error {
			checks++
			if checks > 1 {
				return nil
			}
			return Later{After: time.Hour, Err: errors.New("x")}
		})
		if err == nil || err.Error() != "x" || time.Since(start) != 5*time.Second || checks != 1 {
			t.Errorf("err = %v after %v and %d checks, want x at the deadline of 5s after one", err, time.Since(start), checks)
		}
	})
}
