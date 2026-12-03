package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/spf13/pflag"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/poll"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/strs"
)

// viaControlPlanes calls fn on a control plane as u.ViaCoordinators does, and names the control
// planes when the cluster has none.
func viaControlPlanes(ctx context.Context, u flavor.Upgrading, prefer string, next func(error) bool, fn func(conn *client.Conn) error) error {
	err := u.ViaCoordinators(ctx, prefer, next, fn)
	if errors.Is(err, flavor.ErrNoCoordinator) {
		return errors.New("the cluster has no control-plane node to ask; pass --inventory")
	}
	return err
}

// UpgradeOptions registers --allow-downtime and --delete-emptydir-data of upgrade and node
// reboot, as the SDK policy's options allowDowntime and deleteEmptydirData.
func (p *Plugin) UpgradeOptions(fs *pflag.FlagSet) func() map[string]string {
	var allowDowntime, deleteEmptyDir bool
	fs.BoolVar(&allowDowntime, "allow-downtime", false, "reboot a control plane of a cluster with one or two, whose etcd loses its quorum and API server is down while it reboots")
	fs.BoolVar(&deleteEmptyDir, "delete-emptydir-data", false, "evict pods with emptyDir volumes too, deleting their data")
	return func() map[string]string {
		return map[string]string{"allowDowntime": strconv.FormatBool(allowDowntime), "deleteEmptydirData": strconv.FormatBool(deleteEmptyDir)}
	}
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

// quorum checks that etcd keeps its quorum while the control plane restarts its API server: its
// other voters must be healthy and enough. With one or two voters they never are, which only
// --allow-downtime accepts. The check is retried for a while, as etcd may need a moment after the
// previous control plane came back.
func quorum(ctx context.Context, u flavor.Upgrading, allowDowntime bool, name string) error {
	return poll.Until(ctx, "", u.QuorumWait(), u.Poll(), func(ctx context.Context) error { return quorumOnce(ctx, u, allowDowntime, name) })
}

// quorumOnce checks the quorum once. The restart keeps every voter, so the quorum counts them all,
// the restarting one included; etcd.CheckQuorum counts a removal's quorum over the voters left.
// With 4 voters a restart needs 3 healthy others, a removal 2.
func quorumOnce(ctx context.Context, u flavor.Upgrading, allowDowntime bool, name string) error {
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
