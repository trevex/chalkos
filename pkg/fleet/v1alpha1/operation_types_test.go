package v1alpha1_test

import (
	"encoding/json"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// An Operation of each kind survives JSON, and a deep copy shares nothing with the original.
func TestOperationRoundTripsAndCopies(t *testing.T) {
	now := metav1.Now().Rfc3339Copy()
	prod := v1alpha1.LocalRef{Name: "prod"}
	rot := &v1alpha1.Operation{
		ObjectMeta: metav1.ObjectMeta{Name: "prod-ca", Namespace: "site"},
		Spec:       v1alpha1.OperationSpec{ClusterRef: prod, Rotate: &v1alpha1.RotateOperation{Target: "ca", FinishNow: true}},
		Status: v1alpha1.OperationStatus{
			Operation: "rotate prod/ca", Phase: v1alpha1.OperationPaused, Executor: "controller/c-0/prod-ca",
			Fence: "prod/43", Started: &now, Last: "prod/ca: every node applied the refresh phase",
			Rotation: &v1alpha1.OperationRotation{Target: "prod/ca", Begun: &now, Phase: "finish", Applied: true,
				Guard: &v1alpha1.RotationGuard{Reason: "old client certificates", Until: &now, Overridable: true}, Waiting: []string{"n"}},
			Retry: &v1alpha1.OperationRetry{At: now, Error: "w2: waiting for …"},
		},
	}
	rev := &v1alpha1.Operation{Spec: v1alpha1.OperationSpec{ClusterRef: prod, Revoke: &v1alpha1.RevokeOperation{Name: "cp2", Reason: "disk"}},
		Status: v1alpha1.OperationStatus{Revocation: &v1alpha1.OperationRevocation{IssuedBefore: &now, TrustFrom: 7, TrustTo: 8, Pushed: 5, Unreachable: []string{"w9"}}}}
	run := &v1alpha1.Operation{Spec: v1alpha1.OperationSpec{ClusterRef: prod, Run: &v1alpha1.RunOperation{
		Operation: "kubernetes/kubeconfig", Args: &apiextensionsv1.JSON{Raw: []byte(`{"user":"alice"}`)},
		Outputs: map[string]v1alpha1.OperationOutput{"kubeconfig": {Secret: &v1alpha1.LocalRef{Name: "alice-kubeconfig"}}},
	}}, Status: v1alpha1.OperationStatus{Outputs: map[string]v1alpha1.OperationOutputStatus{"kubeconfig": {SecretRef: &v1alpha1.LocalRef{Name: "alice-kubeconfig"}}}}}
	for _, o := range []*v1alpha1.Operation{rot, rev, run} {
		data, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		var back v1alpha1.Operation
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatal(err)
		}
		if again, _ := json.Marshal(&back); string(again) != string(data) {
			t.Fatalf("round trip:\n%s\n%s", data, again)
		}
	}
	c := rot.DeepCopy()
	c.Status.Rotation.Waiting[0] = "x"
	if rot.Status.Rotation.Waiting[0] != "n" {
		t.Fatal("the deep copy shares its slices with the original")
	}
	m := &v1alpha1.Machine{Status: v1alpha1.MachineStatus{OS: &v1alpha1.MachineOS{CertificateRenewAt: &now}}}
	if m.DeepCopy().Status.OS.CertificateRenewAt == m.Status.OS.CertificateRenewAt {
		t.Fatal("the deep copy shares CertificateRenewAt")
	}
}
