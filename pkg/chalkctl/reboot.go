package chalkctl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/poll"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/statusview"
)

// rebooter reboots nodes one at a time for upgrade and node reboot: the node's flavor holds it
// (Kubernetes keeps etcd's quorum and drains it), it reboots, chalkctl waits for a healthy boot of
// the image it boots next, and the flavor releases it once it serves the flavor's cluster
// (Kubernetes uncordons it once its Node is Ready). The flavor acts through the cluster's
// coordinators, such as Kubernetes control planes.
type rebooter struct {
	a       *app
	cluster *cluster
	// reach reaches the nodes with the run's credentials, at the addresses --address gives.
	reach nodeSet
	// flags are the run's node flags, for its fence.
	flags flavor.NodeFlags
	rebootOptions
	// coordinators are the cluster's nodes that act for the others, which the flavors drain and
	// release nodes through.
	coordinators []string
	// skipFlavors recovers nodes through their core API without querying their flavor services.
	skipFlavors bool
	// fellBack builds the error for a node that fell back from its image, with what its boots
	// logged; nil uses the default message.
	fellBack func(n *rebootNode, boot *nodev1.BootStatus) error
	out      sync.Mutex
}

// rebootOptions are how a run holds and waits for the nodes it reboots, as its flags give it.
type rebootOptions struct {
	// flavorFlags are the values of the flavors' flags, by flavor, as their UpgradeFlags returned
	// them.
	flavorFlags                             map[string]any
	timeout, drainTimeout, poll, quorumWait time.Duration
	// grace is how long a node's boot may stay unhealthy after it settled before the wait for it
	// stops: a check of the flavors, such as etcd's or the kubelet's, may fail once while the
	// node serves.
	grace time.Duration
}

// rebootOptions are the options of a run whose wait for each node and each drain take timeout
// at most.
func (a *app) rebootOptions(flavorFlags map[string]any, timeout time.Duration) rebootOptions {
	grace := time.Minute
	if a.unhealthyGrace > 0 {
		grace = a.unhealthyGrace
	}
	return rebootOptions{flavorFlags: flavorFlags, timeout: timeout, drainTimeout: timeout, poll: a.poll(), quorumWait: min(timeout, time.Minute), grace: grace}
}

// rebootNode is a node the reboot step reboots, by its role in the cluster of its flavor.
type rebootNode struct {
	name string
	// role is the node's role in the cluster of its flavor; nil when its flavor has no Upgrade
	// hooks.
	role *upgradeRole
	// uncounted is set once a rollback staged its image on the node without tries, so systemd-boot
	// does not count its boots and none is found healthy.
	uncounted bool
	// held is set once the node's flavor held it before its reboot, so a node that falls back stays
	// held.
	held bool
}

// upgradeRole is a node's role in the cluster of its flavor, with the flavor's hooks.
type upgradeRole struct {
	u    flavor.Upgrade
	role sdkflavor.Role
}

// coordinator reports whether the node acts for the others in its flavor; false for no role.
func (r *upgradeRole) coordinator() bool { return r != nil && r.role.Coordinator }

// member reports whether the node serves the cluster of its flavor; false for no role.
func (r *upgradeRole) member() bool { return r != nil && r.role.Member }

// bootTarget is the boot the reboot step waits for: of the image named image in messages, whose
// store has the root hash root, and other than the boot of the ID before.
type bootTarget struct {
	image string
	root  []byte
	// before is the boot ID the node's status gave before its reboot, which a boot of the same
	// image is told from; empty for a node that booted already, as one an earlier run rebooted, or
	// whose chalkd cannot read the ID.
	before string
}

// bootOf is the boot target of the node's next boot into the image, as its status st gave the
// boot before.
func bootOf(image string, root []byte, st *nodev1.StatusResponse) bootTarget {
	return bootTarget{image: image, root: root, before: st.GetBoot().GetBootId()}
}

// booted reports whether the boot of a node's status is the one waited for: of the target's image,
// from an entry that is blessed, and, as far as the status tells, other than the boot before.
func (t bootTarget) booted(boot *nodev1.BootStatus) bool {
	return bytes.Equal(boot.GetRunning().GetRootHash(), t.root) && boot.GetBlessed() && (t.before == "" || boot.GetBootId() != t.before)
}

// reboot holds the node (unless hold is false), runs activate, reboots it into t and has release
// wait for the boot and release it. activate runs only once the node is held, so a refused hold, as
// when etcd would lose its quorum, leaves the image staged, which no reboot of the node boots
// meanwhile. A failed activation leaves it staged too and releases the node at once, unless the
// image boots next anyway.
func (b *rebooter) reboot(ctx context.Context, n *rebootNode, t bootTarget, hold bool, activate func() error) error {
	if hold {
		n.held = true
		if err := b.hooks(ctx, n, flavor.Upgrade.BeforeReboot); err != nil {
			return err
		}
	}
	if activate != nil {
		if err := activate(); err != nil {
			if !hold {
				return err
			}
			// An activation whose answer was lost, or that failed after its rename, may have made
			// the image boot next: released, the node would boot it at a reboot nothing holds it
			// for. It stays held then, and while its status cannot tell.
			if err := b.heldForActivation(ctx, n, t, err); err != nil {
				return err
			}
			if rerr := b.hooks(ctx, n, flavor.Upgrade.After); rerr != nil {
				return n.stillHeld(fmt.Errorf("%w; releasing it failed: %w", err, rerr))
			}
			n.held = false
			return err
		}
	}
	if err := b.reach.Call(ctx, n.name, func(conn *client.Conn) error {
		_, err := conn.Reboot(ctx, &nodev1.RebootRequest{})
		return err
	}); err != nil {
		return n.stillHeld(err)
	}
	b.Say("%s: rebooting into %s", n.name, t.image)
	return b.release(ctx, n, t, hold)
}

// heldForActivation is the error of a node whose activation failed with err and that stays held,
// since t's image boots next anyway or the status cannot tell; nil when the image does not boot
// next, so the node is released.
func (b *rebooter) heldForActivation(ctx context.Context, n *rebootNode, t bootTarget, err error) error {
	held := "it stays held"
	if n.role.member() {
		held = n.role.heldNote()
	}
	st, serr := b.reach.status(ctx, n.name)
	if serr != nil {
		return fmt.Errorf("%w; %s, as its status, which tells whether %s boots next, cannot be read: %w", err, held, t.image, serr)
	}
	if boot := st.GetBoot(); boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_ACTIVE && bytes.Equal(boot.GetStaged().GetRootHash(), t.root) {
		return fmt.Errorf("%w; %s boots next all the same, so %s: chalkctl node reboot %s boots it and releases the node", err, t.image, held, n.name)
	}
	return nil
}

// release waits until the node runs the target's image in another boot than the one before, its
// boot was found healthy, and it serves the cluster of its flavor again, then has its flavor
// release it, unless held is false. While the node is held, each error notes that it stays held.
func (b *rebooter) release(ctx context.Context, n *rebootNode, t bootTarget, held bool) error {
	n.held = held
	if err := b.waitHealthy(ctx, n, t); err != nil {
		return err
	}
	if !held {
		return nil
	}
	if err := b.hooks(ctx, n, flavor.Upgrade.After); err != nil {
		return n.stillHeld(err)
	}
	return nil
}

// heldNote says that a node stays held after an error, in the words of the flavor that holds it,
// such as "it stays cordoned", or as held by its flavor when it gives none.
func (r *upgradeRole) heldNote() string {
	if r == nil || r.role.Held == "" {
		return "it stays held by its flavor"
	}
	return "it stays " + r.role.Held
}

// stillHeld adds to err, when the node's flavor holds it, that it stays held and that the command
// run again waits for it and releases it.
func (n *rebootNode) stillHeld(err error) error {
	if n.held && n.role.member() {
		return fmt.Errorf("%w; %s; run the command again to wait for it and release it", err, n.role.heldNote())
	}
	return err
}

// waitHealthy waits for a healthy boot of t, other than the one before, that serves the node's
// flavor. It fails early when the node fell back or stayed settled and unhealthy for the grace
// period; without t.before only the timeout ends the wait, since the previous boot's chalkd may
// still answer.
func (b *rebooter) waitHealthy(ctx context.Context, n *rebootNode, t bootTarget) error {
	var fellBack, unhealthy error
	// checkHealth is set once a look found the boot the wait is for; only then is the node asked
	// to check its health, which runs the checks of its flavor.
	var checkHealth bool
	// unhealthyFor is the boot found settled and unhealthy for the grace period. A look that
	// reached no node changes nothing.
	unhealthyFor := poll.Sustained{Window: b.grace}
	// state is the wait's state the run printed last, so it prints a line when it changes.
	var state string
	look := func(ctx context.Context) error {
		var st *nodev1.StatusResponse
		var notReady error
		err := b.reach.Call(ctx, n.name, func(conn *client.Conn) error {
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
			if !checkHealth && t.booted(st.GetBoot()) {
				checkHealth = true
				if err := status(); err != nil {
					return err
				}
			}
			// The node checks this boot's health as its boot's health check does: blessed tells of
			// the entry, which an uncounted boot, as of an entry blessed before, finds blessed from
			// the start.
			if boot := st.GetBoot(); t.booted(boot) && boot.GetHealth().GetHealthy() {
				notReady = n.ready(ctx, conn)
			}
			return nil
		})
		if err != nil {
			return unreachable{err}
		}
		boot := st.GetBoot()
		health := boot.GetHealth()
		if settledUnhealthy := health.GetSettled() && !health.GetHealthy(); !settledUnhealthy {
			unhealthyFor.Reset()
		}
		switch {
		case t.before != "" && boot.GetBootId() == t.before:
			return errors.New("it did not reboot yet")
		case bytes.Equal(boot.GetFailed().GetRootHash(), t.root):
			fellBack = b.failed(n, boot)
			return poll.Permanent{Err: fellBack}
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
		}
		return notReady
	}
	err := poll.Until(ctx, "", b.timeout, b.poll, func(ctx context.Context) error {
		err := look(ctx)
		b.sayState(n.name, err, &state)
		return err
	})
	switch {
	case fellBack != nil:
		return fellBack
	case unhealthy != nil:
		return unhealthy
	case err != nil:
		return n.stillHeld(fmt.Errorf("%s: waiting for %s to be found healthy: %w", n.name, t.image, err))
	}
	if n.uncounted {
		// The entry is blessed from the start, so the boot loader counts none of its boots: only
		// the node's check found this one healthy.
		b.Say("%s: runs %s, found healthy; its boots are not counted", n.name, t.image)
		return nil
	}
	b.Say("%s: runs %s, found healthy", n.name, t.image)
	return nil
}

// failed is the error of a node that fell back from the image it rebooted into, as fellBack says
// it, with what its boots logged. A node its flavor held stays held, for an operator to look at.
func (b *rebooter) failed(n *rebootNode, boot *nodev1.BootStatus) error {
	if b.fellBack != nil {
		return b.fellBack(n, boot)
	}
	return fellBackError(n, fmt.Sprintf("%s: its boot of %s failed: it fell back to %s", n.name, statusview.BootImageName(boot.Failed), statusview.BootImageName(boot.Running)), boot)
}

// unhealthyError is the error of a node whose boot of the target's image settled without being
// found healthy, for why, with whether it stays held.
func unhealthyError(n *rebootNode, t bootTarget, why string) error {
	return n.stillHeld(fmt.Errorf("%s: its boot of %s settled and is not healthy: %s", n.name, t.image, why))
}

// fellBackError is the error msg says of a node whose boot failed, with whether it stays held and
// what its boots logged.
func fellBackError(n *rebootNode, msg string, boot *nodev1.BootStatus) error {
	if n.held && n.role.member() {
		msg += "; " + n.role.heldNote()
	}
	if len(boot.Journal) > 0 {
		msg += "; its boots logged:\n  " + strings.Join(boot.Journal, "\n  ")
	}
	return errors.New(msg)
}

// ready checks, on conn, that the node serves the cluster of its flavor again.
func (n *rebootNode) ready(ctx context.Context, conn *client.Conn) error {
	if n.role == nil {
		return nil
	}
	if err := n.role.u.Ready(ctx, conn, n.role.role); err != nil {
		return flavor.Named(n.name, err)
	}
	return nil
}

// noCoordinator is the error of the node's flavor when it needs a coordinator for the node, a
// member; nil when it does not.
func (n *rebootNode) noCoordinator() error {
	if !n.role.member() {
		return nil
	}
	return n.role.u.NoCoordinator(n.name)
}

// hooks runs a hook of the node's flavor, when it has Upgrade hooks.
func (b *rebooter) hooks(ctx context.Context, n *rebootNode, hook func(flavor.Upgrade, context.Context, flavor.Upgrading, string, sdkflavor.Role) error) error {
	if n.role == nil {
		return nil
	}
	return hook(n.role.u, ctx, b, n.name, n.role.role)
}

// Say prints a line of the run's progress, from any node's goroutine.
func (b *rebooter) Say(format string, args ...any) {
	b.out.Lock()
	defer b.out.Unlock()
	fmt.Fprintf(b.a.stdout, format+"\n", args...)
}

// probe reads what a node runs, its status and its role in the cluster of its flavor.
func (b *rebooter) probe(ctx context.Context, name string) (*nodev1.InfoResponse, *nodev1.StatusResponse, *upgradeRole, error) {
	var info *nodev1.InfoResponse
	var st *nodev1.StatusResponse
	var role *upgradeRole
	err := b.reach.Call(ctx, name, func(conn *client.Conn) error {
		i, err := conn.Info(ctx, &nodev1.InfoRequest{})
		if err != nil {
			return err
		}
		s, err := conn.Status(ctx, &nodev1.StatusRequest{})
		if err != nil {
			return err
		}
		if !b.skipFlavors {
			if role, err = b.readRole(ctx, conn, i.GetFlavor()); err != nil {
				return err
			}
		}
		info, st = i, s
		return nil
	})
	return info, st, role, err
}

// nodeNames are the cluster's nodes: the inventory's, or without one those --address names.
func (b *rebooter) nodeNames() []string { return b.reach.names() }

// findCoordinators collects the nodes that act for the others, which drain nodes and keep their
// cluster's quorum: probed nodes that report the role and those the inventory lists, so every
// node's role is read, also of nodes the run leaves alone. Loading the inventory read every node's
// files already, so a node whose files are broken stops every command, and this adds only a node
// whose files hold the same document twice. Without an inventory, the --address nodes the run
// leaves alone are probed too. With no coordinator, a held node that its flavor holds through one
// stops the run.
func (b *rebooter) findCoordinators(ctx context.Context, probed map[string]bool, held []*rebootNode) error {
	for _, name := range b.nodeNames() {
		if _, ok := probed[name]; b.cluster.Partial() && !ok {
			_, _, role, err := b.probe(ctx, name)
			if err != nil {
				return err
			}
			probed[name] = role.coordinator()
		}
		listed, err := b.cluster.declaredCoordinator(name)
		if err != nil {
			return err
		}
		if probed[name] || listed {
			b.coordinators = append(b.coordinators, name)
		}
	}
	if len(b.coordinators) == 0 {
		for _, n := range held {
			if err := n.noCoordinator(); err != nil {
				return err
			}
		}
	}
	return nil
}

var _ flavor.Upgrading = (*rebooter)(nil)

func (b *rebooter) Flags(flavor string) any     { return b.flavorFlags[flavor] }
func (b *rebooter) DrainTimeout() time.Duration { return b.drainTimeout }
func (b *rebooter) QuorumWait() time.Duration   { return b.quorumWait }
func (b *rebooter) Poll() time.Duration         { return b.poll }

// ViaCoordinators calls fn on a coordinator: the node itself first when it is one, then the
// others, moving on past those whose error next accepts.
func (b *rebooter) ViaCoordinators(ctx context.Context, prefer string, next func(error) bool, fn func(conn *client.Conn) error) error {
	names := slices.Clone(b.coordinators)
	if i := slices.Index(names, prefer); i > 0 {
		names = append([]string{prefer}, slices.Delete(names, i, i+1)...)
	}
	if len(names) == 0 {
		return flavor.ErrNoCoordinator
	}
	_, err := b.reach.ViaFirst(ctx, names, next, fn)
	return err
}

type nodeRebootFlags struct {
	node    nodeFlags
	pin     pinFlags
	noDrain bool
	flavors map[string]any
	timeout time.Duration
}

func (a *app) nodeRebootCommand() *cobra.Command {
	f := nodeRebootFlags{flavors: map[string]any{}}
	cmd := a.command(&cobra.Command{
		Use:         "reboot <node>",
		Short:       "Reboot a node, held by its flavor, and wait until it is healthy again",
		Long:        nodeRebootLong,
		Example:     nodeRebootExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.Operator}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeReboot(ctx, f, pos[0]) })
	cli.Details(cmd, nodeRebootDetails)
	fs := cmd.Flags()
	f.node.RegisterClient(fs)
	f.node.RegisterRuns(fs)
	f.pin.register(fs)
	fs.BoolVar(&f.noDrain, "no-drain", false, "reboot the node without its flavor holding it before and releasing it after, such as without draining a Kubernetes node")
	fs.DurationVar(&f.timeout, "timeout", 30*time.Minute, "how long to wait for the node to come back healthy and for its drain")
	for _, p := range a.flavors {
		if u, ok := p.(flavor.UpgradeFlags); ok {
			f.flavors[p.Flavor().Name()] = u.UpgradeFlags(fs)
		}
	}
	return cmd
}

// nodeReboot reboots an installed node through the reboot step upgrade runs, into the image it
// boots next: the one an upgrade or a rollback activated, or else the one it runs. A node in
// maintenance mode, reached with --fingerprint or --insecure, reboots without more.
func (a *app) nodeReboot(ctx context.Context, f nodeRebootFlags, name string) error {
	if f.timeout <= 0 {
		return cli.Usagef("--timeout must be positive")
	}
	s, err := a.reach(ctx, f.node, name, true)
	if err != nil {
		return err
	}
	if f.pin.set() {
		t, err := s.target(name)
		if err != nil {
			return err
		}
		conn, err := dialEither(t, f.pin)
		if err != nil {
			return err
		}
		defer conn.Close()
		if _, err := conn.Reboot(ctx, &nodev1.RebootRequest{}); err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "%s reboots\n", t.name)
		return nil
	}
	c := s.cluster
	// Below the operator role the node refuses the drain or the reboot, naming the role.
	b := &rebooter{a: a, cluster: c, reach: s, rebootOptions: a.rebootOptions(f.flavors, f.timeout)}
	if err := c.node(name); err != nil {
		return err
	}
	// The node's boot and role are read under the run lock.
	ctx, fz, err := a.runFence(ctx, s, f.node.NodeFlags, "node reboot")
	if err != nil {
		return err
	}
	defer fz.Close()
	_, st, role, err := b.probe(ctx, name)
	if err != nil {
		return err
	}
	boot := st.GetBoot()
	if boot.GetError() != "" {
		return fmt.Errorf("%s: its boot is unknown: %s", name, boot.GetError())
	}
	next := boot.GetRunning()
	if boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_ACTIVE {
		next = boot.GetStaged()
	}
	n := &rebootNode{name: name, role: role}
	if !f.noDrain {
		if err := b.findCoordinators(ctx, map[string]bool{name: role.coordinator()}, []*rebootNode{n}); err != nil {
			return err
		}
	}
	return b.reboot(ctx, n, bootOf(statusview.BootImageName(next), next.GetRootHash(), st), !f.noDrain, nil)
}

// readRole reads the node's role in the cluster of its flavor, the one named, as its SDK flavor
// observes it; nil when the flavor has no Upgrade hooks, the zero role when its SDK flavor has no
// Roles.
func (b *rebooter) readRole(ctx context.Context, conn *client.Conn, name string) (*upgradeRole, error) {
	p, _ := pluginOf[flavor.Plugin](b.a.flavors, name)
	u, ok := p.(flavor.Upgrade)
	if !ok {
		return nil, nil
	}
	r, ok := p.Flavor().(sdkflavor.Roles)
	if !ok {
		return &upgradeRole{u: u}, nil
	}
	role, err := r.ObservedRole(ctx, conn)
	if err != nil {
		return nil, err
	}
	return &upgradeRole{u, role}, nil
}

// unreachable is the error of a look at a node that did not reach it.
type unreachable struct{ err error }

func (u unreachable) Error() string { return u.err.Error() }
func (u unreachable) Unwrap() error { return u.err }

// sayState prints a line of a wait for the node called name when the state a look found, err,
// differs from state, the one printed last, and keeps it in state. A look that did not reach the
// node is one state, whatever its error; one that ends the wait prints nothing, as its error
// says why.
func (b *rebooter) sayState(name string, err error, state *string) {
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
	b.Say("%s: %s", name, line)
}
