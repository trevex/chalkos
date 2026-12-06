package orchestration

import (
	"strings"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/imageref"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
)

// NodeFacts are what the facts hook answers of a node, which a descriptor reads as
// node.status.kubernetes. Every field is given on every node, empty where it does not apply, so an
// expression reads it on any node.
type NodeFacts struct {
	// Kind is "control-plane", "worker", or "" on a node whose config gives no cluster.
	Kind string `json:"kind"`
	// Phase is where the node stands, in lower case: "preparing", "waiting", "joining",
	// "bootstrapped", "etcd_data_missing", "left", "joined", "preparation_failed", "no_cluster".
	Phase string `json:"phase"`
	// NodeReady is the status of the Node's Ready condition: True, False or Unknown, or why it
	// could not be read.
	NodeReady string   `json:"nodeReady"`
	Versions  Versions `json:"versions"`
	// AddonsApplied is set on a bootstrapped control plane once its loop applied the add-ons.
	AddonsApplied bool     `json:"addonsApplied"`
	Etcd          NodeEtcd `json:"etcd"`
	VIP           VIP      `json:"vip"`
	// ControlPlaneCurrent is set on a bootstrapped control plane while its API server and etcd
	// serve the certificates it holds and its API server answers ready.
	ControlPlaneCurrent bool `json:"controlPlaneCurrent"`
}

// Versions are the releases the node runs, as 1.37.3: the API server its running config names,
// on every node; the controller manager and the scheduler its static pods run, on a control
// plane; its image's kubelet.
type Versions struct {
	APIServer         string `json:"apiServer"`
	ControllerManager string `json:"controllerManager"`
	Scheduler         string `json:"scheduler"`
	Kubelet           string `json:"kubelet"`
}

// NodeEtcd is the node's part in etcd: whether it is a member, a voter or a learner, whether it
// leads and is healthy, and the cluster's ID as 16 hex digits.
type NodeEtcd struct {
	Member    bool   `json:"member"`
	Voter     bool   `json:"voter"`
	Learner   bool   `json:"learner"`
	Leader    bool   `json:"leader"`
	Healthy   bool   `json:"healthy"`
	ClusterID string `json:"clusterId"`
}

// VIP is whether the node holds the cluster's VIPs.
type VIP struct {
	Holder bool `json:"holder"`
}

// ControlPlane is the kind of a control plane in a node's facts; the status, as the config,
// names it k8s.KindControlPlane.
const ControlPlane = "control-plane"

// Facts are a node's facts from its Kubernetes status and its part in etcd.
func Facts(st *kubernetesv1.StatusResponse, etcd NodeEtcd) NodeFacts {
	kind := st.GetKind()
	if kind == k8s.KindControlPlane {
		kind = ControlPlane
	}
	f := NodeFacts{
		Kind:      kind,
		Phase:     strings.ToLower(strings.TrimPrefix(st.GetPhase().String(), "PHASE_")),
		NodeReady: st.GetNodeReady(),
		Versions: Versions{
			APIServer: st.GetApiServerVersion(),
			Kubelet:   st.GetKubeletVersion(),
		},
		AddonsApplied:       st.GetAddonsApplied(),
		Etcd:                etcd,
		VIP:                 VIP{Holder: st.GetVip() == "holder"},
		ControlPlaneCurrent: st.GetControlPlaneCurrent(),
	}
	if st.GetPhase() == kubernetesv1.Phase_PHASE_UNSPECIFIED {
		f.Phase = ""
	}
	for _, p := range st.GetControlPlaneStaticPods() {
		switch p.GetName() {
		case "kube-controller-manager":
			f.Versions.ControllerManager = Release(p.GetImage())
		case "kube-scheduler":
			f.Versions.Scheduler = Release(p.GetImage())
		}
	}
	return f
}

// Release is the release an image reference's tag names, as 1.37.3; "" without one.
func Release(ref string) string {
	r, err := imageref.Parse(ref)
	if err != nil {
		return ""
	}
	v, err := r.Version()
	if err != nil {
		return ""
	}
	return v.Release()
}
