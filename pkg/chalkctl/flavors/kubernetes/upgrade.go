package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/pflag"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/poll"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/strs"
)

// UpgradeRole reads the node's part in its cluster: a control plane coordinates, and a node that
// is part of the cluster, so its Node exists, is a member.
func (p *Plugin) UpgradeRole(ctx context.Context, conn *client.Conn) (flavor.UpgradeRole, error) {
	k, err := sdkkubernetes.Status(ctx, conn)
	if err != nil {
		return flavor.UpgradeRole{}, err
	}
	return flavor.UpgradeRole{Coordinator: k.Kind == k8s.KindControlPlane, Member: inCluster(k), Held: "cordoned"}, nil
}

// ListedCoordinator reports whether the inventory lists the node as a control plane.
func (p *Plugin) ListedCoordinator(c flavor.Cluster, name string) (bool, error) {
	kind, err := kindOf(c, name)
	return kind == k8s.KindControlPlane, err
}

// NoCoordinator says that the node is drained through a control plane, which the cluster lacks.
func (p *Plugin) NoCoordinator(name string) error {
	return fmt.Errorf("%s is drained through a control plane, but the cluster has none to ask; pass --inventory, or give a control plane's address with --address", name)
}

// viaControlPlanes calls fn on a control plane as u.ViaCoordinators does, and names the control
// planes when the cluster has none.
func viaControlPlanes(ctx context.Context, u flavor.Upgrading, prefer string, next func(error) bool, fn func(conn *client.Conn) error) error {
	err := u.ViaCoordinators(ctx, prefer, next, fn)
	if errors.Is(err, flavor.ErrNoCoordinator) {
		return errors.New("the cluster has no control-plane node to ask; pass --inventory")
	}
	return err
}

// upgradeFlags are the Kubernetes flavor's flags of chalkctl upgrade and chalkctl node reboot.
type upgradeFlags struct {
	allowDowntime, deleteEmptyDir bool
}

// UpgradeFlags registers --allow-downtime and --delete-emptydir-data of upgrade and node reboot.
func (p *Plugin) UpgradeFlags(fs *pflag.FlagSet) any {
	f := &upgradeFlags{}
	fs.BoolVar(&f.allowDowntime, "allow-downtime", false, "reboot a control plane of a cluster with one or two, whose etcd loses its quorum and API server is down while it reboots")
	fs.BoolVar(&f.deleteEmptyDir, "delete-emptydir-data", false, "evict pods with emptyDir volumes too, deleting their data")
	return f
}

// flagsOf are the run's values of the flavor's flags of type T, their defaults when the run has
// none.
func flagsOf[T any](u flavor.Upgrading) T {
	if f, ok := u.Flags(imageflavor.Kubernetes).(*T); ok {
		return *f
	}
	var zero T
	return zero
}

// BeforeReboot waits for etcd to keep its quorum while a control plane reboots, then drains a node
// of the cluster.
func (p *Plugin) BeforeReboot(ctx context.Context, u flavor.Upgrading, name string, role flavor.UpgradeRole) error {
	if role.Coordinator {
		if err := quorum(ctx, u, flagsOf[upgradeFlags](u).allowDowntime, name, true); err != nil {
			return err
		}
	}
	if role.Member {
		return drain(ctx, u, flagsOf[upgradeFlags](u).deleteEmptyDir, name)
	}
	return nil
}

// Ready checks that the Node of a node of the cluster is Ready.
func (p *Plugin) Ready(ctx context.Context, conn *client.Conn, role flavor.UpgradeRole) error {
	if !role.Member {
		return nil
	}
	k, err := sdkkubernetes.Status(ctx, conn)
	if err != nil {
		return err
	}
	if k.GetNodeReady() != "True" {
		return fmt.Errorf("its Node is not Ready: %s", k.GetNodeReady())
	}
	return nil
}

// After uncordons a node of the cluster, when the upgrade cordoned it.
func (p *Plugin) After(ctx context.Context, u flavor.Upgrading, name string, role flavor.UpgradeRole) error {
	if !role.Member {
		return nil
	}
	return uncordon(ctx, u, name)
}

// quorum checks that etcd keeps its quorum while the control plane reboots or, with reboot false,
// restarts its API server: its other voters must be healthy and enough. With one or two voters they
// never are, which only --allow-downtime accepts. The check is retried for a while, as etcd may
// need a moment after the previous control plane came back.
func quorum(ctx context.Context, u flavor.Upgrading, allowDowntime bool, name string, reboot bool) error {
	return poll.Until(ctx, "", u.QuorumWait(), u.Poll(), func(ctx context.Context) error { return quorumOnce(ctx, u, allowDowntime, name, reboot) })
}

// quorumOnce checks the quorum once. A reboot keeps every voter, so the quorum counts them all,
// the rebooting one included; etcd.CheckQuorum counts a removal's quorum over the voters left.
// With 4 voters a reboot needs 3 healthy others, a removal 2.
func quorumOnce(ctx context.Context, u flavor.Upgrading, allowDowntime bool, name string, reboot bool) error {
	var resp *kubernetesv1.EtcdMembersResponse
	err := viaControlPlanes(ctx, u, name, sdkkubernetes.TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.EtcdMembersResponse, error) {
		return sdkkubernetes.Client(conn).EtcdMembers(ctx, &kubernetesv1.EtcdMembersRequest{})
	}))
	if err != nil {
		return fmt.Errorf("etcd's members: %w", err)
	}
	voters, healthy, own := 0, 0, false
	for _, m := range resp.Members {
		switch {
		case m.Learner:
			return fmt.Errorf("etcd member %s is a learner yet; upgrade once it joined", m.Name)
		case m.Name == name:
			own = true
		case m.Unhealthy == "":
			healthy++
		}
		voters++
	}
	quorum := voters/2 + 1
	switch {
	case !own:
		// A control plane that is no etcd member takes nothing of etcd down.
		return nil
	case voters-1 < quorum && !allowDowntime && reboot:
		return poll.Permanent{Err: fmt.Errorf("etcd has %s, and without %s fewer than the %d its quorum needs: it and the API server are down while %s reboots; pass --allow-downtime to accept that", strs.Count(voters, "voter"), name, quorum, name)}
	case voters-1 < quorum && !allowDowntime:
		others := "no other control plane"
		if voters > 1 {
			others = strs.Count(voters-1, "other control plane")
		}
		return poll.Permanent{Err: fmt.Errorf("the API server of %s restarts, and with %s the cluster's API may be unavailable meanwhile; pass --allow-downtime to accept that", name, others)}
	case voters-1 < quorum:
		return nil
	case healthy < quorum:
		return fmt.Errorf("without %s etcd has %s of %d, fewer than the %d its quorum needs", name, strs.Count(healthy, "healthy voter"), voters, quorum)
	}
	return nil
}

// drainElsewhere reports whether a drain that failed so may be run on another control plane: not
// after it timed out, when the node's pods may still be stopping and another drain would only
// wait as long again.
func drainElsewhere(err error) bool {
	return connect.CodeOf(err) != connect.CodeDeadlineExceeded && sdkkubernetes.TryNextControlPlane(err)
}

// drain cordons a node of the cluster and evicts its pods.
func drain(ctx context.Context, u flavor.Upgrading, deleteEmptyDir bool, name string) error {
	var resp *kubernetesv1.DrainNodeResponse
	err := viaControlPlanes(ctx, u, name, drainElsewhere, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.DrainNodeResponse, error) {
		return sdkkubernetes.Client(conn).DrainNode(client.Unbounded(ctx), &kubernetesv1.DrainNodeRequest{Node: name, TimeoutSeconds: uint32(u.DrainTimeout() / time.Second), DeleteEmptydirData: deleteEmptyDir})
	}))
	if err != nil {
		return fmt.Errorf("drain %s: %w", name, err)
	}
	cordon := "cordoned"
	if !resp.Marked {
		cordon = "was cordoned before and stays so"
	}
	u.Say("%s: %s, evicted %s, kept %d", name, cordon, strs.Count(len(resp.Evicted), "pod"), len(resp.Kept)+len(resp.Unmanaged))
	if len(resp.Unmanaged) > 0 {
		u.Say("%s: keeps pods without a controller: %s; nothing starts them elsewhere, and they are deleted for good if the node stays down longer than their tolerations allow", name, strings.Join(resp.Unmanaged, ", "))
	}
	return nil
}

// uncordon makes a node of the cluster schedulable again, when the upgrade cordoned it.
func uncordon(ctx context.Context, u flavor.Upgrading, name string) error {
	var resp *kubernetesv1.UncordonNodeResponse
	err := viaControlPlanes(ctx, u, name, sdkkubernetes.TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.UncordonNodeResponse, error) {
		return sdkkubernetes.Client(conn).UncordonNode(ctx, &kubernetesv1.UncordonNodeRequest{Node: name})
	}))
	if err != nil {
		return fmt.Errorf("uncordon %s: %w", name, err)
	}
	if resp.Uncordoned {
		u.Say("%s: uncordoned", name)
	}
	return nil
}

// inCluster reports whether a node is part of a cluster, so its Node exists.
func inCluster(k *kubernetesv1.StatusResponse) bool {
	switch k.GetPhase() {
	case kubernetesv1.Phase_PHASE_BOOTSTRAPPED, kubernetesv1.Phase_PHASE_JOINED:
		return true
	}
	return false
}
