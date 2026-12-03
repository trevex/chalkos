package chalkd

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/api/kubernetes/v1/kubernetesv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	routerv1 "github.com/trevex/chalkos/pkg/api/router/v1"
	"github.com/trevex/chalkos/pkg/api/router/v1/routerv1connect"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/pki"
)

// Info and Contract name the image's flavor, none for a plain image.
func TestInfoAndContractNameTheFlavor(t *testing.T) {
	for _, want := range []string{flavor.None, flavor.Kubernetes} {
		s, _ := newTestServer(t, normal, vda)
		s.Plugins = chalkdtest.Plugins(t, s, want)
		if want == flavor.Kubernetes {
			// The Kubernetes flavor reads its image.json.
			kubernetesImage(t, s)
		}
		info, err := s.Info(context.Background(), &nodev1.InfoRequest{})
		if err != nil {
			t.Fatal(err)
		}
		contract, err := s.Contract(context.Background(), &nodev1.ContractRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if info.Flavor != want || contract.Flavor != want {
			t.Errorf("flavor %q in Info and %q in Contract, want %q", info.Flavor, contract.Flavor, want)
		}
	}
}

// kubernetesRPCs are the RPCs of the Kubernetes flavor.
var kubernetesRPCs = []string{"KubernetesStatus", "Bootstrap", "EtcdMembers", "EtcdRemoveMember", "EtcdLeave", "RotationStep", "DrainNode", "UncordonNode", "RevokeNode", "UnrevokeNode"}

// An RPC of a flavor the image lacks is unimplemented in either mode, before the mode and the role
// are checked; on an image with the flavor, the mode and the role decide as before.
func TestFlavorGate(t *testing.T) {
	c := newCreds(t)
	for _, mode := range []nodev1.Mode{normal, maintenance} {
		s, _ := newTestServer(t, mode, vda)
		conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleAdmin])
		for _, rpc := range kubernetesRPCs {
			if got := call(conn, rpc); got != connect.CodeUnimplemented {
				t.Errorf("%s in %v without the Kubernetes flavor: code %v, want unimplemented", rpc, mode, got)
			}
		}
		if got := call(conn, "RouterStatus"); got != connect.CodeUnimplemented {
			t.Errorf("router status in %v without the router flavor: code %v, want unimplemented", mode, got)
		}
		k := kubernetesv1connect.NewKubernetesServiceClient(conn.RPC())
		_, err := k.Bootstrap(context.Background(), &kubernetesv1.BootstrapRequest{})
		if want := "the kubernetes flavor is not in this image"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("bootstrap in %v: %v, want %q", mode, err, want)
		}
		r := routerv1connect.NewRouterServiceClient(conn.RPC())
		_, err = r.Routes(context.Background(), &routerv1.RoutesRequest{})
		if want := "the router flavor is not in this image"; connect.CodeOf(err) != connect.CodeUnimplemented || !strings.Contains(err.Error(), want) {
			t.Errorf("routes in %v without the router flavor: %v, want %q", mode, err, want)
		}
	}
	worker, _ := kubernetesServer(t, k8s.KindWorker, true)
	addr := serve(t, worker, c, c.pool)
	if got := call(dial(t, addr, c.clients[pki.RoleReader]), "Bootstrap"); got != connect.CodePermissionDenied {
		t.Errorf("bootstrap as a reader with the flavor: code %v, want permission denied", got)
	}
	if got := call(dial(t, addr, c.clients[pki.RoleAdmin]), "EtcdMembers"); got != connect.CodeFailedPrecondition {
		t.Errorf("etcd members on a worker with the flavor: code %v, want failed precondition", got)
	}
}
