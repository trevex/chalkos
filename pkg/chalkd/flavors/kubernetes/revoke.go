package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/hook"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	kapply "github.com/trevex/chalkos/pkg/kubernetes/apply"
	"github.com/trevex/chalkos/pkg/kubernetes/revoked"
)

// revokeRetry is when chalkctl asks again after a revoke that failed for a reason of the control
// plane's own, such as an API server that does not answer.
const revokeRetry = 10 * time.Second

// revokeReasons are the refusals of the revoke hook.
var revokeReasons = []string{k8s.ReasonNotAControlPlane.String(), k8s.ReasonRevokedListFull.String(), k8s.ReasonBadNodeName.String()}

// revoke is the Kubernetes part of a revocation list's entry. A retired name is added to the
// names the API server's admission policy refuses, and its Node is deleted: the name is never
// issued again, so its kubelet is shut out for good. A cutoff needs nothing, since a node
// reinstalled under its name keeps it. A name listed already is enforced and its Node deleted
// again, so the same call repairs one that failed half-way.
func (p *Plugin) revoke(ctx context.Context, c hook.Call, a k8s.RevokeArgs) hook.Result[struct{}] {
	if !a.Retired {
		return hook.OK(struct{}{}, "a cutoff needs nothing from Kubernetes")
	}
	if err := checkNodeName(a.Node); err != nil {
		return hook.Denied[struct{}](k8s.ReasonBadNodeName.String(), "%v", err)
	}
	// A bootstrapped control plane's API server keeps the retired names.
	cs, _, err := p.k.apiClient(p.k.etcdMember)
	if rpc.CodeOf(err) == connect.CodeFailedPrecondition {
		return hook.Denied[struct{}](k8s.ReasonNotAControlPlane.String(), "%v", err)
	}
	if err != nil {
		return hook.Retry[struct{}](revokeRetry, "%v", err)
	}
	// The API server compiles no policy whose list is past the limit, and retired names are never
	// dropped, so the list's room is checked before the name is added.
	full := func(l revoked.List) error {
		if n := revoked.LiteralLength(l); n > revoked.MaxLiteralLength {
			return &listFullError{fmt.Sprintf("retiring %s would make the admission policy's list of the %d retired names %d characters long, past the %d chalkos allows below the API server's limit on an expression",
				a.Node, len(l), n, revoked.MaxLiteralLength)}
		}
		return nil
	}
	added, err := revoked.Add(ctx, cs, a.Node, full)
	if lf, ok := errors.AsType[*listFullError](err); ok {
		return hook.Denied[struct{}](k8s.ReasonRevokedListFull.String(), "%s", lf.msg)
	}
	if err != nil {
		return hook.Retry[struct{}](revokeRetry, "%v", err)
	}
	if err := kapply.EnforceRevoked(ctx, cs); err != nil {
		return hook.Retry[struct{}](revokeRetry, "%s is listed, but the API server's admission policy was not updated: %v", a.Node, err)
	}
	deleted := true
	switch err := cs.CoreV1().Nodes().Delete(ctx, a.Node, metav1.DeleteOptions{}); {
	case apierrors.IsNotFound(err):
		deleted = false
	case err != nil:
		return hook.Retry[struct{}](revokeRetry, "%s is listed, but deleting its Node failed: %v", a.Node, err)
	}
	msg := a.Node + " added to the admission-policy list"
	if !added {
		msg = a.Node + " is in the admission-policy list already"
	}
	if deleted {
		msg += "; its Node deleted"
	}
	c.Log.Info("retired a node name", "node", a.Node, "added", added, "nodeDeleted", deleted)
	return hook.OK(struct{}{}, "%s", msg)
}

// listFullError is the refusal of a name the retired names' list has no room for.
type listFullError struct{ msg string }

func (e *listFullError) Error() string { return e.msg }

// revokedStatus lists the retired names in a bootstrapped control plane's status, with how full
// their list is, or why they could not be read.
func (k *side) revokedStatus(ctx context.Context, st *kubernetesv1.StatusResponse) {
	st.RevokedListCapacity = revoked.MaxLiteralLength
	cs, _, err := k.apiClient(k.controlPlane)
	var list revoked.List
	if err == nil {
		list, err = revoked.Load(ctx, cs)
	}
	if err != nil {
		st.RevokedNodesError = err.Error()
		return
	}
	for _, name := range list {
		st.RevokedNodes = append(st.RevokedNodes, &kubernetesv1.RevokedNode{Name: name})
	}
	st.RevokedListLength = uint32(revoked.LiteralLength(list))
}

// checkNodeName refuses what is no Kubernetes node name, which no list or Node would ever match,
// such as W1 for w1.
func checkNodeName(name string) error {
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		return rpc.Errorf(connect.CodeInvalidArgument, "the node name %q is invalid: %s", name, strings.Join(errs, "; "))
	}
	return nil
}
