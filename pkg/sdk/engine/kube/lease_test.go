package kube_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine/kube"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

var _ engine.Lease = (*kube.Lease)(nil)

var leaseKey = client.ObjectKey{Namespace: "fleet", Name: kube.LeaseName("lab")}

func leaseClient(t *testing.T, funcs *interceptor.Funcs, objs ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	if err := coordinationv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	b := fake.NewClientBuilder().WithScheme(s).WithObjects(objs...)
	if funcs != nil {
		b = b.WithInterceptorFuncs(*funcs)
	}
	return b.Build()
}

// held is the Lease held by holder, renewed at renewed for a minute.
func held(holder string, renewed time.Time) *coordinationv1.Lease {
	return &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: leaseKey.Name, Namespace: leaseKey.Namespace},
		Spec: coordinationv1.LeaseSpec{HolderIdentity: new(holder), LeaseDurationSeconds: new(int32(60)),
			RenewTime: new(metav1.NewMicroTime(renewed)), AcquireTime: new(metav1.NewMicroTime(renewed))},
	}
}

func readLease(t *testing.T, c client.Client) *coordinationv1.Lease {
	t.Helper()
	var l coordinationv1.Lease
	if err := c.Get(context.Background(), leaseKey, &l); err != nil {
		t.Fatal(err)
	}
	return &l
}

// heldBy reports whether the Lease's holder identity is that of a Lease whose Holder is name.
func heldBy(l *coordinationv1.Lease, name string) bool {
	return l.Spec.HolderIdentity != nil && strings.HasPrefix(*l.Spec.HolderIdentity, name+"#")
}

func isHeld(err error) bool {
	_, ok := errors.AsType[*kube.HeldError](err)
	return ok
}

func TestLeaseName(t *testing.T) {
	if got := kube.LeaseName("prod"); got != "chalkos-cluster-prod" {
		t.Errorf("LeaseName = %q", got)
	}
}

// Acquire creates the Lease, refuses one another executor holds, and takes over one that lapsed;
// Release frees it for the next executor.
func TestAcquireAndRelease(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := leaseClient(t, nil)
		l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0", Duration: time.Minute}
		if err := l.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := readLease(t, c); !heldBy(got, "controller/c-0") || *got.Spec.LeaseDurationSeconds != 60 {
			t.Errorf("lease spec = %+v", got.Spec)
		}
		if err := l.Check(time.Now()); err != nil {
			t.Errorf("Check right after Acquire: %v", err)
		}
		other := &kube.Lease{Client: c, Key: leaseKey, Holder: "chalkctl/alice@x1", Duration: time.Minute}
		err := other.Acquire(t.Context())
		if h, ok := errors.AsType[*kube.HeldError](err); !ok || !strings.HasPrefix(h.Holder, "controller/c-0#") {
			t.Fatalf("Acquire of a held Lease = %v", err)
		}
		if err := l.Release(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := l.Check(time.Now()); !errors.Is(err, kube.ErrLost) {
			t.Errorf("Check after Release = %v", err)
		}
		if err := other.Acquire(t.Context()); err != nil {
			t.Fatalf("Acquire of a released Lease: %v", err)
		}
		if got := readLease(t, c); *got.Spec.LeaseTransitions != 1 {
			t.Errorf("transitions = %d", *got.Spec.LeaseTransitions)
		}
	})
}

func TestAcquireTakesOverALapsedLease(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := leaseClient(t, nil, held("chalkctl/alice@x1", time.Now().Add(-2*time.Minute)))
		l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0", Duration: time.Minute}
		if err := l.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := readLease(t, c); !heldBy(got, "controller/c-0") {
			t.Errorf("holder = %s", *got.Spec.HolderIdentity)
		}
	})
}

// Keep renews the Lease every third of its duration; a renewal that fails past the Lease's end
// ends Keep's context with ErrLost, and Check fails from the end on, by the wall clock.
func TestKeepRenewsUntilARenewalFails(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		var failing atomic.Bool
		c := leaseClient(t, &interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if failing.Load() {
					return errors.New("the API server does not answer")
				}
				return c.Update(ctx, obj, opts...)
			},
		})
		l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0", Duration: time.Minute}
		if err := l.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, stop := l.Keep(t.Context())
		defer stop()
		time.Sleep(5 * time.Minute)
		if err := l.Check(time.Now()); err != nil || ctx.Err() != nil {
			t.Fatalf("after 5m of renewals: Check %v, ctx %v", err, context.Cause(ctx))
		}
		// Renewed at the last tick: the tick at 5m and the end of the sleep come at the same
		// instant, in either order, so it was 0s or 20s ago. RenewTime keeps microseconds, and the
		// bubble's clock starts at the real time, so the clock is truncated as RenewTime is.
		renewed := readLease(t, c).Spec.RenewTime.Time
		if ago := time.Now().Truncate(time.Microsecond).Sub(renewed); ago != 0 && ago != 20*time.Second {
			t.Errorf("renewed %v ago", ago)
		}
		failing.Store(true)
		time.Sleep(2 * time.Minute)
		if !errors.Is(context.Cause(ctx), kube.ErrLost) || !errors.Is(l.Check(time.Now()), kube.ErrLost) {
			t.Errorf("after failed renewals: ctx %v, Check %v", context.Cause(ctx), l.Check(time.Now()))
		}
	})
}

// A Lease another executor took over ends Keep at the next renewal.
func TestKeepEndsWhenAnotherExecutorHoldsTheLease(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := leaseClient(t, nil)
		l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0", Duration: time.Minute}
		if err := l.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, stop := l.Keep(t.Context())
		defer stop()
		taken := readLease(t, c)
		taken.Spec.HolderIdentity = new("chalkctl/alice@x1")
		if err := c.Update(t.Context(), taken); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
		if !errors.Is(context.Cause(ctx), kube.ErrLost) {
			t.Errorf("ctx cause = %v", context.Cause(ctx))
		}
	})
}

// Renew fails with ErrLost once another executor holds the Lease, and Check fails from then on.
func TestRenewOfALeaseAnotherExecutorHolds(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := leaseClient(t, nil)
		l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0", Duration: time.Minute}
		if err := l.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		taken := readLease(t, c)
		taken.Spec.HolderIdentity = new("chalkctl/alice@x1")
		if err := c.Update(t.Context(), taken); err != nil {
			t.Fatal(err)
		}
		if err := l.Renew(t.Context()); !errors.Is(err, kube.ErrLost) {
			t.Errorf("Renew = %v, want ErrLost", err)
		}
		if err := l.Check(time.Now()); !errors.Is(err, kube.ErrLost) {
			t.Errorf("Check after a lost renewal = %v", err)
		}
		if err := l.Release(t.Context()); err != nil || *readLease(t, c).Spec.HolderIdentity != "chalkctl/alice@x1" {
			t.Errorf("Release of a Lease another executor holds: %v, holder %s", err, *readLease(t, c).Spec.HolderIdentity)
		}
	})
}

// An executor that loses the race to create or take the Lease gets a *HeldError.
func TestAcquireLosesARace(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		for name, funcs := range map[string]*interceptor.Funcs{
			"create": {Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if err := c.Create(ctx, held("chalkctl/alice@x1", time.Now())); err != nil {
					return err
				}
				return c.Create(ctx, obj, opts...)
			}},
			"take over": {Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				other := readLease(t, c)
				other.Spec.HolderIdentity = new("chalkctl/alice@x1")
				if err := c.Update(ctx, other); err != nil {
					return err
				}
				return c.Update(ctx, obj, opts...)
			}},
		} {
			var objs []client.Object
			if name == "take over" {
				objs = append(objs, held("chalkctl/bob@x2", time.Now().Add(-2*time.Minute)))
			}
			c := leaseClient(t, funcs, objs...)
			l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0"}
			if err := l.Acquire(t.Context()); !isHeld(err) {
				t.Errorf("%s: Acquire = %v, want a *HeldError", name, err)
			}
			if err := l.Check(time.Now()); !errors.Is(err, kube.ErrLost) {
				t.Errorf("%s: Check after a lost race = %v", name, err)
			}
		}
	})
}

// Two processes of one user on one host share a Holder, but not the Lease: the second is refused
// and cannot renew the first's.
func TestLeaseOfOneNameHasOneHolder(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := leaseClient(t, nil)
		first := &kube.Lease{Client: c, Key: leaseKey, Holder: "chalkctl/alice@x1"}
		second := &kube.Lease{Client: c, Key: leaseKey, Holder: "chalkctl/alice@x1"}
		if err := first.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := second.Acquire(t.Context()); !isHeld(err) {
			t.Errorf("Acquire of a Lease of the same name = %v, want a *HeldError", err)
		}
		if err := second.Renew(t.Context()); !errors.Is(err, kube.ErrLost) {
			t.Errorf("Renew of a Lease of the same name = %v, want ErrLost", err)
		}
		if err := first.Check(time.Now()); err != nil {
			t.Errorf("Check of the holder: %v", err)
		}
	})
}

// Renew of a Lease somebody deleted fails with ErrLost, and Check fails from then on.
func TestRenewOfADeletedLease(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := leaseClient(t, nil)
		l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0"}
		if err := l.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(t.Context(), readLease(t, c)); err != nil {
			t.Fatal(err)
		}
		if err := l.Renew(t.Context()); !errors.Is(err, kube.ErrLost) {
			t.Errorf("Renew = %v, want ErrLost", err)
		}
		if err := l.Check(time.Now()); !errors.Is(err, kube.ErrLost) {
			t.Errorf("Check after the Lease was deleted = %v", err)
		}
	})
}

// A duration of part of a second is rounded up to whole seconds, in the Lease and in Check.
func TestLeaseRoundsUpToWholeSeconds(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		c := leaseClient(t, nil)
		l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0", Duration: 1500 * time.Millisecond}
		if err := l.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := *readLease(t, c).Spec.LeaseDurationSeconds; got != 2 {
			t.Errorf("leaseDurationSeconds = %d, want 2", got)
		}
		at := time.Now()
		if err := l.Check(at.Add(2*time.Second - time.Millisecond)); err != nil {
			t.Errorf("Check before 2s: %v", err)
		}
		if err := l.Check(at.Add(2 * time.Second)); !errors.Is(err, kube.ErrLost) {
			t.Errorf("Check at 2s = %v", err)
		}
	})
}

// A renewal that ends after Release leaves the Lease released: Check fails.
func TestRenewThatEndsAfterRelease(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		var blocking atomic.Bool
		entered, resume := make(chan struct{}), make(chan struct{})
		c := leaseClient(t, &interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				err := c.Update(ctx, obj, opts...)
				if blocking.CompareAndSwap(true, false) {
					close(entered)
					<-resume
				}
				return err
			},
		})
		l := &kube.Lease{Client: c, Key: leaseKey, Holder: "controller/c-0"}
		if err := l.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		blocking.Store(true)
		renewed := make(chan error)
		go func() { renewed <- l.Renew(t.Context()) }()
		<-entered
		if err := l.Release(t.Context()); err != nil {
			t.Fatal(err)
		}
		close(resume)
		if err := <-renewed; err != nil {
			t.Fatalf("Renew: %v", err)
		}
		if err := l.Check(time.Now()); !errors.Is(err, kube.ErrLost) {
			t.Errorf("Check after a renewal that ended after Release = %v", err)
		}
	})
}
