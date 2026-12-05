package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	kubernetesview "github.com/trevex/chalkos/pkg/statusview/flavors/kubernetes"
)

func nodeRevokeCommand(h flavor.Host) *cobra.Command {
	var f revokeFlags
	cmd := h.Command(&cobra.Command{
		Use:         "revoke <node>",
		Short:       "Cut a node off the cluster by name",
		Long:        nodeRevokeLong,
		Example:     nodeRevokeExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.Admin}.Annotations(),
	}, func(h flavor.Host, ctx context.Context, pos []string) error { return nodeRevoke(h, ctx, f, pos) })
	f.node.RegisterClient(cmd.Flags())
	f.node.Flavor = flavorName
	f.node.RegisterRuns(cmd.Flags())
	fs := cmd.Flags()
	fs.StringVar(&f.via, "via", "", "control plane that revokes the node, which a bare --address reaches (default the first other one that answers)")
	fs.BoolVar(&f.override, "allow-control-plane", false, "revoke the node although it is a control plane, an etcd member or the one --via names")
	fs.BoolVar(&f.skipReadCheck, "skip-read-check", false, "revoke the node although a control plane does not answer or cannot read the revoked nodes")
	fs.BoolVar(&f.refresh, "refresh", false, "list the node, revoked already, as revoked now, as after it was handed certificates while revoked, so its entry lasts until they expire too")
	return cmd
}

func nodeRevoke(h flavor.Host, ctx context.Context, f revokeFlags, pos []string) error {
	name := pos[0]
	if err := keepsRevokedNodes(h, ctx, f.viaFlags); err != nil {
		return err
	}
	if !f.refresh {
		if f.via == name && !f.override {
			return fmt.Errorf("%s is the control plane asked to revoke it; %s", name, controlPlaneRevocation(name))
		}
		if !f.skipReadCheck {
			if err := controlPlanesRead(h, ctx, f.viaFlags, name); err != nil {
				return err
			}
		}
	}
	ctx, done, err := fenceVia(h, ctx, f.viaFlags, "node revoke")
	if err != nil {
		return err
	}
	defer done()
	if f.refresh {
		return nodeRefresh(h, ctx, f.viaFlags, name)
	}
	var resp *kubernetesv1.RevokeNodeResponse
	// A control plane is not asked to revoke itself.
	err = throughControlPlane(h, ctx, f.viaFlags, name, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.RevokeNodeResponse, error) {
		r, err := sdkkubernetes.RevokeNode(ctx, conn, name, f.override)
		return r, revocationRefusal(name, err)
	}))
	if err != nil {
		return err
	}
	fmt.Fprintln(h.Stdout(), revokedLine(name, clusterName(h, ctx, f.viaFlags), resp))
	return nil
}

// nodeRefresh is node revoke --refresh: it changes the time of a node revoked already, whose
// certificates no control plane renews, so it reads no control plane's list first. A control
// plane refreshes its own revocation too, asked last, as the SDK flavor's Refresh asks it. A
// revocation the secrets file records as not refreshed is refreshed as a retry of the record
// refreshes it, which revokes the node again when the list dropped it since, and clears the
// record.
func nodeRefresh(h flavor.Host, ctx context.Context, f viaFlags, name string) error {
	recorded, err := recordsUnrefreshed(h, ctx, f.node, name)
	if err != nil {
		return err
	}
	if recorded {
		nodes, err := h.Nodes(ctx, f.node, f.via)
		if err != nil {
			return err
		}
		return h.RetryRefresh(ctx, f.node, nodes, name)
	}
	var resp *kubernetesv1.RevokeNodeResponse
	err = throughControlPlaneLast(h, ctx, f, name, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.RevokeNodeResponse, error) {
		return sdkkubernetes.RefreshRevocation(ctx, conn, name)
	}))
	if err != nil {
		return err
	}
	fmt.Fprintln(h.Stdout(), refreshedLine(name, resp.RevokedAt.AsTime()))
	return nil
}

// revokedLine says that the node is revoked and whether its Node was deleted, and warns while the
// revoked nodes fill more than 80% of the room the admission policy leaves them.
func revokedLine(name, cluster string, resp *kubernetesv1.RevokeNodeResponse) string {
	deleted := "deleted its Node object"
	if !resp.NodeDeleted {
		deleted = "it had no Node object to delete"
	}
	line := fmt.Sprintf("revoked node %s (since %s); %s", name, resp.RevokedAt.AsTime().UTC().Format(time.RFC3339), deleted)
	if _, warn := kubernetesview.RevokedFill(resp.ListLength, resp.ListCapacity); warn {
		line += "\n" + sdkkubernetes.FillLine(resp.ListLength, resp.ListCapacity, kubernetesview.MakeRevokedRoom(cluster))
	}
	return line
}

// controlPlanesRead asks the control planes, but the node revoked, whether they read the revoked
// nodes: --via where the command reaches it, the others where the fleet documents say, or --via
// alone without fleet documents.
func controlPlanesRead(h flavor.Host, ctx context.Context, f viaFlags, name string) error {
	c, err := h.Cluster(ctx, f.node.ClusterFlags)
	if err != nil {
		return err
	}
	if f.via == "" && (c.Partial() || f.node.Address.Bare() != "") {
		// node revoke asks for --via, which names the node --address reaches and the control
		// plane to ask without fleet documents.
		return nil
	}
	controlPlanes := []string{f.via}
	if !c.Partial() {
		if controlPlanes, err = sdkkubernetes.NodesOf(c, k8s.KindControlPlane, name); err != nil {
			return err
		}
	}
	nodes, err := h.Nodes(ctx, f.node, f.via)
	if err != nil {
		return err
	}
	return everyControlPlaneReads(ctx, controlPlanes, name, sdkkubernetes.StatusVia(nodes.Call))
}

// everyControlPlaneReads refuses to revoke the node while a control plane does not answer, or a
// bootstrapped one cannot read the revoked nodes. One that is not bootstrapped, left etcd or lost
// its etcd data renews no node certificate.
func everyControlPlaneReads(ctx context.Context, controlPlanes []string, name string, status sdkkubernetes.StatusFunc) error {
	var why []string
	for _, cp := range controlPlanes {
		k, err := status(ctx, cp)
		if errors.Is(err, sdkkubernetes.ErrNoKubernetes) {
			continue
		}
		if err != nil {
			why = append(why, flavor.Named(cp, err).Error())
			continue
		}
		if k.Phase == kubernetesv1.Phase_PHASE_BOOTSTRAPPED && k.RevokedNodesError != "" {
			why = append(why, fmt.Sprintf("%s: cannot read the revoked nodes: %s", cp, k.RevokedNodesError))
		}
	}
	if len(why) == 0 {
		return nil
	}
	return fmt.Errorf("not every control-plane node reads the revoked nodes (%s); repair those, or pass --skip-read-check to revoke %s anyway", strings.Join(why, "; "), name)
}

// revocationRefusal says what to do instead when err refuses to revoke the node called name
// because it is still an etcd member; other errors it returns as they are.
func revocationRefusal(name string, err error) error {
	if _, ok := errors.AsType[*sdkkubernetes.EtcdMemberError](err); ok {
		return fmt.Errorf("%s is still an etcd member; %s", name, controlPlaneRevocation(name))
	}
	return err
}

// controlPlaneRevocation says why revoking a control plane does not cut it off, and what does.
func controlPlaneRevocation(name string) string {
	return fmt.Sprintf("revoking a control plane does not cut it off, because it holds the CA keys: take it out of etcd with "+
		"chalkctl etcd leave %s, or chalkctl etcd remove-member %s if it is gone, then rotate its CAs with chalkctl rotate os-ca "+
		"and chalkctl rotate cas; pass --allow-control-plane to revoke it anyway", name, name)
}

// keepsRevokedNodes refuses a cluster whose fleet documents name no control plane, which keeps no
// revoked nodes, unless --via names a node to ask.
func keepsRevokedNodes(h flavor.Host, ctx context.Context, f viaFlags) error {
	if f.via != "" {
		return nil
	}
	c, err := h.Cluster(ctx, f.node.ClusterFlags)
	if err != nil || c.Partial() {
		return err
	}
	switch names, err := sdkkubernetes.NodesOf(c, k8s.KindControlPlane, ""); {
	case err != nil:
		return err
	case len(names) == 0:
		return fmt.Errorf("the cluster %s has no control-plane node, so it keeps no revoked nodes: "+
			"a node without Kubernetes is revoked by not renewing its node certificate, and chalkctl rotate os-ca cuts it off at once", c.Name())
	}
	return nil
}

func nodeUnrevokeCommand(h flavor.Host) *cobra.Command {
	var f viaFlags
	cmd := h.Command(&cobra.Command{
		Use:         "unrevoke <node>",
		Short:       "Let a revoked node's name join the cluster again",
		Long:        nodeUnrevokeLong,
		Example:     nodeUnrevokeExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.Admin}.Annotations(),
	}, func(h flavor.Host, ctx context.Context, pos []string) error { return nodeUnrevoke(h, ctx, f, pos) })
	fs := cmd.Flags()
	f.node.RegisterClient(fs)
	f.node.Flavor = flavorName
	f.node.RegisterRuns(fs)
	fs.StringVar(&f.via, "via", "", "control plane that unrevokes the node (default the first one that answers)")
	fs.BoolVar(&f.override, "allow-old-ca", false, "unrevoke the node although the OS CA or the Kubernetes CA predates its revocation, so its old certificates work again")
	return cmd
}

func nodeUnrevoke(h flavor.Host, ctx context.Context, f viaFlags, pos []string) error {
	name := pos[0]
	if err := keepsRevokedNodes(h, ctx, f); err != nil {
		return err
	}
	ctx, done, err := fenceVia(h, ctx, f, "node unrevoke")
	if err != nil {
		return err
	}
	defer done()
	var resp *kubernetesv1.UnrevokeNodeResponse
	err = throughControlPlane(h, ctx, f, "", sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.UnrevokeNodeResponse, error) {
		return sdkkubernetes.Client(conn).UnrevokeNode(ctx, &kubernetesv1.UnrevokeNodeRequest{Node: name, Force: f.override})
	}))
	if sdkkubernetes.NotRevoked(err) {
		// The list may have dropped the node, by its expiry, while the secrets file records its
		// revocation as not refreshed: only the record would revoke it again.
		if recorded, rerr := recordsUnrefreshed(h, ctx, f.node, name); rerr != nil || !recorded {
			return errors.Join(err, rerr)
		}
		if !forgetUnrevoked(h, ctx, f.node, name) {
			return err
		}
		fmt.Fprintf(h.Stdout(), "node %s is not revoked; dropped it from the revocations the secrets file records as not refreshed, so no refresh revokes it again\n", name)
		return nil
	}
	if err != nil {
		return err
	}
	var at time.Time
	if resp.RevokedAt != nil {
		at = resp.RevokedAt.AsTime()
	}
	fmt.Fprintln(h.Stdout(), unrevokedLine(name, at, resp.StaleCas))
	forgetUnrevoked(h, ctx, f.node, name)
	return nil
}

// unrevokedLine says what unrevoking the node revoked at means, with the CAs that predate the
// revocation; at is zero when the time is unknown. When the old node's certificates work again,
// it says how the old node comes back: a kubelet whose Node was deleted never registers it again
// until it restarts.
func unrevokedLine(name string, at time.Time, stale []string) string {
	when := "its revocation, at an unknown time,"
	if !at.IsZero() {
		when = at.UTC().Format(time.RFC3339)
	}
	if len(stale) == 0 {
		return fmt.Sprintf("unrevoked node %s; the certificates it held before %s are no longer trusted", name, when)
	}
	verb := "was"
	if len(stale) > 1 {
		verb = "were"
	}
	return fmt.Sprintf("unrevoked node %s; its certificates from before %s work again until they expire: the %s %s not rotated since\n"+
		"the old %s's kubelet does not register its Node again by itself: reboot it with chalkctl node reboot %s --no-drain, or restart its kubelet; "+
		"a node installed afresh as %s registers as usual",
		name, when, strings.Join(stale, " and "), verb, name, name, name)
}

func nodePruneRevokedCommand(h flavor.Host) *cobra.Command {
	var f viaFlags
	cmd := h.Command(&cobra.Command{
		Use:         "prune-revoked",
		Short:       "Drop the revoked nodes that nothing lets back in",
		Long:        nodePruneRevokedLong,
		Example:     nodePruneRevokedExample,
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: flavor.Admin}.Annotations(),
	}, func(h flavor.Host, ctx context.Context, _ []string) error { return nodePruneRevoked(h, ctx, f) })
	fs := cmd.Flags()
	f.node.RegisterClient(fs)
	f.node.Flavor = flavorName
	f.node.RegisterRuns(fs)
	fs.StringVar(&f.via, "via", "", "control plane that prunes the revoked nodes (default the first one that answers)")
	return cmd
}

func nodePruneRevoked(h flavor.Host, ctx context.Context, f viaFlags) error {
	if err := keepsRevokedNodes(h, ctx, f); err != nil {
		return err
	}
	if err := noCARotation(h, ctx, f.node); err != nil {
		return err
	}
	ctx, done, err := fenceVia(h, ctx, f, "node prune-revoked")
	if err != nil {
		return err
	}
	defer done()
	if err := retryRefresh(h, ctx, f); err != nil {
		return err
	}
	var resp *kubernetesv1.PruneRevokedResponse
	err = throughControlPlane(h, ctx, f, "", sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.PruneRevokedResponse, error) {
		return sdkkubernetes.PruneRevoked(ctx, conn)
	}))
	if err != nil {
		return err
	}
	fmt.Fprintln(h.Stdout(), sdkkubernetes.PrunedLines(resp, kubernetesview.MakeRevokedRoom(clusterName(h, ctx, f))))
	return nil
}

// noCARotation refuses while the secrets file, when the command authenticates with it, records a
// rotation of the OS CA or the Kubernetes CAs: until every node applied its finish, a node may
// still trust the old CA, to which the certificates of a node revoked before the new one chain. A
// client file records no rotation.
func noCARotation(h flavor.Host, ctx context.Context, f flavor.NodeFlags) error {
	if clientFile(f) {
		return nil
	}
	s, err := h.Secrets(ctx, f.Secrets)
	if err != nil {
		return err
	}
	for _, cluster := range append([]string{""}, s.ClusterNames()...) {
		rot := s.RotationOf(cluster)
		if rot == nil || rot.Target != clustersecrets.TargetOSCA && rot.Target != sdkkubernetes.TargetCAs {
			continue
		}
		target := clustersecrets.TargetOf(cluster, rot)
		return fmt.Errorf("the secrets file records rotation %s in its %s phase, and a node that has not applied its finish may still trust the old CA; "+
			"chalkctl rotate %s --finish prunes the revoked nodes once every node applied it", target, rot.Phase, target)
	}
	return nil
}

// revokeFlags are node revoke's flags: --allow-control-plane is the override of viaFlags.
type revokeFlags struct {
	viaFlags
	// skipReadCheck revokes the node although a control plane cannot say which nodes are revoked.
	skipReadCheck bool
	// refresh lists a node revoked already as revoked now.
	refresh bool
}

// retryRefresh refreshes the revocations the secrets file records as not refreshed, when the
// command authenticates with it, and refuses to prune while one is left: pruning may drop that
// node while the certificates it was handed are valid.
func retryRefresh(h flavor.Host, ctx context.Context, f viaFlags) error {
	if clientFile(f.node) {
		return nil
	}
	nodes, err := h.Nodes(ctx, f.node, f.via)
	if err != nil {
		return err
	}
	if err := h.RetryRefresh(ctx, f.node, nodes, ""); err != nil {
		return fmt.Errorf("%w; node prune-revoked prunes once every revocation the secrets file records as not refreshed is refreshed", err)
	}
	return nil
}

// clientFile reports whether the command authenticates with a client file, which records no
// revocations.
func clientFile(f flavor.NodeFlags) bool { return f.Secrets.Path == "" || f.Config != "" }

// recordsUnrefreshed reports whether the secrets file, when the command authenticates with it,
// records the node's revocation as not refreshed.
func recordsUnrefreshed(h flavor.Host, ctx context.Context, f flavor.NodeFlags, name string) (bool, error) {
	if clientFile(f) {
		return false, nil
	}
	s, err := h.Secrets(ctx, f.Secrets)
	if err != nil {
		return false, err
	}
	c, err := h.Cluster(ctx, f.ClusterFlags)
	if err != nil {
		return false, err
	}
	return slices.Contains(s.UnrefreshedOf(c.Name()), name), nil
}

// forgetUnrevoked drops the unrevoked node from the revocations the secrets file records as not
// refreshed, and reports whether the record no longer holds it. While the record holds it, the
// next refresh finds it unlisted and revokes it again, so it warns when the record may still hold
// it: when dropping it failed, and with a client file, which cannot read the record.
func forgetUnrevoked(h flavor.Host, ctx context.Context, f flavor.NodeFlags, name string) bool {
	again := fmt.Sprintf("the next refresh revokes it again; run chalkctl node unrevoke %s with the secrets file", name)
	if clientFile(f) {
		fmt.Fprintf(h.Stderr(), "chalkctl: warning: a client file cannot clear the secrets file's record of the revocations not refreshed: if it records %s, %s\n", name, again)
		return false
	}
	if err := h.Unrevoked(ctx, f, name); err != nil {
		fmt.Fprintf(h.Stderr(), "chalkctl: warning: %v: the secrets file still records %s; %s\n", err, name, again)
		return false
	}
	return true
}

// clusterName is the name of the cluster the command runs on, "" when it cannot be read.
func clusterName(h flavor.Host, ctx context.Context, f viaFlags) string {
	c, err := h.Cluster(ctx, f.node.ClusterFlags)
	if err != nil || c.Partial() {
		return ""
	}
	return c.Name()
}
