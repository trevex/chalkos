package orchestration

import (
	"testing"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
)

// A node's facts: a control plane's with its etcd part and its components' versions, a worker's
// with its kubelet and the API server its config names, a joining node's phase.
func TestFacts(t *testing.T) {
	etcd := NodeEtcd{Member: true, Voter: true, Leader: true, Healthy: true, ClusterID: "8f3a1c62d0e94b17"}
	cp := Facts(&kubernetesv1.StatusResponse{
		Kind: k8s.KindControlPlane, Phase: kubernetesv1.Phase_PHASE_BOOTSTRAPPED, NodeReady: "True", Vip: "holder",
		ApiServerVersion: "1.37.3", KubeletVersion: "1.37.2", AddonsApplied: true, ControlPlaneCurrent: true,
		ControlPlaneStaticPods: []*kubernetesv1.ControlPlanePod{
			{Name: "kube-apiserver", Image: "registry.k8s.io/kube-apiserver:v1.37.3"},
			{Name: "kube-controller-manager", Image: "registry.k8s.io/kube-controller-manager:v1.37.3"},
			{Name: "kube-scheduler", Image: "registry.k8s.io/kube-scheduler:v1.37.1"},
			{Name: "etcd", Image: "registry.k8s.io/etcd:3.6.4-0"},
		},
	}, etcd)
	want := NodeFacts{Kind: k8s.KindControlPlane, Phase: "bootstrapped", NodeReady: "True",
		Versions:      Versions{APIServer: "1.37.3", ControllerManager: "1.37.3", Scheduler: "1.37.1", Kubelet: "1.37.2"},
		AddonsApplied: true, Etcd: etcd, VIP: VIP{Holder: true}, ControlPlaneCurrent: true}
	if cp != want {
		t.Errorf("a control plane's facts\n%+v, want\n%+v", cp, want)
	}
	w := Facts(&kubernetesv1.StatusResponse{Kind: k8s.KindWorker, Phase: kubernetesv1.Phase_PHASE_JOINED, NodeReady: "False", ApiServerVersion: "1.37.3", KubeletVersion: "1.37.2"}, NodeEtcd{})
	if want := (NodeFacts{Kind: k8s.KindWorker, Phase: "joined", NodeReady: "False", Versions: Versions{APIServer: "1.37.3", Kubelet: "1.37.2"}}); w != want {
		t.Errorf("a worker's facts %+v, want %+v", w, want)
	}
	if j := Facts(&kubernetesv1.StatusResponse{Kind: k8s.KindControlPlane, Phase: kubernetesv1.Phase_PHASE_JOINING}, NodeEtcd{Member: true, Learner: true}); j.Phase != "joining" || !j.Etcd.Learner || j.Etcd.Voter {
		t.Errorf("a joining node's facts %+v", j)
	}
	if n := Facts(&kubernetesv1.StatusResponse{}, NodeEtcd{}); n.Phase != "" || n.Kind != "" {
		t.Errorf("no status: %+v", n)
	}
}
