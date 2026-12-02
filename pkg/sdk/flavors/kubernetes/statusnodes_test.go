package kubernetes

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/types/known/timestamppb"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/api/kubernetes/v1/kubernetesv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/flavor"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// statusNodes reach, for each node of a map of Kubernetes statuses, a server on a socket that
// answers Info with the Kubernetes flavor and Status with the node's status.
type statusNodes struct {
	cluster sdkflavor.Cluster
	sockets map[string]string
}

// infoNode is a node's NodeService that answers Info alone, with the Kubernetes flavor.
type infoNode struct {
	nodev1connect.UnimplementedNodeServiceHandler
}

// statusNode is a node's KubernetesService that answers Status, and RevokeNode at the time
// fakeRevokedAt on the list of revoked nodes its status holds.
type statusNode struct {
	kubernetesv1connect.UnimplementedKubernetesServiceHandler
	status *kubernetesv1.StatusResponse
}

func (infoNode) Info(context.Context, *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	return &nodev1.InfoResponse{Flavor: flavor.Kubernetes}, nil
}

func (n statusNode) Status(context.Context, *kubernetesv1.StatusRequest) (*kubernetesv1.StatusResponse, error) {
	return n.status, nil
}

// fakeRevokedAt is the time a statusNode revokes or refreshes a node at.
var fakeRevokedAt = time.Date(2026, 12, 2, 10, 41, 7, 0, time.UTC)

func (n statusNode) RevokeNode(_ context.Context, req *kubernetesv1.RevokeNodeRequest) (*kubernetesv1.RevokeNodeResponse, error) {
	i := slices.IndexFunc(n.status.RevokedNodes, func(r *kubernetesv1.RevokedNode) bool { return r.Name == req.Node })
	switch {
	case i < 0 && req.Refresh:
		return nil, connect.NewError(connect.CodeNotFound, req.Node+" is not revoked")
	case i < 0:
		n.status.RevokedNodes = append(n.status.RevokedNodes, &kubernetesv1.RevokedNode{Name: req.Node})
		i = len(n.status.RevokedNodes) - 1
	}
	n.status.RevokedNodes[i].RevokedAt = timestamppb.New(fakeRevokedAt)
	return &kubernetesv1.RevokeNodeResponse{RevokedAt: n.status.RevokedNodes[i].RevokedAt}, nil
}

func newStatusNodes(t *testing.T, c sdkflavor.Cluster, statuses map[string]*kubernetesv1.StatusResponse) statusNodes {
	t.Helper()
	// A socket's path is at most 107 bytes, which t.TempDir's names of long tests pass.
	dir, err := os.MkdirTemp("", "status")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	nodes := statusNodes{cluster: c, sockets: map[string]string{}}
	for name, st := range statuses {
		server := connect.NewServer()
		nodev1connect.RegisterNodeServiceHandler(server, infoNode{})
		kubernetesv1connect.RegisterKubernetesServiceHandler(server, statusNode{status: st})
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		path := filepath.Join(dir, name)
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: mux}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
		nodes.sockets[name] = path
	}
	return nodes
}

func (n statusNodes) Cluster() sdkflavor.Cluster { return n.cluster }

func (n statusNodes) Call(_ context.Context, node string, fn func(conn *client.Conn) error) error {
	path, ok := n.sockets[node]
	if !ok {
		return connect.NewError(connect.CodeUnavailable, node+" does not answer")
	}
	conn := client.DialSocket(path)
	defer conn.Close()
	return fn(conn)
}

func (n statusNodes) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	var last error
	for _, name := range names {
		last = n.Call(ctx, name, fn)
		if last == nil {
			return name, nil
		}
		if !next(last) {
			break
		}
	}
	return "", last
}
