package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

var _ sdkflavor.Revocation = Flavor{}

// installStatus is status for an install: a control plane that does not answer counts as one not
// installed yet, so the cluster's first nodes install while the others wait in maintenance mode or
// are off.
func installStatus(status StatusFunc) StatusFunc {
	return func(ctx context.Context, name string) (*kubernetesv1.StatusResponse, error) {
		st, err := status(ctx, name)
		switch connect.CodeOf(err) {
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
			return nil, NotInstalledYet{Err: err}
		}
		return st, err
	}
}

// controlPlanesIn are the control planes of the cluster nodes reach.
func controlPlanesIn(nodes sdkflavor.Nodes) ([]string, error) {
	c := nodes.Cluster()
	if c.Partial() {
		return nil, &sdkflavor.PartialClusterError{Err: errors.New("fleet documents name the control planes that list the revoked nodes")}
	}
	return NodesOf(c, k8s.KindControlPlane, "")
}

// Admit refuses to hand node what does says while a control plane lists it as revoked, or while
// control planes were bootstrapped and none says which nodes are. With install, node is about to
// be installed: it is not asked, and a control plane that does not answer counts as not installed
// yet.
func (Flavor) Admit(ctx context.Context, nodes sdkflavor.Nodes, node, does string, install bool) error {
	status, skip := StatusVia(nodes.Call), ""
	if install {
		status, skip = installStatus(status), node
	}
	controlPlanes, err := NodesOf(nodes.Cluster(), k8s.KindControlPlane, skip)
	if err != nil {
		return err
	}
	list, err := RevokedNodes(ctx, controlPlanes, status)
	if err != nil {
		return &sdkflavor.UnknownRevokedError{Err: err, Does: does}
	}
	if n, ok := list[node]; ok {
		return &sdkflavor.RevokedError{Node: node, Since: revokedAt(n.RevokedAt), Does: does}
	}
	return nil
}

// Revoked reads which of names a control plane lists as revoked, as Admit reads the list. With
// install, a control plane being installed may hold the list itself while no other was
// bootstrapped, so its name is read again once it is back. A cluster without control planes keeps
// no revoked nodes.
func (Flavor) Revoked(ctx context.Context, nodes sdkflavor.Nodes, names []string, install bool) ([]sdkflavor.Revoked, error) {
	controlPlanes, err := controlPlanesIn(nodes)
	if err != nil || len(controlPlanes) == 0 {
		return nil, err
	}
	readers, status := controlPlanes, StatusVia(nodes.Call)
	if install {
		readers = slices.DeleteFunc(slices.Clone(controlPlanes), func(cp string) bool { return slices.Contains(names, cp) })
		status = installStatus(status)
	}
	list, err := RevokedNodes(ctx, readers, status)
	if err != nil {
		return nil, err
	}
	var rs []sdkflavor.Revoked
	for _, name := range names {
		switch {
		case list[name] != nil:
			rs = append(rs, sdkflavor.Revoked{Node: name, Listed: true, Since: revokedAt(list[name].RevokedAt)})
		case install && list == nil && slices.Contains(controlPlanes, name):
			rs = append(rs, sdkflavor.Revoked{Node: name, Later: true})
		}
	}
	return rs, nil
}

// Refresh lists rs as revoked now, each through the first control plane that answers, the node
// itself last. It reads which of those not Listed are revoked as Admit does. A Listed node no
// longer listed may have been dropped from the list since, so it is revoked again; it was revoked
// already, so being a control plane does not keep it from that. A cluster without control planes
// keeps no revoked nodes.
func (Flavor) Refresh(ctx context.Context, nodes sdkflavor.Nodes, rs []sdkflavor.Revoked) ([]sdkflavor.Refreshed, []sdkflavor.Revoked, error) {
	controlPlanes, err := controlPlanesIn(nodes)
	switch {
	case err != nil:
		return nil, rs, err
	case len(controlPlanes) == 0 || len(rs) == 0:
		return nil, nil, nil
	}
	var listed, unknown []string
	for _, r := range rs {
		if r.Listed {
			listed = append(listed, r.Node)
		} else {
			unknown = append(unknown, r.Node)
		}
	}
	var failed []sdkflavor.Revoked
	nr := &sdkflavor.NotRefreshedError{}
	if len(unknown) > 0 {
		list, err := RevokedNodes(ctx, controlPlanes, StatusVia(nodes.Call))
		if err != nil {
			for _, name := range unknown {
				failed = append(failed, sdkflavor.Revoked{Node: name})
			}
			nr.Unknown, nr.UnknownErr = unknown, err
		}
		for _, name := range unknown {
			if list[name] != nil {
				listed = append(listed, name)
			}
		}
	}
	var refreshed []sdkflavor.Refreshed
	for _, name := range listed {
		r, err := refreshRevocation(ctx, nodes, OthersFirst(controlPlanes, name), name)
		if err != nil {
			nr.Failed = append(nr.Failed, sdkflavor.RefreshFailure{Node: name, Err: err})
			failed = append(failed, sdkflavor.Revoked{Node: name, Listed: true})
			continue
		}
		refreshed = append(refreshed, r)
	}
	if len(nr.Unknown) == 0 && len(nr.Failed) == 0 {
		return refreshed, failed, nil
	}
	return refreshed, failed, nr
}

// OthersFirst moves last, when it is among names, to their end.
func OthersFirst(names []string, last string) []string {
	others := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == last })
	if len(others) < len(names) {
		others = append(others, last)
	}
	return others
}

// refreshRevocation refreshes the revocation of the node called name through the first of via
// that answers, or revokes it again when it is no longer listed.
func refreshRevocation(ctx context.Context, nodes sdkflavor.Nodes, via []string, name string) (sdkflavor.Refreshed, error) {
	var resp *kubernetesv1.RevokeNodeResponse
	_, err := nodes.ViaFirst(ctx, via, TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.RevokeNodeResponse, error) {
		return RefreshRevocation(ctx, conn, name)
	}))
	if !NotRevoked(err) {
		if err != nil {
			return sdkflavor.Refreshed{}, err
		}
		return sdkflavor.Refreshed{Node: name, Since: revokedAt(resp.RevokedAt)}, nil
	}
	_, err = nodes.ViaFirst(ctx, via, TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.RevokeNodeResponse, error) {
		return RevokeNode(ctx, conn, name, true)
	}))
	if err != nil {
		return sdkflavor.Refreshed{}, fmt.Errorf("it was dropped from the revoked nodes, and revoking it again failed: %w", err)
	}
	return sdkflavor.Refreshed{Node: name, Again: true, Since: revokedAt(resp.RevokedAt)}, nil
}

// revokedAt is the time of a control plane's answer; zero without one.
func revokedAt(ts *timestamppb.Timestamp) time.Time {
	if ts == nil {
		return time.Time{}
	}
	return ts.AsTime()
}

// NodeCAHolders are the control planes.
func (Flavor) NodeCAHolders(c sdkflavor.Cluster) []string {
	names, _ := NodesOf(c, k8s.KindControlPlane, "")
	return names
}

// Prune has the first control plane that answers drop the revoked nodes revoked before both the
// OS CA and the Kubernetes CA it trusts, or whose certificates expired, once every node confirmed
// the finish of a rotation of either CA: from then on, no node trusts a CA the dropped nodes'
// certificates chain to. Other rotations and a cluster without control planes prune nothing. A
// revoked node a phase run with Request.IgnoreRevoked handed certificates of the new CA had its
// revocation refreshed after it, so it was revoked after the new CA was made and stays listed;
// the rotation driver asks no flavor to prune while the secrets record one of its revocations as
// not refreshed.
func (Flavor) Prune(ctx context.Context, nodes sdkflavor.Nodes, kind clustersecrets.RotationKind) (string, error) {
	if kind != clustersecrets.RotateOSCA && kind != clustersecrets.RotateKubernetesCA {
		return "", nil
	}
	controlPlanes, err := controlPlanesIn(nodes)
	if err != nil || len(controlPlanes) == 0 {
		return "", err
	}
	var resp *kubernetesv1.PruneRevokedResponse
	if _, err := nodes.ViaFirst(ctx, controlPlanes, TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.PruneRevokedResponse, error) {
		return PruneRevoked(ctx, conn)
	})); err != nil {
		return "", err
	}
	return PrunedLines(resp, RevokedRoomAdvice), nil
}
