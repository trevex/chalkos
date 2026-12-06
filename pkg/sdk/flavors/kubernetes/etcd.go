package kubernetes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/types/known/structpb"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/client"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	"github.com/trevex/chalkos/pkg/sdk/hookcall"
)

// TryNextControlPlane reports whether another control plane may answer where one failed with
// err: one that is down, one that is no etcd member, as before it joined, or a hook that asked to
// be called again, as while its etcd member does not answer.
func TryNextControlPlane(err error) bool {
	if denied, ok := errors.AsType[*hookcall.Denied](err); ok {
		return denied.Reason == korch.NotEtcdMember
	}
	if _, ok := errors.AsType[*hookcall.Retry](err); ok {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
		return true
	case connect.CodeFailedPrecondition:
		return NotEtcdMember(err)
	}
	return false
}

// NotEtcdMember reports whether chalkd refused a request because the node is no etcd member: an
// RPC by the NotEtcdMember detail of its error, a hook by its NOT_ETCD_MEMBER denial.
func NotEtcdMember(err error) bool {
	if denied, ok := errors.AsType[*hookcall.Denied](err); ok {
		return denied.Reason == korch.NotEtcdMember
	}
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok {
		return false
	}
	for _, d := range ce.Details() {
		if v, err := connectproto.UnmarshalErrorDetail(d); err == nil {
			if _, ok := v.(*kubernetesv1.NotEtcdMember); ok {
				return true
			}
		}
	}
	return false
}

// EtcdRun is the run chalkctl's etcd commands name in their calls of the etcd hooks, under which
// chalkd keeps the result of a write hook.
const EtcdRun = "chalkctl-etcd"

// CallEtcdHook calls the Kubernetes hook on the control plane conn reaches, with the arguments,
// about target, and decodes its facts into facts when not nil. A write hook's call is a step of
// EtcdRun of its own. DENIED and RETRY are hookcall's errors.
func CallEtcdHook(ctx context.Context, conn *client.Conn, hook, target string, args, facts any) error {
	data, err := json.Marshal(args)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	in, err := structpb.NewStruct(m)
	if err != nil {
		return err
	}
	id := make([]byte, 8)
	rand.Read(id)
	answer, err := hookcall.Call(ctx, conn, hookcall.Request{
		Hook: hook, Run: EtcdRun, Step: fmt.Sprintf("%s/%s/%s", hook, target, hex.EncodeToString(id)), Target: target, Args: in,
	})
	if err != nil || facts == nil {
		return err
	}
	if data, err = json.Marshal(answer.Facts); err != nil {
		return err
	}
	return json.Unmarshal(data, facts)
}

// EtcdMembers are etcd's members as the etcd-members hook of the control plane conn reaches
// answers them, with their health.
func EtcdMembers(ctx context.Context, conn *client.Conn) (korch.EtcdMembers, error) {
	var m korch.EtcdMembers
	err := CallEtcdHook(ctx, conn, "etcd-members", "", struct{}{}, &m)
	return m, err
}
