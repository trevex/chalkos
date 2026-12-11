package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/esp"
	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
)

// target is the image the node gets: the image to install, or the one a rollback boots; by its
// name in messages and its root hash.
func (e *Engine) target(n *node) (string, []byte) {
	if e.req.Kind == KindRollback {
		return statusview.BootImageName(e.rollbackTo), e.rollbackTo.GetRootHash()
	}
	return n.image.Name(), n.image.Header().GetRootHash()
}

// upgradeNode takes one node as far as the run's Until says, resuming from what the node
// reports: a node that runs the image and was found healthy is released once it serves its
// cluster again, one that booted it is waited for, and the image staged or active already is not
// sent again. Its policy holds it before the reboot and releases it after. Images are compared by
// their store's root hash.
func (e *Engine) upgradeNode(ctx context.Context, n *node) error {
	image, target := e.target(n)
	o, err := e.Observe(ctx, n.name, !e.req.Recover)
	if err != nil {
		return err
	}
	st := o.Status
	boot := st.GetBoot()
	runs := bytes.Equal(boot.GetRunning().GetRootHash(), target)
	failed := bytes.Equal(boot.GetFailed().GetRootHash(), target)
	switch {
	case boot.GetError() != "":
		return fmt.Errorf("%s: its boot is unknown: %s", n.name, boot.GetError())
	case failed && !e.req.RetryFailed:
		err := e.rolledBack(n, boot)
		if merr := e.mark(ctx, n, FellBack, "ensure-booted"); merr != nil {
			return fmt.Errorf("%w; %w", err, merr)
		}
		return err
	case runs && e.req.Until != UntilReboot:
		// Until stage and until activate leave the node as it runs, found healthy or not; until
		// activate gives it the run's config.
		e.say("%s: runs %s", n.name, image)
		return e.deliverInstalled(ctx, n)
	case runs && boot.GetBlessed():
		// An earlier run may have stopped while the node did not serve its cluster; it is released
		// only once it does.
	case runs:
		e.say("%s: booted %s; waiting for it to be found healthy", n.name, image)
	case n.rebooted != nil && boot.GetBootId() == n.rebooted.before && e.req.Until == UntilReboot:
		// The resumed run's reboot was answered, and the node has not gone down for it yet.
		return e.awaitReboot(ctx, n, !e.req.Recover)
	default:
		if failed {
			e.say("%s: fell back from %s before; trying it again", n.name, image)
		}
		if err := e.change(ctx); err != nil {
			return err
		}
		sent, err := e.stage(ctx, n, st)
		if err != nil {
			return err
		}
		switch e.req.Until {
		case UntilStage:
			return nil
		case UntilActivate:
			return e.activate(ctx, n, st, sent)
		}
		// A held run makes the image boot next only once the node's policy holds it, as the node
		// reports then.
		return e.reboot(ctx, n, !e.req.Recover, func(st *nodev1.StatusResponse) (bootTarget, func() error) {
			return bootOf(image, target, st), func() error { return e.activate(ctx, n, st, sent) }
		})
	}
	// A node that runs the image gets the run's config once it serves its cluster again.
	if err := e.release(ctx, n, bootTarget{image: image, root: target}, !e.req.Recover); err != nil {
		return err
	}
	return e.deliverInstalled(ctx, n)
}

// rebootNode reboots the node into the image it boots next, as it reports once held: the one an
// upgrade or a rollback activated, or else the one it runs.
func (e *Engine) rebootNode(ctx context.Context, n *node) error {
	// A node the resumed run rebooted and released is not rebooted again.
	if old := e.req.Resume; old != nil {
		if nr := resumedNode(old, n.name); nr != nil && nr.State == Done {
			e.say("%s: rebooted before the run was resumed", n.name)
			return nil
		}
	}
	if n.rebooted != nil {
		return e.awaitReboot(ctx, n, !e.req.NoHold)
	}
	return e.reboot(ctx, n, !e.req.NoHold, func(st *nodev1.StatusResponse) (bootTarget, func() error) {
		boot := st.GetBoot()
		next := boot.GetRunning()
		if boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_ACTIVE {
			next = boot.GetStaged()
		}
		return bootOf(statusview.BootImageName(next), next.GetRootHash(), st), nil
	})
}

// awaitReboot waits for the boot of the reboot the resumed run sent the node, and releases it
// unless hold is false, rather than holding and rebooting it again.
func (e *Engine) awaitReboot(ctx context.Context, n *node, hold bool) error {
	e.say("%s: was sent its reboot before the run was resumed; waiting for it to boot %s", n.name, n.rebooted.image)
	if err := e.mark(ctx, n, Rebooting, "ensure-booted"); err != nil {
		return n.stillHeld(err)
	}
	return e.release(ctx, n, *n.rebooted, hold)
}

// stage stages the image on the node, as until stage does: it sends the image unless the node has
// it staged or active already with the config the run gives it, and reports whether it sent it. A
// rollback stages nothing: its image is in the node's inactive slot already.
func (e *Engine) stage(ctx context.Context, n *node, st *nodev1.StatusResponse) (bool, error) {
	if e.req.Kind == KindRollback {
		return false, nil
	}
	// An image staged or active is sent again only for its config: the node finds the image in its
	// inactive slot and replaces the config it keeps for it.
	if e.stagedAlready(n, st) {
		image, _ := e.target(n)
		e.say("%s: %s is installed already", n.name, image)
		return false, nil
	}
	return true, e.install(ctx, n)
}

// activate makes the image boot next on the node, unless the node's status said it boots next
// already and the run did not send it again; a rollback's image is made boot next by the
// rollback, which stages it as an upgrade's activation does.
func (e *Engine) activate(ctx context.Context, n *node, st *nodev1.StatusResponse, sent bool) error {
	image, target := e.target(n)
	boot := st.GetBoot()
	rollback := e.req.Kind == KindRollback
	if !rollback && !sent && boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_ACTIVE && bytes.Equal(boot.GetStaged().GetRootHash(), target) {
		e.say("%s: %s boots next already", n.name, image)
		return nil
	}
	if !rollback {
		return e.activateStaged(ctx, n, image, target)
	}
	if e.stagedAlready(n, st) && boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_ACTIVE {
		// A rollback stages its image without tries while the boot the node runs was not found
		// healthy.
		n.uncounted = !st.GetBoot().GetBlessed()
		e.say("%s: %s is staged already", n.name, image)
		return nil
	}
	err := e.reactivate(ctx, n)
	// A stop that undid the rollback's activation left its image under its staged name, which a
	// rollback refuses and an activation makes boot next.
	if connect.CodeOf(err) == connect.CodeFailedPrecondition && boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_STAGED && bytes.Equal(boot.GetStaged().GetRootHash(), target) {
		return e.activateStaged(ctx, n, image, target)
	}
	return err
}

// activateStaged makes the image staged on the node, called image, of the root hash target, boot
// next, and delivers the run's config to a node that answers it runs the image already.
func (e *Engine) activateStaged(ctx context.Context, n *node, image string, target []byte) error {
	if err := e.dispatch(ctx, n, Activating, "ensure-activated", &Expect{RootHash: hex.EncodeToString(target)}); err != nil {
		return err
	}
	var resp *nodev1.ActivateImageResponse
	if err := e.call(ctx, n.name, flavor.Fetch(&resp, func(conn *client.Conn) (*nodev1.ActivateImageResponse, error) {
		return conn.ActivateImage(client.Unbounded(ctx), &nodev1.ActivateImageRequest{RootHash: target})
	})); err != nil {
		return err
	}
	e.say("%s", ActivatedLine(n.name, image, resp))
	if resp.AlreadyInstalled {
		return e.deliverInstalled(ctx, n)
	}
	return nil
}

// ActivatedLine says what an activation of the image on the node did, as resp answers.
func ActivatedLine(name, image string, resp *nodev1.ActivateImageResponse) string {
	switch {
	case resp.AlreadyInstalled:
		return fmt.Sprintf("%s: runs %s already", name, image)
	case resp.AlreadyActive:
		return fmt.Sprintf("%s: %s boots next already, as %s", name, image, resp.Entry)
	}
	return fmt.Sprintf("%s: activated %s, which boots next as %s", name, image, resp.Entry)
}

// stagedAlready reports whether the node has the image in its inactive slot, staged or active,
// with the config the run gives it, so the image is not sent again.
func (e *Engine) stagedAlready(n *node, st *nodev1.StatusResponse) bool {
	d := e.Delivery(n.name)
	_, target := e.target(n)
	return bytes.Equal(st.GetBoot().GetStaged().GetRootHash(), target) && (d == nil || st.GetStagedConfigVersion() == d.Version)
}

// Sends reports whether the run sends the node its image, as its status st says: a front end
// asks for a fallback secret or shows the config only of nodes that get their image.
func (e *Engine) Sends(name string, st *nodev1.StatusResponse) bool {
	// A rollback boots the image the node has, with the config it keeps for it.
	if e.req.Kind == KindRollback {
		return false
	}
	n := e.nodes[name]
	boot := st.GetBoot()
	_, target := e.target(n)
	switch {
	case boot.GetError() != "", bytes.Equal(boot.GetRunning().GetRootHash(), target):
		return false
	case bytes.Equal(boot.GetFailed().GetRootHash(), target) && !e.req.RetryFailed:
		return false
	}
	return !e.stagedAlready(n, st)
}

// DeliversLive reports whether the run delivers the node called name its config to the image it
// runs, as its status st says: an upgrade, unless it stops at staging, to a node that runs its
// image already with another config. A front end asks for a fallback secret of such a node too.
func (e *Engine) DeliversLive(name string, st *nodev1.StatusResponse) bool {
	n, d := e.nodes[name], e.Delivery(name)
	if e.req.Kind != KindUpgrade || e.req.Until == UntilStage || n == nil || d == nil {
		return false
	}
	_, target := e.target(n)
	return bytes.Equal(st.GetBoot().GetRunning().GetRootHash(), target) && st.GetConfigVersion() != d.Version
}

// install sends the node its image with its config, and the fallback secret when the config adds
// an encrypted volume, which the node creates before the image boots. The node stages the image
// and stops there; activate makes it boot next.
func (e *Engine) install(ctx context.Context, n *node) error {
	img := n.image
	parts := io.MultiReader()
	if ref := img.Source().GetOci().GetReference(); ref != "" {
		e.say("%s: installing %s, which it pulls from %s", n.name, img.Name(), ref)
	} else {
		e.say("%s: installing %s", n.name, img.Name())
		stream, done, err := img.Stream()
		if err != nil {
			return err
		}
		defer done()
		parts = stream
	}
	var resp *nodev1.UpgradeResponse
	err := e.call(ctx, n.name, func(conn *client.Conn) error {
		if e.FrontEnd != nil {
			if err := e.FrontEnd.BeforeStage(ctx, conn, n.name); err != nil {
				return err
			}
		}
		header := &nodev1.UpgradeHeader{Image: img.Header(), Source: img.Source(), StageOnly: true}
		if d := e.Delivery(n.name); d != nil {
			header.Config, header.FallbackSecret = d.Text, n.secret
		}
		if err := e.dispatch(ctx, n, Staging, "ensure-staged", &Expect{RootHash: hex.EncodeToString(img.Header().GetRootHash())}); err != nil {
			return err
		}
		stream, err := conn.Upgrade(ctx)
		if err != nil {
			return err
		}
		if err := stream.Send(&nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Header{Header: header}}); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		var progress func(uint64)
		if e.FrontEnd != nil {
			progress = e.FrontEnd.Progress(n.name, img.Size())
		}
		if err := SendChunks(parts, func(c *nodev1.ImageChunk) error {
			return stream.Send(&nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Chunk{Chunk: c}})
		}, progress); err != nil {
			return err
		}
		res, err := stream.CloseAndReceive()
		if err != nil {
			return err
		}
		resp = res
		return nil
	})
	if err != nil {
		return err
	}
	switch {
	case resp.AlreadyInstalled:
		e.say("%s: runs %s already", n.name, img.Name())
		if err := e.deliverInstalled(ctx, n); err != nil {
			return err
		}
	case resp.AlreadyStaged && resp.Active:
		e.say("%s: %s boots next already, as %s; its config is replaced", n.name, img.Name(), resp.Entry)
	case resp.AlreadyStaged:
		e.say("%s: %s is staged already, as %s; its config is replaced", n.name, img.Name(), resp.Entry)
	default:
		e.say("%s: installed %s, staged as %s", n.name, img.Name(), resp.Entry)
	}
	if note := pendingOutcome(n.name, resp.Pending); note != "" {
		e.say("%s", note)
	}
	return e.mark(ctx, n, Staged, "ensure-staged")
}

// deliverInstalled delivers the run's config to a node that answered that it runs the run's image
// already, which takes no config with it, when the node runs another config than the run gives
// it; the node must then report the run's. A node of a flavor with a descriptor passes its
// beforeDelivery phase first and its delivered gates after, as a delivery's node does; one that
// runs the config already passes the delivered gates, so a resume after they failed checks it
// again.
func (e *Engine) deliverInstalled(ctx context.Context, n *node) error {
	d := e.Delivery(n.name)
	// Until stage changes no running node.
	if d == nil || e.req.Until == UntilStage {
		return nil
	}
	image, _ := e.target(n)
	var st *nodev1.StatusResponse
	if err := e.call(ctx, n.name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
		return conn.Status(ctx, &nodev1.StatusRequest{})
	})); err != nil {
		return err
	}
	_, described := n.policy.(*descriptorPolicy)
	switch {
	case st.GetConfigVersion() != d.Version:
		e.say("%s: runs %s already, with config %s, not the %s the run gives it; delivering it", n.name, image, st.GetConfigVersion(), d.Version)
	case unfinished(st.GetConfigActivation(), d.Version):
		e.say("%s: runs %s already, with config %s, but its activation did not finish; delivering it again", n.name, image, d.Version)
	case described:
		return e.waitDelivered(ctx, n.name, e.deliveredUntil(n))
	default:
		return nil
	}
	if err := e.change(ctx); err != nil {
		return err
	}
	if described {
		if err := e.holdAt(ctx, n, BeforeDelivery); err != nil {
			return err
		}
	}
	if err := e.dispatch(ctx, n, Delivering, "ensure-delivered", &Expect{Version: d.Version}); err != nil {
		return err
	}
	if err := e.call(ctx, n.name, func(conn *client.Conn) error {
		_, err := conn.ApplyConfig(client.Unbounded(ctx), &nodev1.ApplyConfigRequest{Config: d.Text, FallbackSecret: n.secret})
		if err != nil {
			return err
		}
		st, err = conn.Status(ctx, &nodev1.StatusRequest{})
		return err
	}); err != nil {
		return err
	}
	if st.GetConfigVersion() != d.Version {
		return fmt.Errorf("%s: runs config %s after the delivery of config %s", n.name, st.GetConfigVersion(), d.Version)
	}
	e.say("%s runs config %s", n.name, d.Version)
	if described {
		return e.waitDelivered(ctx, n.name, e.deliveredUntil(n))
	}
	return nil
}

// pendingOutcome says what the upgrade did with the node's pending config p, as the node answers:
// the image took it, the delivered config replaced it, or the node keeps it. The node's answer is
// used rather than a later Status because it may reboot at once. "" without a pending config.
func pendingOutcome(name string, p *nodev1.PendingOutcome) string {
	switch p.GetFate() {
	case nodev1.PendingFate_PENDING_FATE_TAKEN:
		return fmt.Sprintf("%s: the image took the pending config %s, which it checked first", name, p.Version)
	case nodev1.PendingFate_PENDING_FATE_REPLACED:
		return fmt.Sprintf("%s: the cluster files' config replaced the pending config %s", name, p.Version)
	case nodev1.PendingFate_PENDING_FATE_KEPT:
		return fmt.Sprintf("%s: keeps the pending config %s for a later upgrade", name, p.Version)
	}
	return ""
}

// reactivate has the node boot the rollback's image next again, its previous image.
func (e *Engine) reactivate(ctx context.Context, n *node) error {
	image, root := e.target(n)
	e.say("%s: rolling back to %s", n.name, image)
	if err := e.dispatch(ctx, n, Activating, "ensure-activated", &Expect{RootHash: hex.EncodeToString(root)}); err != nil {
		return err
	}
	var resp *nodev1.RollbackImageResponse
	if err := e.call(ctx, n.name, flavor.Fetch(&resp, func(conn *client.Conn) (*nodev1.RollbackImageResponse, error) {
		return conn.RollbackImage(client.Unbounded(ctx), &nodev1.RollbackImageRequest{RootHash: root})
	})); err != nil {
		return err
	}
	n.uncounted = !resp.AlreadyInstalled && !esp.Counted(resp.Entry)
	switch {
	case resp.AlreadyInstalled:
		e.say("%s: runs %s already", n.name, image)
	case resp.AlreadyStaged && n.uncounted:
		e.say("%s: %s is staged already, as %s, %s", n.name, image, resp.Entry, uncountedRollback)
	case resp.AlreadyStaged:
		e.say("%s: %s is staged already, as %s", n.name, image, resp.Entry)
	case n.uncounted:
		e.say("%s: %s boots next as %s, %s", n.name, image, resp.Entry, uncountedRollback)
	default:
		e.say("%s: %s boots next as %s", n.name, image, resp.Entry)
	}
	return nil
}

// uncountedRollback says why a rollback's entry carries no tries.
const uncountedRollback = "without boot counting: the boot the node runs was not found healthy, so the image before, found healthy once, is its known-good image again and is not fallen back from"

// rolledBack is the error of a node that fell back from the image an upgrade or a rollback
// booted, with what its boots logged. A node that serves a cluster stays held there, for an
// operator to look at.
func (e *Engine) rolledBack(n *node, boot *nodev1.BootStatus) error {
	msg := fmt.Sprintf("%s: upgrade to %s failed: rolled back to %s", n.name, statusview.BootImageName(boot.Failed), statusview.BootImageName(boot.Running))
	if e.req.Kind == KindRollback {
		msg = fmt.Sprintf("%s: rollback to %s failed: it fell back to %s", n.name, statusview.BootImageName(boot.Failed), statusview.BootImageName(boot.Running))
	}
	return fellBackError(n, msg, boot)
}

// bootTarget is the boot the reboot step waits for: of the image named image in messages, whose
// store has the root hash root, and other than the boot of the ID before.
type bootTarget struct {
	image string
	root  []byte
	// before is the boot ID the node's status gave before its reboot, which a boot of the same
	// image is told from; empty for a node that booted already, as one an earlier run rebooted, or
	// whose chalkd cannot read the ID.
	before string
	// same is set for a reboot into the image the node ran before, which only a boot ID tells
	// from the boot before.
	same bool
}

// bootOf is the boot target of the node's next boot into the image, as its status st gave the
// boot before.
func bootOf(image string, root []byte, st *nodev1.StatusResponse) bootTarget {
	boot := st.GetBoot()
	return bootTarget{image: image, root: root, before: boot.GetBootId(), same: bytes.Equal(boot.GetRunning().GetRootHash(), root)}
}

// runs reports whether the boot of a node's status is of the target's image, from an entry that is
// blessed, which may still be the boot before.
func (t bootTarget) runs(boot *nodev1.BootStatus) bool {
	return bytes.Equal(boot.GetRunning().GetRootHash(), t.root) && boot.GetBlessed()
}

// booted reports whether the boot of a node's status is the one waited for: one the target runs,
// other than the boot before: by a boot ID that differs from the one before, when there was one,
// else by its image. A reboot into the same image without a boot ID before is never found.
func (t bootTarget) booted(boot *nodev1.BootStatus) bool {
	if !t.runs(boot) {
		return false
	}
	if t.before == "" {
		return !t.same
	}
	return boot.GetBootId() != "" && boot.GetBootId() != t.before
}

// reboot holds the node (unless hold is false), reads its status again, which next turns into the
// boot to wait for and what makes it boot next, runs activate unless nil, reboots the node and has
// release wait for the boot and release it. activate runs only once the node is held, so a refused
// hold, as when etcd would lose its quorum, leaves the image staged, which no reboot of the node
// boots meanwhile. A failed activation leaves it staged too and releases the node at once, unless
// the image boots next anyway.
func (e *Engine) reboot(ctx context.Context, n *node, hold bool, next func(st *nodev1.StatusResponse) (t bootTarget, activate func() error)) error {
	st, err := e.holdBeforeReboot(ctx, n, hold, e.releaseOnStop)
	if err != nil {
		return err
	}
	t, activate := next(st)
	if activate != nil {
		if err := activate(); err != nil {
			if !hold {
				return err
			}
			// An activation whose answer was lost, or that failed after its rename, may have made
			// the image boot next: released, the node would boot it at a reboot nothing holds it
			// for. It stays held then, and while its status cannot tell.
			if err := e.heldForActivation(ctx, n, t, err); err != nil {
				return err
			}
			return e.unhold(ctx, n, err)
		}
	}
	// A reboot that was not sent, for a stop, releases the node, once the image the run activated
	// no longer boots next, as the node would boot it at a reboot nothing holds it for.
	unsent := func(err error) error {
		if activate != nil && n.held && stopping(ctx) {
			if uerr := e.deactivate(ctx, n, st, t); uerr != nil {
				return n.stillHeld(fmt.Errorf("%w; %s: %s boots next and the run could not undo that: %w", err, n.name, t.image, uerr))
			}
		}
		return e.releaseOnStop(ctx, n, err)
	}
	if err := e.dispatch(ctx, n, Rebooting, "ensure-rebooted", &Expect{RootHash: hex.EncodeToString(t.root), NotBootID: t.before}); err != nil {
		return unsent(err)
	}
	if err := e.call(ctx, n.name, func(conn *client.Conn) error {
		_, err := conn.Reboot(ctx, &nodev1.RebootRequest{})
		return err
	}); err != nil {
		if client.NotSent(err) && stopping(ctx) {
			return unsent(err)
		}
		return n.stillHeld(err)
	}
	e.say("%s: rebooting into %s", n.name, t.image)
	if err := e.mark(ctx, n, Rebooting, "ensure-booted"); err != nil {
		return n.stillHeld(err)
	}
	return e.release(ctx, n, t, hold)
}

// holdBeforeReboot holds the node with its beforeReboot phase, unless hold is false, and reads its
// status under the hold, which must tell its boot. A failed hold has released what it took, where a
// stop or a failure asks for that; a failure once the node is held is undo's: it returns undo's
// error, which says whether the node stays held.
func (e *Engine) holdBeforeReboot(ctx context.Context, n *node, hold bool, undo func(ctx context.Context, n *node, err error) error) (*nodev1.StatusResponse, error) {
	if hold {
		if err := e.holdAt(ctx, n, BeforeReboot); err != nil {
			// A stop after some of the hold's actions released those that ran; a failure after one
			// ran gets the phase's completion actions, as the action may have applied part way.
			if n.held && !stopping(ctx) {
				return nil, e.completeAfter(ctx, n, err)
			}
			return nil, e.releaseOnStop(ctx, n, err)
		}
		if err := e.mark(ctx, n, Holding, "hold"); err != nil {
			return nil, undo(ctx, n, err)
		}
	}
	// The node is observed under the hold: it may have changed since the plan read it, as by a
	// reboot.
	var st *nodev1.StatusResponse
	if err := e.call(ctx, n.name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
		return conn.Status(ctx, &nodev1.StatusRequest{})
	})); err != nil {
		return nil, undo(ctx, n, err)
	}
	// A boot the node cannot tell names no image to wait for.
	switch boot := st.GetBoot(); {
	case boot == nil:
		return nil, undo(ctx, n, fmt.Errorf("%s: it reports no boot", n.name))
	case boot.GetError() != "":
		return nil, undo(ctx, n, fmt.Errorf("%s: its boot is unknown: %s", n.name, boot.GetError()))
	}
	return st, nil
}

// deactivate undoes the activation of t's image on the node, whose status st the run read under
// its hold, as a completion step: the node boots the image it runs next again, and its record says
// the image is staged.
func (e *Engine) deactivate(ctx context.Context, n *node, st *nodev1.StatusResponse, t bootTarget) error {
	done, cancel, err := e.completing(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	running := st.GetBoot().GetRunning().GetRootHash()
	if err := e.dispatch(done, n, Activating, "ensure-deactivated", &Expect{RootHash: hex.EncodeToString(running)}); err != nil {
		return err
	}
	if err := e.call(done, n.name, func(conn *client.Conn) error {
		_, err := conn.DeactivateImage(done, &nodev1.DeactivateImageRequest{RootHash: t.root})
		return err
	}); err != nil {
		return err
	}
	e.say("%s: %s no longer boots next; it stays staged", n.name, t.image)
	return e.mark(done, n, Staged, "ensure-staged")
}

// unhold releases the node, unless the run did not hold it, after err, which nothing the run sent
// caused, and returns err; a node it cannot release stays held.
func (e *Engine) unhold(ctx context.Context, n *node, err error) error {
	if !n.held {
		return err
	}
	return e.releaseAfter(ctx, n, err)
}

// releaseAfter releases the node the run held after err, the error of its step, and records the
// node at that step again once released, so the record names the step that failed; a node it
// cannot release stays held.
func (e *Engine) releaseAfter(ctx context.Context, n *node, err error) error {
	e.mu.Lock()
	var state NodeState
	var step string
	if r := e.nodeRecord(n.name); r != nil {
		state, step = r.State, r.Step
	}
	e.mu.Unlock()
	if rerr := e.releaseHooks(ctx, n); rerr != nil {
		return n.stillHeld(fmt.Errorf("%w; releasing it failed: %w", err, rerr))
	}
	e.mu.Lock()
	if r := e.nodeRecord(n.name); r != nil && step != "" {
		r.State, r.Step = state, step
	}
	e.mu.Unlock()
	return err
}

// applies reports whether the hook runs for a node of the role.
func (h Hook) applies(role flavor.Role) bool { return h.When == nil || h.When(role) }

// applies reports whether the hook h of the phase p runs for the node: its Applies decides when
// set, else its When over the node's role.
func (e *Engine) applies(ctx context.Context, n *node, p Phase, h Hook) (bool, error) {
	if h.Applies != nil {
		return h.Applies(ctx, e.execFor(n, p, h), n.name)
	}
	return h.applies(n.role), nil
}

// hold runs the phase's gates for the node, each retried until the phase's timeout, then its
// actions, each once the run may still send something and retried while it asks to be, then, for
// a phase that reruns them, the gates again when an action ran; nothing for a node without a
// policy. Gates alone hold nothing: the record says Holding from before the first action. Before
// a reboot the node counts as held from its first action on, which may apply part way before it
// fails, so a stop or a failure after it releases the node; a node no action ran for is never
// released. The caller records the node held once hold passed. A hold before a reboot counts in
// the record from its first save, unless the record says the node is still held, by a hold that a
// resume continues and whose release did not start: its steps are named by that count.
func (e *Engine) hold(ctx context.Context, n *node, p Phase) error {
	if n.policy == nil {
		return nil
	}
	spec := n.policy.Phase(p)
	e.expectFrom(n, p)
	step := "hold"
	if p == BeforeDelivery {
		step = "hold-delivery"
	}
	if p == BeforeReboot {
		e.mu.Lock()
		// A hold whose release started is over, also when the release did not finish.
		if r := e.nodeRecord(n.name); r != nil && (!r.Held || r.Step == "release") {
			r.Holds++
		}
		e.mu.Unlock()
	}
	if err := e.gates(ctx, n, p, spec); err != nil {
		return err
	}
	dispatched := false
	for _, h := range spec.Actions {
		if ok, err := e.applies(ctx, n, p, h); err != nil || !ok {
			if err != nil {
				return err
			}
			continue
		}
		// The record says the node held from before its first action, which a resume continues.
		if !dispatched {
			held := n.held
			n.held = n.held || p == BeforeReboot
			if err := e.dispatch(ctx, n, Holding, step, nil); err != nil {
				n.held = held
				return err
			}
			dispatched = true
		} else if err := e.allowed(ctx); err != nil {
			return err
		}
		if err := e.runAction(ctx, n, p, h); err != nil {
			return err
		}
	}
	if spec.Rerun && dispatched {
		err := e.gates(ctx, n, p, spec)
		if gt, ok := errors.AsType[*gateTimeout](err); ok {
			gt.afterActions = true
		}
		return err
	}
	return nil
}

// gates runs the phase's gates that apply to the node, each retried until the phase's timeout, a
// poll.Later error after its delay. A gate's timeout under OnTimeoutPause is a *gateTimeout, which
// pauses the run at the node's safe point.
func (e *Engine) gates(ctx context.Context, n *node, p Phase, spec PhaseSpec) error {
	for _, h := range spec.Gates {
		if ok, err := e.applies(ctx, n, p, h); err != nil || !ok {
			if err != nil {
				return err
			}
			continue
		}
		x := e.execFor(n, p, h)
		denied := false
		err := poll.Until(ctx, "", cmp.Or(spec.Timeout, e.gateWait()), e.poll(), func(ctx context.Context) error {
			err := h.Run(ctx, x, n.name)
			_, denied = errors.AsType[poll.Permanent](err)
			return err
		})
		if err != nil && !denied && ctx.Err() == nil && spec.OnTimeout == OnTimeoutPause {
			return &gateTimeout{err: err, obs: gateAnswer(err)}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// runAction runs the action h of the phase p for the node, for the run's timeout at most, again
// after the delay of each poll.Later error.
func (e *Engine) runAction(ctx context.Context, n *node, p Phase, h Hook) error {
	ctx, cancel := context.WithTimeout(ctx, e.timeout())
	defer cancel()
	x := e.execFor(n, p, h)
	return poll.UntilDone(ctx, "", e.poll(), func(ctx context.Context) error {
		err := h.Run(ctx, x, n.name)
		if _, later := errors.AsType[poll.Later](err); err == nil || later {
			return err
		}
		return poll.Permanent{Err: err}
	})
}

// releaseHooks runs the node's afterReboot actions, which release it, and records it released.
// Its completion actions run also after a stop, through completing, which skips the others; none
// after a newer fence. An ordinary action a stop ended is followed by the completion actions all
// the same, and its error returned once they released the node.
func (e *Engine) releaseHooks(ctx context.Context, n *node) error {
	return e.releaseActions(ctx, n, false)
}

// releaseActions is releaseHooks, of the completion actions alone with completionOnly.
func (e *Engine) releaseActions(ctx context.Context, n *node, completionOnly bool) error {
	if n.policy == nil {
		n.held = false
		return nil
	}
	e.expectFrom(n, AfterReboot)
	done, cancel, err := e.completing(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	// The release keeps what the reboot before it expects, which tells a resume that the node
	// rebooted.
	e.mu.Lock()
	var expect *Expect
	if r := e.nodeRecord(n.name); r != nil {
		expect = r.Expect
	}
	e.mu.Unlock()
	if err := e.dispatch(done, n, Releasing, "release", expect); err != nil {
		return err
	}
	var stopped error
	for _, h := range n.policy.Phase(AfterReboot).Actions {
		if !h.Completion && (ctx.Err() != nil || completionOnly) {
			continue
		}
		if ok, err := e.applies(done, n, AfterReboot, h); err != nil || !ok {
			if err != nil {
				return err
			}
			continue
		}
		hctx := ctx
		if h.Completion {
			hctx = done
		}
		if err := e.allowed(hctx); err != nil {
			if !h.Completion && stopping(ctx) {
				stopped = cmp.Or(stopped, err)
				continue
			}
			return err
		}
		if err := e.runAction(hctx, n, AfterReboot, h); err != nil {
			if !h.Completion && stopping(ctx) {
				stopped = cmp.Or(stopped, err)
				continue
			}
			return err
		}
	}
	n.held = false
	return stopped
}

// completeAfter runs the completion actions of a node whose hold failed with err after an action
// ran, and records it at the step that failed again; a node they cannot release stays held.
func (e *Engine) completeAfter(ctx context.Context, n *node, err error) error {
	e.mu.Lock()
	var state NodeState
	var step string
	if r := e.nodeRecord(n.name); r != nil {
		state, step = r.State, r.Step
	}
	e.mu.Unlock()
	if rerr := e.releaseActions(ctx, n, true); rerr != nil {
		return n.stillHeld(fmt.Errorf("%w; releasing it failed: %w", err, rerr))
	}
	e.mu.Lock()
	if r := e.nodeRecord(n.name); r != nil && step != "" {
		r.State, r.Step = state, step
	}
	e.mu.Unlock()
	return err
}

// releaseOnStop is err of a node the run held, which it releases first when err is the run's stop:
// its release is a completion step. A node a disruption handed over stays held, as its boot is not
// known healthy. A node that stays held says so.
func (e *Engine) releaseOnStop(ctx context.Context, n *node, err error) error {
	if !n.held || !stopping(ctx) || n.handedOver {
		return n.stillHeld(err)
	}
	return e.releaseAfter(ctx, n, err)
}

// heldForActivation is the error of a node whose activation failed with err and that stays held,
// since t's image boots next anyway or the status cannot tell; nil when the image does not boot
// next, so the node is released.
func (e *Engine) heldForActivation(ctx context.Context, n *node, t bootTarget, err error) error {
	held := "it stays held"
	if n.member() {
		held = n.heldNote()
	}
	var st *nodev1.StatusResponse
	serr := e.call(ctx, n.name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
		return conn.Status(ctx, &nodev1.StatusRequest{})
	}))
	if serr == nil {
		switch boot := st.GetBoot(); {
		case boot == nil:
			serr = errors.New("it reports no boot")
		case boot.GetError() != "":
			serr = fmt.Errorf("its boot is unknown: %s", boot.GetError())
		}
	}
	if serr != nil {
		return fmt.Errorf("%w; %s, as its status, which tells whether %s boots next, cannot be read: %w", err, held, t.image, serr)
	}
	boot := st.GetBoot()
	switch {
	case boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_ACTIVE && bytes.Equal(boot.GetStaged().GetRootHash(), t.root):
		return fmt.Errorf("%w; %s boots next all the same, so %s: chalkctl node reboot %s boots it and releases the node", err, t.image, held, n.name)
	// The node restarted into the image before it answered: its boot was not found healthy.
	case !t.same && bytes.Equal(boot.GetRunning().GetRootHash(), t.root):
		return fmt.Errorf("%w; %s runs %s already, so %s: run the command again to wait for it and release it", err, n.name, t.image, held)
	}
	return nil
}

// release waits until the node runs the target's image in another boot than the one before, its
// boot was found healthy, and it serves its flavor's cluster again, then has its policy release
// it, unless held is false. While the node is held, each error notes that it stays held.
func (e *Engine) release(ctx context.Context, n *node, t bootTarget, held bool) error {
	n.held = held
	e.expectFrom(n, Ready)
	if err := e.waitReady(ctx, n, t); err != nil {
		return err
	}
	if err := e.mark(ctx, n, NodeReady, "ready"); err != nil {
		return n.stillHeld(err)
	}
	if !held {
		return nil
	}
	if err := e.releaseHooks(ctx, n); err != nil {
		return n.stillHeld(err)
	}
	return nil
}

// readyFailure is a look whose boot is healthy but whose ready gates did not pass, which the wait's
// error names as its ready gate's.
type readyFailure struct{ err error }

func (r readyFailure) Error() string { return r.err.Error() }
func (r readyFailure) Unwrap() error { return r.err }

// readyTimedOut is the error of a wait whose ready gates did not pass within the phase's timeout,
// under OnTimeoutPause: obs is the gates' last answer.
type readyTimedOut struct {
	err error
	obs HealthObservation
}

func (r *readyTimedOut) Error() string { return r.err.Error() }
func (r *readyTimedOut) Unwrap() error { return r.err }

// waitReady waits for the node's healthy boot of t, as waitHealthy does. A ready gate that times out
// in a ready phase that pauses on its timeout pauses the run at the node's ready gate, which holds
// the node, and asks the gates again once the cluster health settled, until the pauses lasted
// MaxPause, which stops the run Paused there; --resume waits for the node again.
func (e *Engine) waitReady(ctx context.Context, n *node, t bootTarget) error {
	where := fmt.Sprintf("at %s's ready gate", n.name)
	var since time.Time
	for {
		err := e.waitHealthy(ctx, n, t)
		rt, timedOut := errors.AsType[*readyTimedOut](err)
		if !timedOut {
			return err
		}
		if since.IsZero() {
			since = time.Now()
		}
		rt.obs.Since = since
		if err := e.pause(ctx, PausedGateTimeout, rt.obs, where, e.maxPause()-time.Since(since)); err != nil {
			return n.stillHeld(err)
		}
	}
}

// ready checks, through the node's ready gates, that it serves its flavor's cluster again. A
// descriptor's gates read the node as it runs after the reboot: it is read again first.
func (e *Engine) ready(ctx context.Context, n *node) error {
	if n.policy == nil {
		return nil
	}
	if _, ok := n.policy.(*descriptorPolicy); ok && len(n.policy.Phase(Ready).Gates) > 0 {
		if _, err := e.Observe(ctx, n.name, true); err != nil {
			return err
		}
	}
	for _, h := range n.policy.Phase(Ready).Gates {
		if ok, err := e.applies(ctx, n, Ready, h); err != nil || !ok {
			if err != nil {
				return flavor.Named(n.name, err)
			}
			continue
		}
		if err := h.Run(ctx, e.execFor(n, Ready, h), n.name); err != nil {
			return flavor.Named(n.name, err)
		}
	}
	return nil
}

// waitHealthy waits for a healthy boot of t, other than the one before, that serves the node's
// flavor. It fails early when the node fell back or stayed settled and unhealthy for the grace
// period; without t.before only the timeout ends the wait, since the previous boot's chalkd may
// still answer, and a reboot into the image the node ran is never found.
func (e *Engine) waitHealthy(ctx context.Context, n *node, t bootTarget) error {
	var fellBack, unhealthy error
	// checkHealth is set once a look found the boot waited for; only then is the node asked to
	// check its health, which runs the checks of its flavor. Without a boot ID before, a boot that
	// runs the target from a blessed entry is asked too, so the wait tells why it is unhealthy.
	var checkHealth bool
	// unhealthyFor is the boot found settled and unhealthy for the grace period. A look that
	// reached no node changes nothing.
	unhealthyFor := poll.Sustained{Window: e.grace()}
	// unhealthyBoot is the boot ID unhealthyFor counts: each boot gets its own grace period.
	var unhealthyBoot string
	// state is the wait's state the run printed last, so it prints a line when it changes.
	var state string
	// readyFrom is when the ready gates were first asked of the boot readyBoot, which a
	// descriptor's Ready timeout counts from.
	var readyFrom time.Time
	var readyBoot string
	var readyTimeout time.Duration
	var readyPauses bool
	// lastAnswer is the ready gates' last answer, which a pause at the ready gate records: a look
	// at the timeout ends with the timeout's deadline rather than with an answer.
	var lastAnswer error
	if _, ok := n.policy.(*descriptorPolicy); ok {
		spec := n.policy.Phase(Ready)
		readyTimeout, readyPauses = spec.Timeout, spec.OnTimeout == OnTimeoutPause
	}
	look := func(ctx context.Context) error {
		var st *nodev1.StatusResponse
		// readyCheck is set once the boot is the one waited for and healthy: the ready gates then
		// check, over connections of their own, that the node serves its cluster.
		var readyCheck bool
		err := e.call(ctx, n.name, func(conn *client.Conn) error {
			status := func() error {
				s, err := conn.Status(ctx, &nodev1.StatusRequest{CheckHealth: checkHealth})
				if err == nil {
					st = s
				}
				return err
			}
			if err := status(); err != nil {
				return err
			}
			if !checkHealth && (t.booted(st.GetBoot()) || t.before == "" && t.runs(st.GetBoot())) {
				checkHealth = true
				if err := status(); err != nil {
					return err
				}
			}
			// The node checks this boot's health as its boot's health check does: blessed tells of
			// the entry, which an uncounted boot, as of an entry blessed before, finds blessed from
			// the start.
			if boot := st.GetBoot(); t.booted(boot) && boot.GetHealth().GetHealthy() {
				readyCheck = true
			}
			return nil
		})
		if err != nil {
			return unreachable{err}
		}
		var notReady error
		if readyCheck {
			// Each boot waited for gets the whole timeout.
			if readyFrom.IsZero() || st.GetBoot().GetBootId() != readyBoot {
				readyFrom, readyBoot = time.Now(), st.GetBoot().GetBootId()
			}
			// The phase's timeout bounds each look of the gates, and a pass that comes after it
			// counts for nothing.
			rctx, cancel := ctx, context.CancelFunc(func() {})
			if readyTimeout > 0 {
				rctx, cancel = context.WithDeadline(ctx, readyFrom.Add(readyTimeout))
			}
			notReady = e.ready(rctx, n)
			cancel()
			if _, answered := errors.AsType[hookAnswer](notReady); answered {
				lastAnswer = notReady
			}
			if readyTimeout > 0 && !time.Now().Before(readyFrom.Add(readyTimeout)) {
				err := fmt.Errorf("its ready gates did not pass within %v: %w", readyTimeout, cmp.Or(notReady, errors.New("they passed after it")))
				if readyPauses && notReady != nil {
					return poll.Permanent{Err: &readyTimedOut{err: err, obs: gateAnswer(cmp.Or(lastAnswer, notReady))}}
				}
				return poll.Permanent{Err: readyFailure{err}}
			}
		}
		if readyCheck && notReady == nil {
			// The gates passed for the boot the node runs now, which may be another one: the
			// boot is judged again as the node reports it after them.
			before := st.GetBoot().GetBootId()
			if err := e.call(ctx, n.name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
				return conn.Status(ctx, &nodev1.StatusRequest{CheckHealth: true})
			})); err != nil {
				return unreachable{err}
			}
			if st.GetBoot().GetBootId() != before {
				notReady = errors.New("it booted again while its flavor checked it")
			}
		}
		boot := st.GetBoot()
		health := boot.GetHealth()
		switch settledUnhealthy := health.GetSettled() && !health.GetHealthy(); {
		case !settledUnhealthy:
			unhealthyFor.Reset()
		case boot.GetBootId() != unhealthyBoot:
			unhealthyFor.Reset()
			unhealthyBoot = boot.GetBootId()
		}
		switch {
		case t.before != "" && boot.GetBootId() == t.before:
			return errors.New("it did not reboot yet")
		case bytes.Equal(boot.GetFailed().GetRootHash(), t.root):
			fellBack = e.failed(n, boot)
			if err := e.mark(ctx, n, FellBack, "ensure-booted"); err != nil {
				fellBack = fmt.Errorf("%w; %w", fellBack, err)
			}
			return poll.Permanent{Err: fellBack}
		case t.before != "" && boot.GetBootId() == "":
			return errors.New("it reports no boot ID")
		case !bytes.Equal(boot.GetRunning().GetRootHash(), t.root):
			return fmt.Errorf("it runs %s", statusview.BootImageName(boot.GetRunning()))
		case !boot.GetBlessed():
			return errors.New("its boot was not found healthy yet")
		case health == nil:
			return errors.New("it reports no health of its boot")
		case !health.GetHealthy() && health.GetSettled():
			// The boot loader counts a boot that settled no more, and the node gave its flavor the
			// time a counted boot has, so waiting changes little. A check of a flavor may still
			// fail once, as when etcd answers late, so the boot must stay unhealthy for the grace
			// period. A boot that may be the one before ends no wait.
			if unhealthyFor.Holds() && t.before != "" {
				unhealthy = unhealthyError(n, t, health.GetError())
				return poll.Permanent{Err: unhealthy}
			}
			return fmt.Errorf("its boot settled and is not healthy: %s", health.GetError())
		case !health.GetHealthy():
			return fmt.Errorf("its boot is not healthy yet: %s", health.GetError())
		case !t.booted(boot):
			// A reboot into the image the node ran, without a boot ID before, is never found: the
			// boot before may still answer.
			return errors.New("it reported no boot ID before its reboot, so its boot cannot be told from the boot before")
		}
		if notReady != nil {
			// A gate's RETRY that asks for a look after the ready phase's deadline is looked at again
			// at the deadline, which then times the gates out, rather than once the wait's timeout
			// has run out: a phase that pauses on its timeout pauses the run.
			if l, later := errors.AsType[poll.Later](notReady); later && readyTimeout > 0 && !readyFrom.IsZero() {
				if left := time.Until(readyFrom.Add(readyTimeout)); l.After > left {
					return readyFailure{poll.Later{After: left, Err: notReady}}
				}
			}
			return readyFailure{notReady}
		}
		return nil
	}
	err := poll.Until(ctx, "", e.timeout(), e.poll(), func(ctx context.Context) error {
		err := look(ctx)
		e.sayState(n.name, err, &state)
		return err
	})
	switch {
	case fellBack != nil:
		return fellBack
	case unhealthy != nil:
		return unhealthy
	case err != nil:
		if rt, ok := errors.AsType[*readyTimedOut](err); ok {
			return rt
		}
		if _, ok := errors.AsType[readyFailure](err); ok {
			return e.releaseOnStop(ctx, n, fmt.Errorf("waiting for %s's ready gate: %w", n.name, err))
		}
		return e.releaseOnStop(ctx, n, fmt.Errorf("%s: waiting for %s to be found healthy: %w", n.name, t.image, err))
	}
	if n.uncounted {
		// The entry is blessed from the start, so the boot loader counts none of its boots: only
		// the node's check found this one healthy.
		e.say("%s: runs %s, found healthy; its boots are not counted", n.name, t.image)
		return nil
	}
	e.say("%s: runs %s, found healthy", n.name, t.image)
	return nil
}

// failed is the error of a node that fell back from the image it rebooted into, with what its
// boots logged: an upgrade's and a rollback's in their words, a reboot's otherwise. A node its
// policy held stays held, for an operator to look at.
func (e *Engine) failed(n *node, boot *nodev1.BootStatus) error {
	if e.req.Kind == KindUpgrade || e.req.Kind == KindRollback {
		return e.rolledBack(n, boot)
	}
	return fellBackError(n, fmt.Sprintf("%s: its boot of %s failed: it fell back to %s", n.name, statusview.BootImageName(boot.Failed), statusview.BootImageName(boot.Running)), boot)
}

// unhealthyError is the error of a node whose boot of the target's image settled without being
// found healthy, for why, with whether it stays held.
func unhealthyError(n *node, t bootTarget, why string) error {
	return n.stillHeld(fmt.Errorf("%s: its boot of %s settled and is not healthy: %s", n.name, t.image, why))
}

// fellBackError is the error msg says of a node whose boot failed, with whether it stays held and
// what its boots logged.
func fellBackError(n *node, msg string, boot *nodev1.BootStatus) error {
	if n.held && n.member() {
		msg += "; " + n.heldNote()
	}
	if len(boot.Journal) > 0 {
		msg += "; its boots logged:\n  " + strings.Join(boot.Journal, "\n  ")
	}
	return errors.New(msg)
}

// unreachable is the error of a look at a node that did not reach it.
type unreachable struct{ err error }

func (u unreachable) Error() string { return u.err.Error() }
func (u unreachable) Unwrap() error { return u.err }

// sayState prints a line of a wait for the node called name when the state a look found, err,
// differs from state, the one printed last, and keeps it in state. A look that did not reach the
// node is one state, whatever its error; one that ends the wait prints nothing, as its error says
// why.
func (e *Engine) sayState(name string, err error, state *string) {
	if _, ok := errors.AsType[poll.Permanent](err); err == nil || ok {
		return
	}
	line := strings.TrimPrefix(err.Error(), name+": ")
	now := line
	if u, ok := errors.AsType[unreachable](err); ok {
		now = "unreachable"
		line = "unreachable: " + flavor.Unnamed(name, u.err).Error()
	}
	if now == *state {
		return
	}
	*state = now
	e.say("%s: %s", name, line)
}
