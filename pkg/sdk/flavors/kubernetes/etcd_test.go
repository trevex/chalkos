package kubernetes_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/sdk/hookcall"
)

// A client moves on to the next control plane when one is unavailable or is no etcd member, and
// stops at any other answer.
func TestTryNextControlPlane(t *testing.T) {
	notMember := connect.NewError(connect.CodeFailedPrecondition, "the node is not an etcd member; ask another control-plane node")
	detail, err := connectproto.NewErrorDetail(&kubernetesv1.NotEtcdMember{})
	if err != nil {
		t.Fatal(err)
	}
	notMember = notMember.WithDetail(detail)
	for _, tc := range []struct {
		err  error
		next bool
	}{
		{connect.NewError(connect.CodeUnavailable, "connection refused"), true},
		{connect.NewError(connect.CodeDeadlineExceeded, "timeout"), true},
		{notMember, true},
		{&hookcall.Denied{Hook: "etcd-members", Reason: korch.NotEtcdMember, Message: "the node is not an etcd member"}, true},
		{&hookcall.Retry{Hook: "etcd-members", Message: "etcd does not answer"}, true},
		{&hookcall.Denied{Hook: "etcd-remove-member", Reason: korch.QuorumAtRisk, Message: "removing cp2 would leave etcd without a healthy quorum"}, false},
		// The message alone does not tell the client to move on.
		{connect.NewError(connect.CodeFailedPrecondition, "the node is not an etcd member; ask another control-plane node"), false},
		{connect.NewError(connect.CodeFailedPrecondition, "removing cp2 would leave etcd without a healthy quorum; pass --ignore-quorum to remove it anyway"), false},
		{connect.NewError(connect.CodeNotFound, "etcd has no member cp9"), false},
		{errors.New("certificate mismatch"), false},
	} {
		if got := sdkkubernetes.TryNextControlPlane(tc.err); got != tc.next {
			t.Errorf("TryNextControlPlane(%v) = %v, want %v", tc.err, got, tc.next)
		}
	}
}

// The last voter of etcd does not leave it, and etcd keeps it as a member.
func TestEtcdLeaveRefusedForTheLastVoter(t *testing.T) {
	t.Parallel()
	conn, _ := etcdMember(t)
	err := sdkkubernetes.CallEtcdHook(context.Background(), conn, "etcd-leave", "", korch.LeaveArgs{}, nil)
	if denied, ok := errors.AsType[*hookcall.Denied](err); !ok || denied.Reason != korch.Refused || !strings.Contains(err.Error(), "last voter") {
		t.Errorf("leaving as the last voter: %v", err)
	}
	m, err := sdkkubernetes.EtcdMembers(context.Background(), conn)
	if err != nil || len(m.Members) != 1 {
		t.Errorf("members after a refused leave: %v, %v", m, err)
	}
}
