package kubernetes

import (
	"testing"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
)

// StaticPod finds a component's static pod in a status, and none in a status without it.
func TestStaticPod(t *testing.T) {
	st := &kubernetesv1.StatusResponse{ControlPlaneStaticPods: []*kubernetesv1.ControlPlanePod{
		{Name: APIServer, Ready: true},
		{Name: Scheduler, Message: "kube-scheduler is not Ready"},
		{Name: Etcd, Ready: true},
	}}
	if p := StaticPod(st, Etcd); p == nil || !p.GetReady() {
		t.Errorf("etcd's pod = %v", p)
	}
	if p := StaticPod(st, APIServer); p == nil || !p.GetReady() {
		t.Errorf("the API server's pod = %v", p)
	}
	if p := StaticPod(st, Scheduler); p.GetMessage() != "kube-scheduler is not Ready" {
		t.Errorf("the scheduler's pod = %v", p)
	}
	if p := StaticPod(st, ControllerManager); p != nil {
		t.Errorf("the controller-manager's pod = %v, want none", p)
	}
	if p := StaticPod(nil, APIServer); p != nil {
		t.Errorf("a nil status has the pod %v", p)
	}
}
