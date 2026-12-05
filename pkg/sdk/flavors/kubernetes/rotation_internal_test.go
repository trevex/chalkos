package kubernetes

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
)

// runsOn confirms a control plane that reports the expectations once it is bootstrapped and its
// control plane current; one that still prepares, or whose control plane is not current, is
// not confirmed although its status reports the new values.
func TestRunsOn(t *testing.T) {
	s := secretstest.Kubernetes(t, "lab", time.Now())
	want, err := expectations(s, "lab", TargetEncryptionKey, k8s.KindControlPlane)
	if err != nil {
		t.Fatal(err)
	}
	st := &nodev1.StatusResponse{}
	for _, e := range want {
		st.Trust = append(st.Trust, &nodev1.TrustStatus{Name: e.name, Fingerprints: e.values, Issuing: e.issuing})
	}
	for name, tc := range map[string]struct {
		k    *kubernetesv1.StatusResponse
		want string
	}{
		"current":   {&kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_BOOTSTRAPPED, ControlPlane: "current", ControlPlaneCurrent: true}, ""},
		"preparing": {&kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_PREPARING, State: "no share"}, "Kubernetes: no share"},
		"not current": {&kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_BOOTSTRAPPED, ControlPlane: "kube-apiserver runs on files the node replaced"},
			"control plane: kube-apiserver runs on files the node replaced"},
	} {
		t.Run(name, func(t *testing.T) {
			status := func(context.Context, string) (*kubernetesv1.StatusResponse, error) { return tc.k, nil }
			err := runsOn(want, status)(context.Background(), "cp1", st)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
	// A control plane with a pending granted unit is not confirmed, and the guard on the old key
	// names the unit rather than the key.
	st.Materials = &nodev1.MaterialsStatus{PendingUnits: []string{"backup.service"}}
	current := func(context.Context, string) (*kubernetesv1.StatusResponse, error) {
		return &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_BOOTSTRAPPED, ControlPlaneCurrent: true}, nil
	}
	err = runsOn(want, current)(context.Background(), "cp1", st)
	if _, ok := errors.AsType[*rotation.PendingUnitsError](err); !ok {
		t.Fatalf("err = %v, want the pending unit", err)
	}
	if got := notUsingTheNewKey("cp1", "encryption key", err); !strings.HasPrefix(got, "cp1 holds the new encryption key, but backup.service failed or did not restart") {
		t.Errorf("guard reason %q", got)
	}
}
