package kubernetes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
)

// errStale stands in for the refusal of a call whose fencing token is no longer the node's newest.
var errStale = errors.New("stale fence")

// staleCtx is the context of a call whose fencing token a newer one replaced while it waited.
func staleCtx() context.Context {
	return rpc.WithFenceCheck(context.Background(), func() error { return errStale })
}

// The fenced handlers that hold the node's changes' lock check the call's token once they hold it,
// and change nothing when it is stale.
func TestFencedHandlersCheckTheTokenUnderTheLock(t *testing.T) {
	t.Run("renew kubelet serving", func(t *testing.T) {
		s, r := kubernetesNode(t, k8s.KindWorker, true)
		serving := filepath.Join(s.k.state.KubeletPKI, "kubelet-server-2026-10-08.pem")
		write(t, serving, "pem")
		if _, err := rotationStep(staleCtx(), s, kubernetesv1.RotationStep_ROTATION_STEP_RENEW_KUBELET_SERVING); !errors.Is(err, errStale) {
			t.Errorf("renewal: %v", err)
		}
		if _, err := os.Stat(serving); err != nil {
			t.Errorf("the serving certificate: %v", err)
		}
		if slices.Contains(r.Calls, "systemctl restart kubelet.service") {
			t.Error("the kubelet restarted")
		}
	})
	t.Run("etcd leave", func(t *testing.T) {
		s, _, _ := memberNode(t, "cp2")
		if _, err := s.EtcdLeave(staleCtx(), &kubernetesv1.EtcdLeaveRequest{}); !errors.Is(err, errStale) {
			t.Errorf("leave: %v", err)
		}
		if !exists(s.k.state.BootstrappedMarker()) {
			t.Error("the node left")
		}
	})
	t.Run("etcd remove member", func(t *testing.T) {
		s, _, _ := memberNode(t, "cp2")
		if _, err := s.EtcdRemoveMember(staleCtx(), &kubernetesv1.EtcdRemoveMemberRequest{Member: "cp2"}); !errors.Is(err, errStale) {
			t.Errorf("remove: %v", err)
		}
		if list := etcdMembers(t, s); len(list) != 2 {
			t.Errorf("members %v, want both", list)
		}
	})
}
