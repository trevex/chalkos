package chalkctl

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/anypb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/poll"
	"github.com/trevex/chalkos/pkg/sdk"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// rolloutTrial is how long an ordered delivery keeps a coordinator's config on trial without
// --try: long enough for its components to pull their images and start, which Delivered waits for.
const rolloutTrial = 10 * time.Minute

// applyStep is how far config apply takes the nodes, as --until names it.
type applyStep string

const (
	// untilDeliver delivers the config to the first node that does not run it, on trial, and leaves
	// the trial open for config confirm.
	untilDeliver applyStep = "deliver"
	// untilConfirm delivers the config to every node and confirms each trial.
	untilConfirm applyStep = "confirm"
)

// rolloutBase is what config apply's ordered delivery, and upgrade's checks of the versions a
// flavor bounds, need of a run: its output, the cluster's nodes and coordinators, the nodes' roles
// in the cluster of a Rollout flavor, and the flavor.Upgrading the Rollout hooks get.
type rolloutBase struct {
	a       *app
	cluster *cluster
	reach   nodeSet
	// flavorFlags are the values of the Rollout flavors' flags, by flavor.
	flavorFlags  map[string]any
	coordinators []string
	out          *printer
}

// rolloutRole is a node's role in the cluster of its flavor, a Rollout flavor's.
type rolloutRole struct {
	flavor string
	role   sdkflavor.Role
}

func (r *rolloutRole) coordinator() bool { return r != nil && r.role.Coordinator }

var _ flavor.Upgrading = (*rolloutBase)(nil)

func (b *rolloutBase) Say(format string, args ...any) { b.out.say(format, args...) }
func (b *rolloutBase) Flags(flavor string) any        { return b.flavorFlags[flavor] }
func (b *rolloutBase) QuorumWait() time.Duration      { return rolloutQuorumWait }
func (b *rolloutBase) Poll() time.Duration            { return b.a.poll() }

// ViaCoordinators calls fn on a coordinator: the node itself first when it is one, then the
// others, moving on past those whose error next accepts.
func (b *rolloutBase) ViaCoordinators(ctx context.Context, prefer string, next func(error) bool, fn func(conn *client.Conn) error) error {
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

// readRole reads the node's role in the cluster of its flavor, called name, as its SDK flavor
// observes it; nil when the flavor is no Rollout, the zero role when its SDK flavor has no Roles.
func (b *rolloutBase) readRole(ctx context.Context, conn *client.Conn, name string) (*rolloutRole, error) {
	p, ok := pluginOf[flavor.Plugin](b.a.flavors, name)
	if _, rollout := p.(flavor.Rollout); !ok || !rollout {
		return nil, nil
	}
	r, ok := p.Flavor().(sdkflavor.Roles)
	if !ok {
		return &rolloutRole{flavor: name}, nil
	}
	role, err := r.ObservedRole(ctx, conn)
	if err != nil {
		return nil, err
	}
	return &rolloutRole{name, role}, nil
}

// findCoordinators collects the nodes that act for the others: probed nodes that report the role
// and those the inventory declares; on a partial cluster the nodes the run leaves alone are asked
// too.
func (b *rolloutBase) findCoordinators(ctx context.Context, probed map[string]bool) error {
	for _, name := range b.reach.names() {
		if _, ok := probed[name]; b.cluster.Partial() && !ok {
			var role *rolloutRole
			if err := b.reach.Call(ctx, name, func(conn *client.Conn) error {
				info, err := conn.Info(ctx, &nodev1.InfoRequest{})
				if err != nil {
					return err
				}
				role, err = b.readRole(ctx, conn, info.GetFlavor())
				return err
			}); err != nil {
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
	return nil
}

// configRollout delivers the inventory's config node by node and stops at the first failure. When
// the config changes a version a flavor bounds, such as the Kubernetes API server's, the flavor
// checks the versions its nodes run, then coordinators go first, one at a time, each held and on
// trial until the flavor finds it serving. No node reboots. Nodes that run the config already are
// left alone, so a rerun continues.
type configRollout struct {
	*rolloutBase
	f applyConfigFlags
	// ordered are the flavors whose bounded versions the config changes; none for a run that
	// delivers node by node in the order given.
	ordered []flavor.Rollout
	// nodes are the run's nodes by name.
	nodes map[string]*rolloutNode
}

// rolloutNode is a node of a run with what the run read of it before it delivered anything.
type rolloutNode struct {
	name string
	// role is its role in the cluster of its flavor, read once the delivery is ordered.
	role *rolloutRole
	// flavor is the flavor of the image it runs, as its Info names it.
	flavor string
	// version is the version of the config the run delivers it, and runs the version it runs.
	version, runs string
}

// deliverToNodes delivers the inventory's config to the nodes named, as configRollout does.
func (a *app) deliverToNodes(ctx context.Context, f applyConfigFlags, names []string) error {
	s, err := a.reach(ctx, f.node, soleNode(names), false)
	if err != nil {
		return err
	}
	r := &configRollout{
		rolloutBase: &rolloutBase{a: a, cluster: s.cluster, reach: s, flavorFlags: f.rollout, out: &printer{w: a.stdout}},
		f:           f,
		nodes:       map[string]*rolloutNode{},
	}
	// The plan reads the nodes' versions, runs and trials under the run lock.
	ctx, fz, err := a.runFence(ctx, s, f.node.NodeFlags, "config apply")
	if err != nil {
		return err
	}
	defer fz.Close()
	if err := r.plan(ctx, names); err != nil {
		return err
	}
	order := names
	if len(r.ordered) > 0 {
		order = r.order()
	}
	for _, name := range order {
		delivered, err := r.node(ctx, r.nodes[name])
		if err != nil {
			r.summary(ctx)
			return err
		}
		if delivered && f.until == untilDeliver {
			return nil
		}
	}
	return nil
}

// plan reads, before anything is delivered, each node's flavor and, for several nodes, its status,
// and checks its config against its image. Only when a Rollout flavor reports a version change does
// it read the nodes' roles, and the flavors check the versions their clusters' nodes run.
func (r *configRollout) plan(ctx context.Context, names []string) error {
	for _, name := range names {
		if err := r.cluster.node(name); err != nil {
			return err
		}
		n := &rolloutNode{name: name}
		t, err := r.reach.target(name)
		if err != nil {
			return err
		}
		if err := callNode(t, func(conn *client.Conn) error {
			info, err := conn.Info(ctx, &nodev1.InfoRequest{})
			if err != nil {
				return err
			}
			n.flavor = info.GetFlavor()
			// Several nodes are checked before the first gets anything; one node is checked by its
			// delivery, as before.
			if len(names) > 1 {
				st, err := conn.Status(ctx, &nodev1.StatusRequest{})
				if err != nil {
					return err
				}
				if err := trialOpen(name, st); err != nil {
					return err
				}
				ct, err := sdk.NodeContract(ctx, conn, r.cluster.flavors, name)
				if err != nil {
					return err
				}
				d, _, err := r.cluster.deliveryFor(ctx, name, ct)
				if err != nil {
					return err
				}
				n.version, n.runs = d.Version, st.ConfigVersion
			}
			return r.changes(ctx, conn, n)
		}); err != nil {
			return err
		}
		r.nodes[name] = n
	}
	if len(r.ordered) == 0 {
		return nil
	}
	if r.f.payloads() {
		return fmt.Errorf("the config changes versions the cluster orders its nodes by, so the nodes that act for the others get it on trial, which %s does not go with; deliver it apart", r.f.payloadFlags)
	}
	probed := map[string]bool{}
	for _, name := range names {
		n := r.nodes[name]
		if err := r.reach.Call(ctx, name, func(conn *client.Conn) (err error) {
			n.role, err = r.readRole(ctx, conn, n.flavor)
			return err
		}); err != nil {
			return err
		}
		probed[name] = n.role.coordinator()
	}
	for _, f := range r.ordered {
		if err := f.CheckConfig(r, r.cluster, names, r.readVersions(ctx, f)); err != nil {
			return err
		}
	}
	return r.findCoordinators(ctx, probed)
}

// changes asks the node's flavor, when it is a Rollout, whether the inventory's config changes the
// versions it bounds against the config the node runs, which it reads on conn, says what it
// changes, and adds the flavor to the run's ordered ones when it finds a change.
func (r *configRollout) changes(ctx context.Context, conn *client.Conn, n *rolloutNode) error {
	f, ok := pluginOf[flavor.Rollout](r.a.flavors, n.flavor)
	if !ok {
		return nil
	}
	running, err := slotConfig(ctx, conn, false)
	if err != nil {
		return err
	}
	change, err := f.Changes(r.cluster, n.name, running)
	if err != nil || change == "" {
		return err
	}
	r.Say("%s: the config changes %s", n.name, change)
	if !slices.Contains(r.ordered, f) {
		r.ordered = append(r.ordered, f)
	}
	return nil
}

// order is the order of an ordered run: the coordinators by name, then the other nodes by name.
func (r *configRollout) order() []string {
	return coordinatorsFirst(slices.Sorted(maps.Keys(r.nodes)), func(name string) bool { return r.coordinator(r.nodes[name]) })
}

// node delivers the config to the node and reports whether it did. A node that runs it already gets
// nothing, but in an ordered run a coordinator is then checked as if delivered, so a rerun
// continues once it serves its cluster. An ordered run's coordinator is held and gets the config on
// trial.
func (r *configRollout) node(ctx context.Context, n *rolloutNode) (bool, error) {
	t, err := r.reach.target(n.name)
	if err != nil {
		return false, err
	}
	coordinator := r.coordinator(n)
	if n.runs != "" && n.runs == n.version {
		r.Say("%s runs config %s already", n.name, n.version)
		if coordinator {
			return false, r.a.waitDelivered(ctx, t, time.Now().Add(rolloutTrial))
		}
		return false, nil
	}
	f := r.f
	if coordinator {
		for _, o := range r.ordered {
			if err := o.BeforeDelivery(ctx, r, n.name, n.roleIn(o)); err != nil {
				return false, err
			}
		}
	}
	if (coordinator || f.until == untilDeliver) && f.try == 0 {
		f.try = rolloutTrial
	}
	f.noConfirm = f.noConfirm || f.until == untilDeliver
	return true, r.a.deliverConfig(ctx, f, t)
}

// readVersions reads, for the Rollout flavor f, the versions the nodes it names run, as
// flavor.ReadVersions describes: only the nodes the flavor names are reached, and a node chalkctl
// cannot reach is given with the error to f alone.
func (b *rolloutBase) readVersions(ctx context.Context, f flavor.Rollout) flavor.ReadVersions {
	return func(names []string) []flavor.NodeVersions {
		if names == nil {
			names = b.reach.names()
		}
		var all []flavor.NodeVersions
		for _, name := range names {
			var v *flavor.NodeVersions
			err := b.reach.Call(ctx, name, func(conn *client.Conn) error {
				info, err := conn.Info(ctx, &nodev1.InfoRequest{})
				if err != nil {
					return err
				}
				if u, ok := pluginOf[flavor.Rollout](b.a.flavors, info.GetFlavor()); ok && u == f {
					versions, err := f.Versions(ctx, conn)
					v = &flavor.NodeVersions{Name: name, Versions: versions, Err: err}
				}
				return nil
			})
			switch {
			case err != nil:
				all = append(all, flavor.NodeVersions{Name: name, Err: err})
			case v != nil:
				all = append(all, *v)
			}
		}
		return all
	}
}

// summary prints which nodes run which versions, as the ordered flavors say it, once a run stopped.
func (r *configRollout) summary(ctx context.Context) {
	for _, f := range r.ordered {
		for _, line := range f.Summary(r.cluster, r.readVersions(ctx, f)) {
			r.Say("%s", line)
		}
	}
}

// checkImages has the Rollout flavors refuse images whose versions would break their bounds
// against what the nodes of their clusters run, before any node is sent its image. A flavor reads
// the nodes' versions only when an image concerns a node of its cluster.
func (r *upgradeRun) checkImages(ctx context.Context) error {
	if r.recovery {
		return nil
	}
	flavors := hooks[flavor.Rollout](r.base.a.flavors)
	images := map[string]*anypb.Any{}
	for name, img := range r.images {
		if facts := img.Facts(); facts != nil {
			images[name] = facts
		}
	}
	for _, f := range flavors {
		if err := f.CheckImages(r.base.cluster, images, r.base.readVersions(ctx, f)); err != nil {
			return err
		}
	}
	return nil
}

// waitDelivered waits until until for the node's Rollout flavor to find it serving its cluster
// with its config, reading the flavor again over a new connection on each attempt, so a node whose
// config restarts its network is asked again.
func (a *app) waitDelivered(ctx context.Context, t *target, until time.Time) error {
	said := false
	var last error
	err := poll.Until(ctx, "", time.Until(until), a.poll(), func(ctx context.Context) error {
		// An attempt ends with the wait, so a flavor whose service does not answer holds the trial
		// no longer than its deadline.
		ctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		err := callNode(t, func(conn *client.Conn) error {
			info, err := conn.Info(ctx, &nodev1.InfoRequest{})
			if err != nil {
				return err
			}
			f, ok := pluginOf[flavor.Rollout](a.flavors, info.GetFlavor())
			if !ok {
				return nil
			}
			if !said {
				fmt.Fprintf(a.stdout, "%s: waiting for %s to serve with the config\n", t.name, info.GetFlavor())
				said = true
			}
			return f.Delivered(ctx, conn)
		})
		// An attempt the deadline cut short says less than the one before it.
		if err != nil && (last == nil || connect.CodeOf(err) != connect.CodeDeadlineExceeded) {
			last = err
		}
		return err
	})
	if err != nil && ctx.Err() == nil {
		return cmp.Or(last, err)
	}
	return err
}

// rollbackTrial rolls the node's config on trial back to config previous at once, after failure,
// rather than at the trial's deadline. When the rollback fails, it waits for the node to roll the
// config back by itself, as trialRolledBack does.
func (a *app) rollbackTrial(ctx context.Context, t *target, version, previous string, deadline time.Time, failure error) error {
	err := callNode(t, func(conn *client.Conn) error {
		_, err := conn.RollbackConfig(client.Unbounded(ctx), &nodev1.RollbackConfigRequest{Version: previous})
		return err
	})
	if err != nil {
		fmt.Fprintf(a.stderr, "chalkctl: warning: rolling config %s back failed: %v; waiting for the trial's deadline\n", version, err)
		return a.trialRolledBack(ctx, t, version, previous, deadline, failure)
	}
	fmt.Fprintf(a.stdout, "%s runs config %s again: config %s was rolled back\n", t.name, previous, version)
	return failure
}

// coordinator reports whether the node acts for the others in the cluster of a flavor that orders
// the run; a node that does so in another flavor's cluster only goes with the other nodes.
func (r *configRollout) coordinator(n *rolloutNode) bool {
	return slices.ContainsFunc(r.ordered, func(f flavor.Rollout) bool { return n.roleIn(f).Coordinator })
}

// roleIn is the node's role in the cluster of the Rollout flavor f; none when the node runs
// another flavor or its flavor reads no role.
func (n *rolloutNode) roleIn(f flavor.Rollout) sdkflavor.Role {
	p, ok := f.(flavor.Plugin)
	if n.role == nil || !ok || n.role.flavor != p.Flavor().Name() {
		return sdkflavor.Role{}
	}
	return n.role.role
}

// checkChanges refuses an upgrade whose config changes a version a Rollout flavor bounds, against
// the config the node runs: config apply delivers such a change in the order the flavor needs, an
// upgrade does not. A run that withholds config delivers none, and a node that refuses to show its
// config has the run withhold it.
func (r *upgradeRun) checkChanges(ctx context.Context) error {
	if r.recovery {
		return nil
	}
	flavors := hooks[flavor.Rollout](r.base.a.flavors)
	if len(flavors) == 0 {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(r.images)) {
		if r.e.Delivery(name) == nil {
			continue
		}
		var running config.Redacted
		denied := false
		if err := r.base.reach.Call(ctx, name, func(conn *client.Conn) error {
			var err error
			running, err = slotConfig(ctx, conn, false)
			if connect.CodeOf(err) == connect.CodePermissionDenied {
				denied = true
				return nil
			}
			return err
		}); err != nil {
			return err
		}
		if denied {
			r.withholdDenied(name)
			return nil
		}
		for _, f := range flavors {
			change, err := f.Changes(r.base.cluster, name, running)
			if err != nil {
				return err
			}
			if change != "" {
				return fmt.Errorf("%s: the inventory's config changes %s, which an upgrade does not deliver; deliver the config with chalkctl config apply first, which orders the nodes for it, then upgrade", name, change)
			}
		}
	}
	return nil
}
