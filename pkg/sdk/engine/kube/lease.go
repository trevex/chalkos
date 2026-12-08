package kube

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// DefaultLeaseDuration is a Lease's duration when it gives none.
const DefaultLeaseDuration = time.Minute

// LeaseName is the name of the Lease of the cluster's runs, in its Cluster's namespace.
func LeaseName(cluster string) string { return "chalkos-cluster-" + cluster }

// ErrLost is Check's error once the Lease lapsed or was released, and the cause of Keep's context
// once a renewal finds another holder or no Lease, or fails past the Lease's end.
var ErrLost = errors.New("the cluster's Lease is not held")

// HeldError is Acquire's error while another executor holds the Lease.
type HeldError struct {
	Lease, Holder string
	// Renewed is when the holder renewed it last; zero when Acquire lost a race for it.
	Renewed time.Time
}

func (e *HeldError) Error() string {
	if e.Renewed.IsZero() {
		return fmt.Sprintf("the Lease %s is held by %s", e.Lease, e.Holder)
	}
	return fmt.Sprintf("the Lease %s is held by %s, renewed at %s", e.Lease, e.Holder, e.Renewed.UTC().Format(time.RFC3339))
}

// Lease is an executor's hold of a cluster's Lease, an engine.Lease. The executor acquires it
// before a run, keeps it renewed while the run goes on and releases it after. Check judges by the
// wall clock, from the time the executor sent its last successful renewal, so an executor that
// was suspended finds its Lease lapsed when it wakes.
//
// Another executor takes the Lease over once the holder's RenewTime plus its duration lies behind
// its own clock, so executors need clocks in sync, as NTP keeps them: one whose clock runs ahead
// takes a held Lease early. The nodes' fences keep the nodes safe all the same, since a node
// refuses the older executor's token once the newer one took its own.
type Lease struct {
	Client client.Client
	Key    client.ObjectKey
	// Holder names the executor, as the run's executor: controller/<pod> or chalkctl/<user>@<host>.
	// The Lease's holder identity adds the process ID and a random suffix, so two processes of
	// one name do not both hold it.
	Holder string
	// Duration is how long the Lease holds after a renewal; DefaultLeaseDuration when zero. The
	// Lease keeps it in whole seconds, rounded up.
	Duration time.Duration

	identityOnce sync.Once
	identity     string

	mu      sync.Mutex
	expires time.Time
	// epoch moves on with each acquisition and release: a renewal that began before one of them
	// leaves expires alone.
	epoch uint64
}

var _ engine.Lease = (*Lease)(nil)

// seconds is the Lease's duration in whole seconds, rounded up.
func (l *Lease) seconds() time.Duration {
	return (cmp.Or(l.Duration, DefaultLeaseDuration) + time.Second - 1).Truncate(time.Second)
}

// holderIdentity is Holder with this Lease's process ID and random suffix, as the Lease names it.
func (l *Lease) holderIdentity() string {
	l.identityOnce.Do(func() { l.identity = fmt.Sprintf("%s#%d-%s", l.Holder, os.Getpid(), rand.Text()[:8]) })
	return l.identity
}

// now is the wall clock, without the monotonic reading.
func now() time.Time { return time.Now().Round(0) }

// Acquire takes the Lease: it creates it, renews it when this Lease holds it already, or takes it
// over when nobody holds it or its holder let it lapse. While another executor holds it, or wins
// a race for it, the error is a *HeldError.
func (l *Lease) Acquire(ctx context.Context) error {
	at, id := now(), l.holderIdentity()
	var lease coordinationv1.Lease
	switch err := l.Client.Get(ctx, l.Key, &lease); {
	case apierrors.IsNotFound(err):
		lease = coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: l.Key.Name, Namespace: l.Key.Namespace}}
		l.hold(&lease, at, true)
		if err := l.Client.Create(ctx, &lease); apierrors.IsAlreadyExists(err) {
			return &HeldError{Lease: l.Key.Name, Holder: "another executor"}
		} else if err != nil {
			return fmt.Errorf("create the Lease %s: %w", l.Key, err)
		}
	case err != nil:
		return fmt.Errorf("read the Lease %s: %w", l.Key, err)
	default:
		holder := value(lease.Spec.HolderIdentity)
		if holder != "" && holder != id && !lapsed(&lease, at) {
			return &HeldError{Lease: l.Key.Name, Holder: holder, Renewed: renewed(&lease)}
		}
		l.hold(&lease, at, holder != id)
		if err := l.Client.Update(ctx, &lease); apierrors.IsConflict(err) {
			return &HeldError{Lease: l.Key.Name, Holder: "another executor"}
		} else if err != nil {
			return fmt.Errorf("take the Lease %s: %w", l.Key, err)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch++
	l.expires = at.Add(l.seconds())
	return nil
}

// Renew renews the Lease this Lease holds. A Lease another executor holds now, or that is gone,
// fails with ErrLost. A renewal that ends after a Release leaves the Lease released.
func (l *Lease) Renew(ctx context.Context) error {
	at, epoch := now(), l.currentEpoch()
	var lease coordinationv1.Lease
	if err := l.Client.Get(ctx, l.Key, &lease); apierrors.IsNotFound(err) {
		l.extend(epoch, time.Time{})
		return fmt.Errorf("%w: the Lease %s is gone", ErrLost, l.Key)
	} else if err != nil {
		return fmt.Errorf("read the Lease %s: %w", l.Key, err)
	}
	if holder := value(lease.Spec.HolderIdentity); holder != l.holderIdentity() {
		l.extend(epoch, time.Time{})
		return fmt.Errorf("%w: %s holds the Lease %s", ErrLost, cmp.Or(holder, "nobody"), l.Key.Name)
	}
	l.hold(&lease, at, false)
	if err := l.Client.Update(ctx, &lease); err != nil {
		return fmt.Errorf("renew the Lease %s: %w", l.Key, err)
	}
	l.extend(epoch, at.Add(l.seconds()))
	return nil
}

// Release frees the Lease this Lease holds, so the next executor takes it without waiting for it
// to lapse. It writes even after ctx ended, for up to a third of the Lease's duration.
func (l *Lease) Release(ctx context.Context) error {
	l.mu.Lock()
	l.epoch++
	l.expires = time.Time{}
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.seconds()/3)
	defer cancel()
	var lease coordinationv1.Lease
	if err := l.Client.Get(ctx, l.Key, &lease); err != nil {
		return client.IgnoreNotFound(err)
	}
	if value(lease.Spec.HolderIdentity) != l.holderIdentity() {
		return nil
	}
	lease.Spec.HolderIdentity = nil
	return l.Client.Update(ctx, &lease)
}

// Check fails with ErrLost once the Lease lapsed at now, by the wall clock.
func (l *Lease) Check(at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if at.Round(0).Before(l.expires) {
		return nil
	}
	if l.expires.IsZero() {
		return fmt.Errorf("%w: %s holds no Lease %s", ErrLost, l.Holder, l.Key.Name)
	}
	return fmt.Errorf("%w: the Lease %s lapsed at %s", ErrLost, l.Key.Name, l.expires.UTC().Format(time.RFC3339))
}

// Keep renews the Lease every third of its duration until the returned stop is called or ctx
// ends; each renewal may take a third of the duration. The returned context ends with a cause
// that wraps ErrLost once a renewal finds another holder or no Lease, or fails after the Lease
// lapsed. stop waits for the renewals to end.
func (l *Lease) Keep(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(l.seconds() / 3)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			switch err := l.renewWithin(ctx, l.seconds()/3); {
			case errors.Is(err, ErrLost):
				cancel(err)
				return
			case err != nil && l.Check(now()) != nil:
				cancel(fmt.Errorf("%w: %w", ErrLost, err))
				return
			}
		}
	}()
	return ctx, func() { cancel(nil); <-done }
}

func (l *Lease) renewWithin(ctx context.Context, d time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return l.Renew(ctx)
}

// hold writes the holder identity, the duration and the renewal at at into lease; take marks an
// acquisition.
func (l *Lease) hold(lease *coordinationv1.Lease, at time.Time, take bool) {
	t := metav1.NewMicroTime(at)
	lease.Spec.HolderIdentity = new(l.holderIdentity())
	lease.Spec.LeaseDurationSeconds = new(int32(l.seconds() / time.Second))
	lease.Spec.RenewTime = &t
	if take {
		lease.Spec.AcquireTime = &t
		// A Lease that existed changes hands; a new one has had no holder before.
		if lease.ResourceVersion != "" {
			lease.Spec.LeaseTransitions = new(value(lease.Spec.LeaseTransitions) + 1)
		}
	}
}

func (l *Lease) currentEpoch() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.epoch
}

// extend sets the Lease's end to t unless it was acquired or released since epoch.
func (l *Lease) extend(epoch uint64, t time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.epoch == epoch {
		l.expires = t
	}
}

// renewed is when the Lease was renewed last; zero without a renewal.
func renewed(lease *coordinationv1.Lease) time.Time {
	if lease.Spec.RenewTime == nil {
		return time.Time{}
	}
	return lease.Spec.RenewTime.Time
}

// lapsed reports whether the Lease's holder let it lapse by at.
func lapsed(lease *coordinationv1.Lease, at time.Time) bool {
	d := time.Duration(value(lease.Spec.LeaseDurationSeconds)) * time.Second
	return !renewed(lease).Add(d).After(at)
}

// value is what p points to; the zero value for nil.
func value[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
