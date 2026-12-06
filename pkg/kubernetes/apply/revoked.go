package apply

import (
	"context"
	"fmt"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/trevex/chalkos/pkg/kubernetes/revoked"
)

// enforceAttempts bounds how often EnforceRevoked applies the policy while the list keeps
// changing.
const enforceAttempts = 5

// EnforceRevoked applies the admission policy that shuts out the nodes of retired names, naming
// those listed now, and its binding. Another control plane may change the list and apply its own
// policy meanwhile, and the last policy applied wins; so the list is read again after each
// apply, and the policy applied again until it names the names listed last.
func EnforceRevoked(ctx context.Context, cs kubernetes.Interface) error {
	var applied revoked.List
	for i := range enforceAttempts {
		l, err := revoked.Load(ctx, cs)
		if err != nil {
			return err
		}
		if i > 0 && slices.Equal(l, applied) {
			return nil
		}
		if err := applyRevoked(ctx, cs, l); err != nil {
			return err
		}
		applied = l
	}
	return fmt.Errorf("the retired names changed %d times while their admission policy was applied; apply it again", enforceAttempts)
}

// applyRevoked applies the policy naming the list, then its binding, with server-side apply.
func applyRevoked(ctx context.Context, cs kubernetes.Interface, l revoked.List) error {
	policy, binding := revoked.Policy(l)
	opts := metav1.ApplyOptions{FieldManager: FieldManager, Force: true}
	if _, err := cs.AdmissionregistrationV1().ValidatingAdmissionPolicies().Apply(ctx, policy, opts); err != nil {
		return fmt.Errorf("apply the retired names' admission policy: %w", err)
	}
	if _, err := cs.AdmissionregistrationV1().ValidatingAdmissionPolicyBindings().Apply(ctx, binding, opts); err != nil {
		return fmt.Errorf("apply the retired names' admission policy binding: %w", err)
	}
	return nil
}
