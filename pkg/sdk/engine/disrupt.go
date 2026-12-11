package engine

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
)

// disruptNode holds the node with its policy's beforeReboot phase, hands it over through
// Request.HandOver and, once that returned, waits for a healthy boot of the image it ran, in any
// boot, passes its ready gates and releases it. A node the resumed run handed over is handed over
// again, which waits for the same interruption, rather than held again.
func (e *Engine) disruptNode(ctx context.Context, n *node) error {
	if old := e.req.Resume; old != nil {
		switch nr := resumedNode(old, n.name); {
		case nr == nil:
		case nr.State == Done:
			e.say("%s: released before the run was resumed", n.name)
			return nil
		case handedOver(nr):
			t, err := e.handedOverTarget(n, nr)
			if err != nil {
				return err
			}
			n.held = nr.Held
			e.say("%s: was handed over before the run was resumed", n.name)
			return e.handBack(ctx, n, t)
		}
	}
	st, err := e.holdBeforeReboot(ctx, n, true)
	if err != nil {
		return err
	}
	// The image the node runs under the hold is the one it must come back with.
	running := st.GetBoot().GetRunning()
	t := bootTarget{image: statusview.BootImageName(running), root: running.GetRootHash()}
	// Recorded before HandOver, as ensure-rebooted is before Reboot: from here on the node may be
	// interrupted, and a stop keeps it held.
	if err := e.dispatch(ctx, n, HandedOver, "hand-over", &Expect{RootHash: hex.EncodeToString(t.root)}); err != nil {
		return e.releaseOnStop(ctx, n, err)
	}
	return e.handBack(ctx, n, t)
}

// handedOver reports whether the run recorded the node handed over: its hand-over records the image
// the node must come back with, which its release keeps.
func handedOver(nr *NodeRecord) bool { return nr.Expect != nil && nr.Expect.RootHash != "" }

// handedOverTarget is the boot to wait for of a node the resumed run handed over, as its record nr
// says: the image it ran then, by its name as the plan read it when it still runs it.
func (e *Engine) handedOverTarget(n *node, nr *NodeRecord) (bootTarget, error) {
	root, err := hex.DecodeString(nr.Expect.RootHash)
	if err != nil {
		return bootTarget{}, fmt.Errorf("%s: the run recorded the image it handed over as %q: %w", n.name, nr.Expect.RootHash, err)
	}
	image := &nodev1.BootImage{RootHash: root}
	if running := n.status.GetBoot().GetRunning(); bytes.Equal(running.GetRootHash(), root) {
		image = running
	}
	return bootTarget{image: statusview.BootImageName(image), root: root}, nil
}

// handBack hands the held node over and, once HandOver returned, waits for t's image in any boot
// and releases the node. ErrNotHandedOver releases it at once. An error of HandOver keeps the node
// held: the infrastructure may have interrupted it.
func (e *Engine) handBack(ctx context.Context, n *node, t bootTarget) error {
	e.say("%s: handed over", n.name)
	switch err := e.req.HandOver(ctx, n.name); {
	case errors.Is(err, ErrNotHandedOver):
		if err := e.releaseHooks(ctx, n); err != nil {
			return n.stillHeld(err)
		}
		e.mu.Lock()
		e.notHandedOver = true
		e.mu.Unlock()
		e.say("%s: not handed over; released", n.name)
		return nil
	case err != nil:
		return n.stillHeld(fmt.Errorf("%s: %w", n.name, err))
	}
	if err := e.mark(ctx, n, HandedOver, "ensure-returned"); err != nil {
		return n.stillHeld(err)
	}
	// Without a boot before, booted takes the boot the node kept as well as a new one. The node
	// is released as after a reboot, also when no hold action held it.
	return e.release(ctx, n, t, true)
}
