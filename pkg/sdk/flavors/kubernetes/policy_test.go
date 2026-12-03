package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// viaExec is an Exec whose Via fails with err.
type viaExec struct {
	engine.Exec
	err error
}

func (x viaExec) Via(context.Context, string, func(error) bool, func(*client.Conn) error) (string, error) {
	return "cp1", x.err
}

// viaControlPlanes names the control planes when the cluster has no coordinator, and passes any
// other error on as it is.
func TestViaControlPlanes(t *testing.T) {
	call := func(err error) error {
		return viaControlPlanes(context.Background(), viaExec{err: err}, "w1", TryNextControlPlane, func(*client.Conn) error { return nil })
	}
	none := fmt.Errorf("drain w1: %w", engine.ErrNoCoordinator)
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

// The reboot phases: the quorum gate for coordinators and the drain for members before the
// reboot, the Node's readiness for members, and the uncordon, a completion step, after.
func TestPolicyRebootPhases(t *testing.T) {
	p := Flavor{}.Policy(engine.PolicyParams{Options: map[string]string{"allowDowntime": "true"}, GateWait: 7})
	before := p.Phase(engine.BeforeReboot)
	cp, w := sdkflavor.Role{Coordinator: true, Member: true}, sdkflavor.Role{Member: true}
	if len(before.Gates) != 1 || before.Gates[0].Name != "etcd-quorum" || !before.Gates[0].When(cp) || before.Gates[0].When(w) || before.Timeout != 7 {
		t.Errorf("beforeReboot gates %+v", before)
	}
	if len(before.Actions) != 1 || before.Actions[0].Name != "drain" || !before.Actions[0].When(w) {
		t.Errorf("beforeReboot actions %+v", before.Actions)
	}
	if after := p.Phase(engine.AfterReboot); len(after.Actions) != 1 || after.Actions[0].Name != "uncordon" || !after.Actions[0].Completion {
		t.Errorf("afterReboot %+v", after)
	}
	if ready := p.Phase(engine.Ready); len(ready.Gates) != 1 || ready.Gates[0].Name != "node-ready" {
		t.Errorf("ready %+v", ready)
	}
	if p.Flavor() != "kubernetes" {
		t.Errorf("flavor %q", p.Flavor())
	}
	if err := p.NoCoordinator("w1"); err == nil || err.Error() != "w1 is drained through a control plane, but the cluster has none to ask; pass --inventory, or give a control plane's address with --address" {
		t.Errorf("NoCoordinator = %v", err)
	}
}

// The delivery phases: the quorum gate for coordinators before an ordered delivery, within the
// gate wait, and the components' check for every node once delivered; the version-skew
// constraint orders deliveries.
func TestPolicyDeliveryPhases(t *testing.T) {
	p := Flavor{}.Policy(engine.PolicyParams{GateWait: 7})
	cp, w := sdkflavor.Role{Coordinator: true, Member: true}, sdkflavor.Role{Member: true}
	before := p.Phase(engine.BeforeDelivery)
	if len(before.Gates) != 1 || before.Gates[0].Name != "etcd-quorum" || !before.Gates[0].When(cp) || before.Gates[0].When(w) || before.Timeout != 7 || len(before.Actions) != 0 {
		t.Errorf("beforeDelivery %+v", before)
	}
	delivered := p.Phase(engine.Delivered)
	if len(delivered.Gates) != 1 || delivered.Gates[0].Name != "components-current" || delivered.Gates[0].When != nil {
		t.Errorf("delivered %+v", delivered)
	}
	if c := p.Constraints(); len(c) != 1 || c[0].Name() != "version-skew" {
		t.Errorf("constraints %v", c)
	}
}
