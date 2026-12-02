package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	kubernetesview "github.com/trevex/chalkos/pkg/statusview/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/strs"
)

// installStatus is status for an install: a control plane that does not answer counts as one not
// installed yet, so the cluster's first nodes install while the others wait in maintenance mode or
// are off.
func installStatus(status sdkkubernetes.StatusFunc) sdkkubernetes.StatusFunc {
	return func(ctx context.Context, name string) (*kubernetesv1.StatusResponse, error) {
		st, err := status(ctx, name)
		switch connect.CodeOf(err) {
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
			return nil, sdkkubernetes.NotInstalledYet{Err: err}
		}
		return st, err
	}
}

// AdmitInstall refuses to install a node under a name a control plane lists as revoked, or
// while control planes were bootstrapped and none says which nodes are revoked, as installStatus
// reads them, or while the secrets file records its revocation as not refreshed.
func (p *Plugin) AdmitInstall(ctx context.Context, t flavor.Target) error {
	return admit(ctx, t, t.Name(), installStatus(sdkkubernetes.StatusVia(t.Nodes().Call)), "install installs "+t.Name())
}

// Admit refuses to deliver the target what the secrets file issues it, which does says, while
// a control plane lists it as revoked, while no control plane says which nodes are, or while the
// secrets file records its revocation as not refreshed.
func (p *Plugin) Admit(ctx context.Context, t flavor.Target, does string) error {
	status := sdkkubernetes.StatusVia(t.Nodes().Call)
	// The target is reached where the command reaches it, the others where the inventory says.
	target := sdkkubernetes.StatusVia(func(_ context.Context, _ string, fn func(conn *client.Conn) error) error { return t.Call(fn) })
	return admit(ctx, t, "", func(ctx context.Context, name string) (*kubernetesv1.StatusResponse, error) {
		if name == t.Name() {
			return target(ctx, name)
		}
		return status(ctx, name)
	}, does)
}

// admit refuses what does says while a control plane other than skip lists the target as
// revoked, or while none of them says which nodes are. It refuses too while the secrets file
// records the target's revocation as not refreshed: the list may have dropped it by its expiry
// since, while what it was handed is valid.
func admit(ctx context.Context, t flavor.Target, skip string, status sdkkubernetes.StatusFunc, does string) error {
	controlPlanes, err := sdkkubernetes.NodesOf(t.Cluster(), k8s.KindControlPlane, skip)
	if err != nil {
		return err
	}
	list, err := sdkkubernetes.RevokedNodes(ctx, controlPlanes, status)
	if err != nil {
		return fmt.Errorf("%w; %s only once one does, or with --ignore-revoked", err, does)
	}
	name := t.Name()
	if n, ok := list[name]; ok {
		return fmt.Errorf("%s is revoked %s, and %s only once chalkctl node unrevoke %s lets it back in, or with --ignore-revoked", name, kubernetesview.RevokedSince(n), does, name)
	}
	if slices.Contains(t.Unrefreshed(imageflavor.Kubernetes), name) {
		return fmt.Errorf("the secrets file records the revocation of %s as not refreshed, so the revoked nodes may have dropped it by its expiry; "+
			"%s only once %s lists it again and clears the record, or chalkctl node unrevoke %s with the secrets file lets it back in, or with --ignore-revoked",
			name, does, refreshCommand(name), name)
	}
	return nil
}

// RevokedAmong reads which of names a control plane lists as revoked, as Admit reads the list, or
// with install as AdmitInstall does. Without another control plane bootstrapped, a control plane
// being installed may hold the list itself, so its name is read again once it is back. A cluster
// without control planes keeps no revoked nodes.
func (p *Plugin) RevokedAmong(ctx context.Context, nodes sdkflavor.Nodes, names []string, install bool) ([]flavor.Revocation, error) {
	controlPlanes, err := controlPlanesOf(nodes)
	if err != nil || len(controlPlanes) == 0 {
		return nil, err
	}
	readers, status := controlPlanes, sdkkubernetes.StatusVia(nodes.Call)
	if install {
		readers = slices.DeleteFunc(slices.Clone(controlPlanes), func(cp string) bool { return slices.Contains(names, cp) })
		status = installStatus(status)
	}
	list, err := sdkkubernetes.RevokedNodes(ctx, readers, status)
	if err != nil {
		return nil, err
	}
	var rs []flavor.Revocation
	for _, name := range names {
		switch {
		case list[name] != nil:
			rs = append(rs, flavor.Revocation{Node: name, Listed: true})
		case install && list == nil && slices.Contains(controlPlanes, name):
			rs = append(rs, flavor.Revocation{Node: name, Later: true})
		}
	}
	return rs, nil
}

// RefreshRevoked lists the revocations as revoked now, each through the first control plane that
// answers, the node itself last. It reads which of those not Listed are revoked as Admit does. A
// Listed node no longer listed may have been dropped from the list since, so it is revoked again;
// it was revoked already, so being a control plane does not keep it from that. A cluster without
// control planes keeps no revoked nodes.
func (p *Plugin) RefreshRevoked(ctx context.Context, nodes sdkflavor.Nodes, rs []flavor.Revocation) ([]string, []flavor.Revocation, error) {
	controlPlanes, err := controlPlanesOf(nodes)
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
	var failed []flavor.Revocation
	var errs []error
	if len(unknown) > 0 {
		list, err := sdkkubernetes.RevokedNodes(ctx, controlPlanes, sdkkubernetes.StatusVia(nodes.Call))
		if err != nil {
			for _, name := range unknown {
				failed = append(failed, flavor.Revocation{Node: name})
			}
			errs = append(errs, unknownRevoked(unknown, err))
		}
		for _, name := range unknown {
			if list[name] != nil {
				listed = append(listed, name)
			}
		}
	}
	var lines, notRefreshed, why []string
	for _, name := range listed {
		line, err := refreshRevocation(ctx, nodes, othersFirst(controlPlanes, name), name)
		if err != nil {
			notRefreshed, why = append(notRefreshed, name), append(why, err.Error())
			failed = append(failed, flavor.Revocation{Node: name, Listed: true})
			continue
		}
		lines = append(lines, line)
	}
	if len(notRefreshed) > 0 {
		errs = append(errs, notRefreshedError(notRefreshed, why))
	}
	return lines, failed, errors.Join(errs...)
}

// controlPlanesOf are the control planes of the inventory nodes reach the cluster with.
func controlPlanesOf(nodes sdkflavor.Nodes) ([]string, error) {
	c := nodes.Cluster()
	if c.Partial() {
		return nil, errors.New("an inventory names the control planes that list the revoked nodes; pass --inventory")
	}
	return sdkkubernetes.NodesOf(c, k8s.KindControlPlane, "")
}

// refreshRevocation refreshes the revocation of the node called name through the first of via
// that answers, or revokes it again when it is no longer listed, and returns the line that says
// so.
func refreshRevocation(ctx context.Context, nodes sdkflavor.Nodes, via []string, name string) (string, error) {
	var resp *kubernetesv1.RevokeNodeResponse
	_, err := nodes.ViaFirst(ctx, via, sdkkubernetes.TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.RevokeNodeResponse, error) {
		return sdkkubernetes.RefreshRevocation(ctx, conn, name)
	}))
	if !sdkkubernetes.NotRevoked(err) {
		if err != nil {
			return "", err
		}
		return refreshedLine(name, resp), nil
	}
	_, err = nodes.ViaFirst(ctx, via, sdkkubernetes.TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.RevokeNodeResponse, error) {
		return sdkkubernetes.RevokeNode(ctx, conn, name, true)
	}))
	if err != nil {
		return "", fmt.Errorf("it was dropped from the revoked nodes, and revoking it again failed: %w", err)
	}
	return fmt.Sprintf("revoked node %s again (since %s): it was handed certificates while revoked, then dropped from the revoked nodes, pruned or unrevoked; "+
		"if it was unrevoked deliberately, run chalkctl node unrevoke %s with the secrets file",
		name, resp.RevokedAt.AsTime().UTC().Format(time.RFC3339), name), nil
}

// notRefreshedError is the error of a refresh that failed for the revoked nodes, each for why.
func notRefreshedError(failed, why []string) error {
	if len(failed) == 1 {
		return fmt.Errorf("the revocation of %s, which was handed certificates while revoked, was not refreshed (%s); pruning may drop it from the revoked nodes while they are valid, so refresh it with %s",
			failed[0], why[0], refreshCommand(failed[0]))
	}
	return fmt.Errorf("the revocations of %s, which were handed certificates while revoked, were not refreshed (%s); pruning may drop them from the revoked nodes while those are valid, so refresh each with %s",
		strs.And(failed), strings.Join(why, "; "), refreshCommand("<node>"))
}

// unknownRevoked is the error of a refresh of the names' revocations while no control plane says
// which nodes are revoked.
func unknownRevoked(names []string, err error) error {
	if len(names) == 1 {
		return fmt.Errorf("%w; whether %s is revoked is unknown, so its revocation was not refreshed after it was handed certificates: if it is revoked, pruning may drop it from the revoked nodes while they are valid, so once a control plane answers, refresh it with %s",
			err, names[0], refreshCommand(names[0]))
	}
	return fmt.Errorf("%w; which of %s are revoked is unknown, so no revocation was refreshed after they were handed certificates: pruning may drop a revoked one from the revoked nodes while those are valid, so once a control plane answers, refresh each revoked one with %s",
		err, strs.And(names), refreshCommand("<node>"))
}

// refreshCommand is the command that refreshes the revocation of node.
func refreshCommand(node string) string {
	return "chalkctl node revoke " + node + " --refresh"
}
