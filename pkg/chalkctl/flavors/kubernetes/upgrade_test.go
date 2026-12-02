package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
)

// fakeUpgrading is a run whose ViaCoordinators fails with err and whose Flags are flags.
type fakeUpgrading struct {
	flavor.Upgrading
	err   error
	flags any
}

func (u fakeUpgrading) Flags(string) any { return u.flags }

func (u fakeUpgrading) ViaCoordinators(context.Context, string, func(error) bool, func(*client.Conn) error) error {
	return u.err
}

// viaControlPlanes names the control planes when the cluster has no coordinator, and passes any
// other error on as it is.
func TestViaControlPlanes(t *testing.T) {
	call := func(err error) error {
		return viaControlPlanes(context.Background(), fakeUpgrading{err: err}, "w1", sdkkubernetes.TryNextControlPlane, func(*client.Conn) error { return nil })
	}
	none := fmt.Errorf("drain w1: %w", flavor.ErrNoCoordinator)
	if err := call(none); err == nil || err.Error() != "the cluster has no control-plane node to ask; pass --inventory" {
		t.Errorf("without a coordinator: %v", err)
	}
	other := errors.New("connection refused")
	if err := call(other); err != other {
		t.Errorf("another error = %v, want it as it is", err)
	}
	if err := call(nil); err != nil {
		t.Errorf("a call that succeeds = %v", err)
	}
}
