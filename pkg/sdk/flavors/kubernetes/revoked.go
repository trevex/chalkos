package kubernetes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/types/known/structpb"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/client"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/hookcall"
)

var (
	_ sdkflavor.Revoker       = Flavor{}
	_ sdkflavor.NodeCAHolders = Flavor{}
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

// OthersFirst moves last, when it is among names, to their end.
func OthersFirst(names []string, last string) []string {
	others := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == last })
	if len(others) < len(names) {
		others = append(others, last)
	}
	return others
}

// NodeCAHolders are the control planes.
func (Flavor) NodeCAHolders(c sdkflavor.Cluster) []string {
	names, _ := NodesOf(c, k8s.KindControlPlane, "")
	return names
}

// Revoke has the first control plane that answers add a retired name to the names the API
// server's admission policy refuses, through its revoke hook, and returns the line that says
// what the hook did. A cutoff needs nothing from Kubernetes: a node reinstalled under its name
// keeps it. A cluster without control planes has no API server to tell.
func (Flavor) Revoke(ctx context.Context, nodes sdkflavor.Nodes, e sdkflavor.Entry) (string, error) {
	if !e.Retired {
		return "", nil
	}
	controlPlanes, err := NodesOf(nodes.Cluster(), k8s.KindControlPlane, "")
	if err != nil || len(controlPlanes) == 0 {
		return "", err
	}
	args, err := structpb.NewStruct(map[string]any{"node": e.Name, "retired": true})
	if err != nil {
		return "", err
	}
	// A write hook's result is kept under its run and step, so each call names a run of its own:
	// a revocation run again, as a pending one, runs the hook again.
	var id [8]byte
	rand.Read(id[:])
	req := hookcall.Request{Hook: k8s.RevokeHook, Cluster: nodes.Cluster().Name(), Run: "revoke-" + hex.EncodeToString(id[:]), Step: "revoke/" + e.Name, Target: e.Name, Args: args}
	var answer *hookcall.Answer
	// A node that is no control plane serving etcd, or whose API server does not answer yet,
	// leaves the hook to the next control plane.
	next := func(err error) bool {
		if _, ok := errors.AsType[*hookcall.Retry](err); ok {
			return true
		}
		if d, ok := errors.AsType[*hookcall.Denied](err); ok {
			return d.Done([]string{k8s.ReasonNotAControlPlane.String()})
		}
		return TryNextControlPlane(err)
	}
	via, err := nodes.ViaFirst(ctx, controlPlanes, next, func(conn *client.Conn) (err error) {
		answer, err = hookcall.Call(ctx, conn, req)
		return err
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s on %s: %s", k8s.RevokeHook, via, answer.Message), nil
}
