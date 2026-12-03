package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strings"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/client"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	kubernetesview "github.com/trevex/chalkos/pkg/statusview/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/strs"
)

// StatusFunc reads the state of a node's Kubernetes.
type StatusFunc func(ctx context.Context, name string) (*kubernetesv1.StatusResponse, error)

// StatusVia reads the state of an installed node's Kubernetes through call, such as
// flavor.Nodes.Call, as NodeStatus does.
func StatusVia(call func(ctx context.Context, name string, fn func(conn *client.Conn) error) error) StatusFunc {
	return func(ctx context.Context, name string) (st *kubernetesv1.StatusResponse, err error) {
		err = call(ctx, name, func(conn *client.Conn) error {
			st, err = NodeStatus(ctx, conn)
			return err
		})
		return st, err
	}
}

// RevokedNodes reads the revoked nodes by name from the first of the control planes whose
// status lists them. A control plane that was never bootstrapped keeps no list, so a cluster
// whose control planes all answer and none of which was bootstrapped has revoked no node yet: the
// list is then nil. Otherwise the list is unknown while no control plane gives it: one does not
// when it does not answer, left etcd or lost its etcd data, or cannot read the list. The error
// then names why each did not.
func RevokedNodes(ctx context.Context, controlPlanes []string, status StatusFunc) (map[string]*kubernetesv1.RevokedNode, error) {
	var why []string
	bootstrapped := false
	for _, name := range controlPlanes {
		k, err := status(ctx, name)
		if errors.Is(err, ErrNoKubernetes) {
			why = append(why, fmt.Sprintf("%s: is not bootstrapped: no Kubernetes", name))
			continue
		}
		if err != nil {
			bootstrapped = bootstrapped || !notInstalledYet(err)
			why = append(why, sdkflavor.Named(name, err).Error())
			continue
		}
		switch {
		case !EverBootstrapped(k):
			why = append(why, fmt.Sprintf("%s: is not bootstrapped: %s", name, k.State))
			continue
		case k.Phase != kubernetesv1.Phase_PHASE_BOOTSTRAPPED:
			why = append(why, name+": "+k.State)
		case k.RevokedNodesError != "":
			why = append(why, fmt.Sprintf("%s: %s", name, k.RevokedNodesError))
		default:
			list := map[string]*kubernetesv1.RevokedNode{}
			for _, n := range k.RevokedNodes {
				list[n.Name] = n
			}
			return list, nil
		}
		bootstrapped = true
	}
	if !bootstrapped {
		return nil, nil
	}
	return nil, fmt.Errorf("no control-plane node said which nodes are revoked (%s)", strings.Join(why, "; "))
}

// NotInstalledYet is the error of a control plane that did not answer as an installed node, as
// before it is installed: RevokedNodes counts it among those not bootstrapped, as a value or a
// pointer.
type NotInstalledYet struct{ Err error }

func (n NotInstalledYet) Error() string { return n.Err.Error() }
func (n NotInstalledYet) Unwrap() error { return n.Err }

// notInstalledYet reports whether err is a NotInstalledYet or a pointer to one.
func notInstalledYet(err error) bool {
	return errors.As(err, new(NotInstalledYet)) || errors.As(err, new(*NotInstalledYet))
}

// EverBootstrapped reports whether a control plane of the Kubernetes status was bootstrapped,
// whether or not it serves now.
func EverBootstrapped(k *kubernetesv1.StatusResponse) bool {
	switch k.GetPhase() {
	case kubernetesv1.Phase_PHASE_BOOTSTRAPPED, kubernetesv1.Phase_PHASE_ETCD_DATA_MISSING, kubernetesv1.Phase_PHASE_LEFT:
		return true
	}
	return false
}

// RevokedRoomAdvice says, naming no client's commands, how to make room in a control plane's list
// of revoked nodes, as the flavor's Prune passes it to PrunedLines.
const RevokedRoomAdvice = "drop the expired revocations, or rotate the OS CA and the Kubernetes CA, each to its finish, which drops the nodes revoked before both"

// FillLine says how full the revoked nodes' list is, as a share of the room the admission policy
// leaves it, and past 80% how to make room: makeRoom, such as RevokedRoomAdvice.
func FillLine(length, capacity uint32, makeRoom string) string {
	p, warn := kubernetesview.RevokedFill(length, capacity)
	line := fmt.Sprintf("the revoked nodes fill %d%% of their room", p)
	if warn && makeRoom != "" {
		line += "; " + makeRoom
	}
	return line
}

// PrunedLines say which nodes a prune dropped from the revoked nodes, and how full their list is
// after it, as FillLine says with makeRoom.
func PrunedLines(resp *kubernetesv1.PruneRevokedResponse, makeRoom string) string {
	dropped := "dropped no node from the revoked nodes"
	if len(resp.Pruned) > 0 {
		dropped = fmt.Sprintf("dropped %s from the revoked nodes, which nothing lets back in: %s", strs.Count(len(resp.Pruned), "node"), strings.Join(resp.Pruned, ", "))
	}
	return dropped + "\n" + FillLine(resp.ListLength, resp.ListCapacity, makeRoom)
}
