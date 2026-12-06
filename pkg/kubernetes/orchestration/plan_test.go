package orchestration

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/hook"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
)

// runs is a node of a test cluster: its Kubernetes kind ("" for a node without a Node document)
// and the API server and kubelet it runs.
type runs struct {
	name, kind, api, kubelet string
}

// threeAndOne is a cluster of three control planes and a worker, each on the API server and the
// kubelet given.
func threeAndOne(api, kubelet string) []runs {
	return []runs{
		{"cp1", k8s.KindControlPlane, api, kubelet},
		{"cp2", k8s.KindControlPlane, api, kubelet},
		{"cp3", k8s.KindControlPlane, api, kubelet},
		{"w1", k8s.KindWorker, api, kubelet},
	}
}

func apiServerRef(tag string) string { return "registry.k8s.io/kube-apiserver:" + tag }

// clusterDoc is a Cluster document naming the API server's image.
func clusterDoc(ref string) Document {
	return Document{APIVersion: translate.API, Kind: "Cluster", Name: "default", Spec: map[string]any{"images": map[string]any{"apiServer": ref}}}
}

// imageOf is an image's facts with a kubelet of the version.
func imageOf(kubelet string) ImageFacts {
	return ImageFacts{ImageJSON: base64.StdEncoding.EncodeToString([]byte(`{"version": "` + kubelet + `", "cni": "flannel"}`))}
}

// planOf is the plan's arguments of the nodes, those named given the API server of tag and those
// in images an image of that kubelet.
func planOf(nodes []runs, named []string, tag string, images map[string]string) PlanArgs {
	a := PlanArgs{Nodes: map[string]PlanNode{}}
	for _, n := range nodes {
		p := PlanNode{Status: NodeFacts{Kind: n.kind, Versions: Versions{APIServer: n.api, Kubelet: n.kubelet}}}
		p.Running.Image = imageOf(n.kubelet)
		p.Desired.Image = p.Running.Image
		if slices.Contains(named, n.name) {
			p.Desired.Config.Documents = []Document{clusterDoc(apiServerRef(tag))}
		}
		if v, ok := images[n.name]; ok {
			p.Desired.Image = imageOf(v)
		}
		a.Nodes[n.name] = p
	}
	return a
}

// answer is a hook result as its RunResponse.
func answer[F any](t *testing.T, r hook.Result[F]) *hookv1.RunResponse {
	t.Helper()
	h := hook.Read("test", func(_ context.Context, _ hook.Call, _ hook.None) hook.Result[F] { return r },
		hook.Reasons(QuorumAtRisk, DowngradeUnsupported, MinorSkipped, MajorDiffers, KubeletNewer, KubeletTooOld, VersionsDiffer, VersionUnknown))
	resp, err := h.Run(context.Background(), hook.Call{}, &structpb.Struct{})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// stagesOfAnswer are the names of the stages of an OK answer of the plan hook.
func stagesOfAnswer(resp *hookv1.RunResponse) []string {
	var names []string
	for _, s := range resp.GetFacts().GetFields()["stages"].GetListValue().GetValues() {
		names = append(names, s.GetStructValue().GetFields()["name"].GetStringValue())
	}
	return names
}

// Kubernetes's version skew policy for a change's API server, each rule at its boundary; a change
// that passes is the control planes' stage, then the other nodes'.
func TestPlan(t *testing.T) {
	with := func(nodes []runs, change func(n *runs)) []runs {
		nodes = slices.Clone(nodes)
		for i := range nodes {
			change(&nodes[i])
		}
		return nodes
	}
	onKubelet := func(name, kubelet string) func(*runs) {
		return func(n *runs) {
			if n.name == name {
				n.kubelet = kubelet
			}
		}
	}
	all := []string{"cp1", "cp2", "cp3", "w1"}
	twoStages := []string{"control-plane", "nodes"}
	for name, tc := range map[string]struct {
		nodes     []runs
		named     []string
		tag       string
		images    map[string]string
		downgrade bool
		stages    []string
		reason    string
		want      string
	}{
		"one minor newer":  {nodes: threeAndOne("1.37.1", "1.37.1"), named: all, tag: "v1.38.0", stages: twoStages},
		"two minors newer": {nodes: threeAndOne("1.37.1", "1.37.1"), named: all, tag: "v1.39.0", reason: MinorSkipped, want: "images.apiServer: v1.39.0 is 2 minors newer than the API server 1.37 that cp1 runs; a cluster's API servers may be at most one minor apart, so upgrade one minor at a time"},
		"one minor older":  {nodes: threeAndOne("1.38.0", "1.37.1"), named: all, tag: "v1.37.5", reason: DowngradeUnsupported, want: "images.apiServer: v1.37.5 is older than the API server 1.38 that cp1 runs, a minor downgrade, which etcd and the API server's storage versions do not support; pass --set kubernetes.allowDowngrade=true only to undo an upgrade that some control planes have not reached"},
		// allowDowngrade finishes a rollback that some control planes have not reached alone.
		"one older, allowed, none behind": {nodes: threeAndOne("1.38.0", "1.37.1"), named: all, tag: "v1.37.5", downgrade: true, reason: DowngradeUnsupported, want: "that every control plane runs"},
		"one older, allowed": {nodes: with(threeAndOne("1.38.0", "1.37.1"), func(n *runs) {
			if n.name == "cp3" {
				n.api = "1.37.5"
			}
		}), named: all, tag: "v1.37.5", downgrade: true, stages: twoStages},
		"two minors older":   {nodes: threeAndOne("1.39.0", "1.37.1"), named: all, tag: "v1.37.5", reason: MinorSkipped, want: "images.apiServer: v1.37.5 is 2 minors older than the API server 1.39 that cp1 runs; a cluster's API servers may be at most one minor apart"},
		"two older, allowed": {nodes: threeAndOne("1.39.0", "1.37.1"), named: all, tag: "v1.37.5", downgrade: true, reason: MinorSkipped, want: "is 2 minors older than the API server 1.39 that cp1 runs"},
		"a patch older":      {nodes: threeAndOne("1.37.5", "1.37.1"), named: all, tag: "v1.37.1", stages: twoStages},
		"a kubelet newer": {nodes: with(with(threeAndOne("1.38.0", "1.37.1"), onKubelet("w1", "1.38.0")), func(n *runs) {
			if n.name == "cp3" {
				n.api = "1.37.9"
			}
		}), named: all, tag: "v1.37.9", downgrade: true, reason: KubeletNewer, want: "images.apiServer: v1.37.9 is older than the kubelet 1.38 that w1 runs; a kubelet must not be newer than the API server"},
		"kubelet three older": {nodes: with(threeAndOne("1.39.0", "1.38.0"), onKubelet("w1", "1.37.0")), named: all, tag: "v1.40.0", stages: twoStages},
		"kubelet four older":  {nodes: with(threeAndOne("1.40.0", "1.38.0"), onKubelet("w1", "1.37.0")), named: all, tag: "v1.41.0", reason: KubeletTooOld, want: "images.apiServer: v1.41.0 is 4 minors newer than the kubelet 1.37 that w1 runs; a kubelet may be at most three minors older than the API server, so upgrade the nodes' images first"},
		"another major":       {nodes: threeAndOne("1.37.1", "1.37.1"), named: all, tag: "v2.0.0", reason: MajorDiffers, want: "images.apiServer: v2.0.0 is of Kubernetes 2, and cp1 runs the API server 1.37.1 and the kubelet 1.37.1"},
		// A worker given the API server before a control plane: the control planes' stage, of
		// none of the run's nodes, and the nodes' stage, which requires them at it.
		"a worker first": {nodes: []runs{
			{"cp1", k8s.KindControlPlane, "1.37.2", "1.37.1"},
			{"cp2", k8s.KindControlPlane, "1.37.1", "1.37.1"},
			{"cp3", k8s.KindControlPlane, "1.37.2", "1.37.1"},
			{"w1", k8s.KindWorker, "1.37.1", "1.37.1"},
		}, named: all, tag: "v1.37.2", stages: twoStages},
		"no API server change": {nodes: threeAndOne("1.37.2", "1.37.1"), named: all, tag: "v1.37.2", stages: nil},
		"no Cluster document":  {nodes: threeAndOne("1.37.2", "1.37.1"), stages: nil},
		"a node without Kubernetes": {nodes: append(threeAndOne("1.37.1", "1.37.1"), runs{"n1", "", "", ""}),
			named: all, tag: "v1.37.2", stages: twoStages},
		"no version tag": {nodes: threeAndOne("1.37.1", "1.37.1"), named: all, tag: "latest", reason: VersionUnknown, want: "cp1: its config: images.apiServer: "},
		// An upgrade's kubelet: no newer than the oldest API server the control planes run, unless
		// the config takes them to its minor first.
		"a kubelet a minor newer": {nodes: threeAndOne("1.37.2", "1.37.1"), named: all, tag: "v1.37.2", images: map[string]string{"w1": "1.38.0"}, reason: KubeletNewer,
			want: "w1: the image's kubelet 1.38.0 would be newer than the API server 1.37.2 that cp1 runs, the oldest of the cluster; upgrade the control plane first: name the new release's images in the Cluster document and deliver it with chalkctl config apply"},
		"a kubelet a patch newer": {nodes: threeAndOne("1.37.2", "1.37.1"), named: all, tag: "v1.37.2", images: map[string]string{"w1": "1.37.5"}},
		"a kubelet of another major": {nodes: threeAndOne("2.0.0", "1.37.1"), images: map[string]string{"w1": "1.37.5"}, reason: MajorDiffers,
			want: "w1: the image's kubelet 1.37.5 is of Kubernetes 1, and the API server 2.0.0 that cp1 runs, the oldest of the cluster, of Kubernetes 2; a kubelet and its API server are of one major release"},
		"the oldest API server": {nodes: []runs{
			{"cp1", k8s.KindControlPlane, "1.38.0", "1.37.1"},
			{"cp2", k8s.KindControlPlane, "1.37.2", "1.37.1"},
			{"w1", k8s.KindWorker, "1.38.0", "1.37.1"},
		}, images: map[string]string{"cp1": "1.38.0"}, reason: KubeletNewer, want: "cp1: the image's kubelet 1.38.0 would be newer than the API server 1.37.2 that cp2 runs"},
		"no control plane":         {nodes: []runs{{"w1", k8s.KindWorker, "1.37.1", "1.37.1"}}, images: map[string]string{"w1": "1.38.0"}},
		"a node without a kubelet": {nodes: append(threeAndOne("1.37.1", "1.37.1"), runs{"n1", "", "", ""}), images: map[string]string{"n1": "1.38.0"}},
		// The minor upgrade of control planes and kubelets in one run: the control planes' config on
		// the images they run, then every node's image.
		"a minor upgrade with its kubelets": {nodes: threeAndOne("1.37.3", "1.37.3"), named: all, tag: "v1.38.1",
			images: map[string]string{"cp1": "1.38.1", "cp2": "1.38.1", "cp3": "1.38.1", "w1": "1.38.1"}, stages: []string{"control-plane", "kubelets"}},
		"a minor upgrade, kubelets after": {nodes: threeAndOne("1.37.3", "1.37.3"), named: all, tag: "v1.38.1",
			images: map[string]string{"w1": "1.37.4"}, stages: twoStages},
	} {
		t.Run(name, func(t *testing.T) {
			a := planOf(tc.nodes, tc.named, tc.tag, tc.images)
			a.Flags.AllowDowngrade = tc.downgrade
			resp := answer(t, Plan(a))
			if tc.reason != "" {
				got := resp.GetReason().GetDomain() + "/" + resp.GetReason().GetReason()
				if resp.Result != hookv1.RunResponse_RESULT_DENIED || got != tc.reason || !strings.Contains(resp.Message, tc.want) {
					t.Fatalf("Plan = %s %s %q, want DENIED %s %q", resp.Result, got, resp.Message, tc.reason, tc.want)
				}
				return
			}
			if resp.Result != hookv1.RunResponse_RESULT_OK || !slices.Equal(stagesOfAnswer(resp), tc.stages) {
				t.Fatalf("Plan = %s %q, stages %q; want OK and %q", resp.Result, resp.Message, stagesOfAnswer(resp), tc.stages)
			}
		})
	}
	// The nodes of a change get one API server.
	a := planOf(threeAndOne("1.37.1", "1.37.1"), nil, "", nil)
	for name, tag := range map[string]string{"cp1": "v1.37.2", "cp2": "v1.37.3"} {
		n := a.Nodes[name]
		n.Desired.Config.Documents = []Document{clusterDoc(apiServerRef(tag))}
		a.Nodes[name] = n
	}
	want := "the config names the API server 1.37.2 for cp1 and 1.37.3 for cp2; deliver one version at a time"
	if resp := answer(t, Plan(a)); resp.Message != want || resp.GetReason().GetReason() != "VERSIONS_DIFFER" {
		t.Errorf("two versions: %s %q, want %q", resp.Result, resp.Message, want)
	}
}

// The stages of a change that takes the cluster to a new API server: what they select, the image
// and config they give, and what requires and done read.
func TestPlanStages(t *testing.T) {
	a := planOf(threeAndOne("1.37.3", "1.37.3"), []string{"cp1", "cp2", "cp3", "w1"}, "v1.38.1", map[string]string{"cp1": "1.38.1", "w1": "1.38.1"})
	resp := answer(t, Plan(a))
	data, err := resp.Facts.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var got PlanFacts
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	versions := map[string]any{"apiServer": "1.38.1"}
	want := []PlanStage{
		{Name: "control-plane", Select: "role.coordinator", Config: "desired", Image: "running", Done: atNewAPIServer, Versions: versions},
		{Name: "kubelets", Select: "true", Config: "desired", Image: "desired", Requires: atNewAPIServer, Versions: versions},
	}
	if !reflect.DeepEqual(got.Stages, want) {
		t.Errorf("stages\n%+v, want\n%+v", got.Stages, want)
	}
}
