package orchestration

import (
	"encoding/base64"
	"fmt"
	"maps"
	"slices"

	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/imageref"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
)

// PlanArgs are the plan hook's: every node of the cluster the run read, with the config and image
// it runs and is given and its facts, and the run's flags.
type PlanArgs struct {
	Nodes map[string]PlanNode `json:"nodes"`
	Flags Flags               `json:"flags"`
}

// Flags are the Kubernetes descriptor's flags.
type Flags struct {
	AllowDowngrade bool `json:"allowDowngrade"`
	DeleteEmptyDir bool `json:"deleteEmptyDir"`
}

// PlanNode is a node of the plan's arguments.
type PlanNode struct {
	Running PlanState `json:"running"`
	Desired PlanState `json:"desired"`
	Status  NodeFacts `json:"status"`
}

// PlanState is a node's config and image: those it runs, or those the run gives it.
type PlanState struct {
	Config PlanConfig `json:"config"`
	Image  ImageFacts `json:"image"`
}

// PlanConfig is a node's config as a descriptor reads it.
type PlanConfig struct {
	Version   string     `json:"version"`
	Documents []Document `json:"documents"`
}

// Document is a document of a node's config.
type Document struct {
	APIVersion string         `json:"apiVersion"`
	Kind       string         `json:"kind"`
	Name       string         `json:"name"`
	Spec       map[string]any `json:"spec"`
}

// ImageFacts are an image's Kubernetes facts as a descriptor reads them: its image.json in base64;
// empty for an image without them.
type ImageFacts struct {
	ImageJSON string `json:"imageJson,omitempty"`
}

// PlanFacts are the plan hook's answer: the stages, in the engine's stage format.
type PlanFacts struct {
	Stages []PlanStage `json:"stages"`
}

// PlanStage is a stage of the plan: the nodes select holds for get the desired config and the
// image named, once requires holds; a stage whose done holds is skipped.
type PlanStage struct {
	Name     string         `json:"name"`
	Select   string         `json:"select"`
	Config   string         `json:"config"`
	Image    string         `json:"image"`
	Requires string         `json:"requires,omitempty"`
	Done     string         `json:"done,omitempty"`
	Versions map[string]any `json:"versions,omitempty"`
}

// atNewAPIServer holds when every bootstrapped control plane's running config names the stage's
// API server.
const atNewAPIServer = `cluster.nodes.filter(n, n.role.coordinator && n.status.kubernetes.phase == "bootstrapped").all(n, n.status.kubernetes.versions.apiServer == stage.versions.apiServer)`

// planNode is what Plan reads of a node of the cluster.
type planNode struct {
	name, kind string
	// api and kubelet are what it runs; zero when unknown.
	api, kubelet imageref.Version
	// wantAPI is the API server its desired config names, and wantsAPI whether it names one;
	// newKubelet its desired image's kubelet when the image changes.
	wantAPI    imageref.Version
	wantsAPI   bool
	newKubelet *imageref.Version
}

// Plan splits a change of the cluster into stages when it changes the API server, patch releases
// included: the control planes first, one at a time as the descriptor orders them, then the other
// nodes once every control plane runs the new API server. When an upgrade's
// kubelet would be newer than the API servers the control planes run, the control planes get the
// config on the images they run first, and every node the image after. A change that leaves the
// API server is no stage.
//
// It denies, holding the API server the desired config names to Kubernetes's version skew policy
// against what the nodes run: two versions named (VERSIONS_DIFFER); another major
// (MAJOR_DIFFERS); a minor skipped either way (MINOR_SKIPPED); a minor downgrade
// (DOWNGRADE_UNSUPPORTED) unless allowDowngrade is set and a control plane still runs the older
// minor, as when a rollback is finished; a kubelet newer than the API server (KUBELET_NEWER) or
// more than three minors older (KUBELET_TOO_OLD); and a version it cannot read (VERSION_UNKNOWN).
func Plan(a PlanArgs) hook.Result[PlanFacts] {
	var nodes []planNode
	for _, name := range slices.Sorted(maps.Keys(a.Nodes)) {
		n, err := readPlanNode(name, a.Nodes[name])
		if err != nil {
			return hook.Denied[PlanFacts](VersionUnknown, "%s: %v", name, err)
		}
		if n.kind != "" {
			nodes = append(nodes, n)
		}
	}
	var next imageref.Version
	first := ""
	for _, n := range nodes {
		switch {
		case !n.wantsAPI:
		case first == "":
			next, first = n.wantAPI, n.name
		case n.wantAPI != next:
			return hook.Denied[PlanFacts](VersionsDiffer, "the config names the API server %s for %s and %s for %s; deliver one version at a time", next.Release(), first, n.wantAPI.Release(), n.name)
		}
	}
	bounded := false
	for _, n := range nodes {
		bounded = bounded || first != "" && n.api != (imageref.Version{}) && n.api != next
	}
	if !bounded {
		return checkKubelets(nodes)
	}
	if r := checkAPIServer(nodes, next, a.Flags.AllowDowngrade); r != nil {
		return *r
	}
	return hook.OK(PlanFacts{Stages: stagesOf(nodes, next)}, "the API server goes to %s", next.Release())
}

// readPlanNode reads the versions of a node of the plan's arguments.
func readPlanNode(name string, p PlanNode) (planNode, error) {
	n := planNode{name: name, kind: p.Status.Kind}
	var err error
	if v := p.Status.Versions.APIServer; v != "" {
		if n.api, err = imageref.ParseVersion(v); err != nil {
			return n, fmt.Errorf("the API server it runs: %w", err)
		}
	}
	if v := p.Status.Versions.Kubelet; v != "" {
		if n.kubelet, err = imageref.ParseVersion(v); err != nil {
			return n, fmt.Errorf("the kubelet it runs: %w", err)
		}
	}
	if n.wantAPI, n.wantsAPI, err = apiServerIn(p.Desired.Config.Documents); err != nil {
		return n, fmt.Errorf("its config: %w", err)
	}
	if p.Desired.Image.ImageJSON != "" && p.Desired.Image.ImageJSON != p.Running.Image.ImageJSON {
		data, err := base64.StdEncoding.DecodeString(p.Desired.Image.ImageJSON)
		if err != nil {
			return n, fmt.Errorf("the image's facts: %w", err)
		}
		img, err := k8s.ParseImage(data)
		if err != nil {
			return n, fmt.Errorf("the image's image.json: %w", err)
		}
		v, err := imageref.ParseVersion(img.Version)
		if err != nil {
			return n, fmt.Errorf("the image's kubelet: %w", err)
		}
		n.newKubelet = &v
	}
	return n, nil
}

// apiServerIn is the version of the API server the Cluster document of docs names; false without
// one.
func apiServerIn(docs []Document) (imageref.Version, bool, error) {
	for _, d := range docs {
		if d.APIVersion != translate.API || d.Kind != "Cluster" {
			continue
		}
		images, _ := d.Spec["images"].(map[string]any)
		ref, _ := images["apiServer"].(string)
		v, err := k8s.Images{KubeAPIServer: ref}.APIServerVersion()
		return v, err == nil, err
	}
	return imageref.Version{}, false, nil
}

// extreme is the node of kind ("" for any) whose version of what pick reads is the oldest, or
// with newest the newest, in name order on a tie; nil when none is of kind or knows it.
func extreme(nodes []planNode, kind string, pick func(planNode) imageref.Version, newest bool) *planNode {
	var best *planNode
	for i := range nodes {
		n := &nodes[i]
		if kind != "" && n.kind != kind || pick(*n) == (imageref.Version{}) {
			continue
		}
		if best == nil {
			best = n
			continue
		}
		d := pick(*n).Minors(pick(*best))
		if newest && d > 0 || !newest && d < 0 {
			best = n
		}
	}
	return best
}

func apiServer(n planNode) imageref.Version { return n.api }

// kubeletAfter is the kubelet the node runs once the run gave it its image.
func kubeletAfter(n planNode) imageref.Version {
	if n.newKubelet != nil {
		return *n.newKubelet
	}
	return n.kubelet
}

// checkKubelets refuses an image whose kubelet would be newer than the oldest API server the
// control planes run, minor releases compared, or of another major.
func checkKubelets(nodes []planNode) hook.Result[PlanFacts] {
	oldest := extreme(nodes, k8s.KindControlPlane, apiServer, false)
	if oldest == nil {
		return hook.OK(PlanFacts{Stages: []PlanStage{}}, "the API server stays")
	}
	api := oldest.api
	for _, n := range nodes {
		switch v := n.newKubelet; {
		case v == nil:
		case v.Major != api.Major:
			return hook.Denied[PlanFacts](MajorDiffers, "%s: the image's kubelet %s is of Kubernetes %d, and the API server %s that %s runs, the oldest of the cluster, of Kubernetes %d; a kubelet and its API server are of one major release", n.name, v.Release(), v.Major, api.Release(), oldest.name, api.Major)
		case v.Minors(api) > 0:
			return hook.Denied[PlanFacts](KubeletNewer, "%s: the image's kubelet %s would be newer than the API server %s that %s runs, the oldest of the cluster; upgrade the control plane first: name the new release's images in the Cluster document and deliver it with chalkctl config apply", n.name, v.Release(), api.Release(), oldest.name)
		}
	}
	return hook.OK(PlanFacts{Stages: []PlanStage{}}, "the API server stays")
}

// checkAPIServer holds the API server next to the version skew policy against what the nodes run
// and the kubelets the run gives them; nil when it passes.
func checkAPIServer(nodes []planNode, next imageref.Version, allowDowngrade bool) *hook.Result[PlanFacts] {
	deny := func(reason, format string, args ...any) *hook.Result[PlanFacts] {
		r := hook.Denied[PlanFacts](reason, format, args...)
		return &r
	}
	for _, n := range nodes {
		if (n.api != imageref.Version{} && n.api.Major != next.Major) || (n.kubelet != imageref.Version{} && n.kubelet.Major != next.Major) {
			return deny(MajorDiffers, "images.apiServer: %s is of Kubernetes %d, and %s runs the API server %s and the kubelet %s", next, next.Major, n.name, n.api.Release(), n.kubelet.Release())
		}
	}
	if oldest := extreme(nodes, k8s.KindControlPlane, apiServer, false); oldest != nil {
		if d := next.Minors(oldest.api); d > 1 {
			return deny(MinorSkipped, "images.apiServer: %s is %d minors newer than the API server %s that %s runs; a cluster's API servers may be at most one minor apart, so upgrade one minor at a time", next, d, oldest.api.MinorString(), oldest.name)
		}
	}
	if newest := extreme(nodes, k8s.KindControlPlane, apiServer, true); newest != nil {
		oldest := extreme(nodes, k8s.KindControlPlane, apiServer, false)
		switch d := newest.api.Minors(next); {
		case d > 1:
			return deny(MinorSkipped, "images.apiServer: %s is %d minors older than the API server %s that %s runs; a cluster's API servers may be at most one minor apart", next, d, newest.api.MinorString(), newest.name)
		case d > 0 && !allowDowngrade:
			return deny(DowngradeUnsupported, "images.apiServer: %s is older than the API server %s that %s runs, a minor downgrade, which etcd and the API server's storage versions do not support; pass --set kubernetes.allowDowngrade=true only to undo an upgrade that some control planes have not reached", next, newest.api.MinorString(), newest.name)
		case d > 0 && oldest.api.Minors(next) > 0:
			return deny(DowngradeUnsupported, "images.apiServer: %s is older than the API server %s that every control plane runs, a minor downgrade, which etcd and the API server's storage versions do not support; --set kubernetes.allowDowngrade=true only undoes an upgrade that some control planes have not reached", next, oldest.api.MinorString())
		}
	}
	if newest := extreme(nodes, "", kubeletAfter, true); newest != nil && kubeletAfter(*newest).Minors(next) > 0 {
		return deny(KubeletNewer, "images.apiServer: %s is older than the kubelet %s that %s runs; a kubelet must not be newer than the API server", next, kubeletAfter(*newest).MinorString(), newest.name)
	}
	if oldest := extreme(nodes, "", kubeletAfter, false); oldest != nil {
		if d := next.Minors(kubeletAfter(*oldest)); d > 3 {
			return deny(KubeletTooOld, "images.apiServer: %s is %d minors newer than the kubelet %s that %s runs; a kubelet may be at most three minors older than the API server, so upgrade the nodes' images first", next, d, kubeletAfter(*oldest).MinorString(), oldest.name)
		}
	}
	return nil
}

// stagesOf are the stages that take the cluster to the API server next: the control planes, then
// the other nodes once every control plane runs it, as Kubernetes's version skew policy has
// control planes go first; with kubelets that would be newer than the API servers the control
// planes run, the control planes' config alone first, then every node's image.
func stagesOf(nodes []planNode, next imageref.Version) []PlanStage {
	image, ahead := "running", false
	oldest := extreme(nodes, k8s.KindControlPlane, apiServer, false)
	for _, n := range nodes {
		if n.newKubelet != nil {
			image = "desired"
			ahead = ahead || oldest != nil && n.newKubelet.Minors(oldest.api) > 0
		}
	}
	versions := map[string]any{"apiServer": next.Release()}
	if ahead {
		return []PlanStage{
			{Name: "control-plane", Select: "role.coordinator", Config: "desired", Image: "running", Done: atNewAPIServer, Versions: versions},
			{Name: "kubelets", Select: "true", Config: "desired", Image: image, Requires: atNewAPIServer, Versions: versions},
		}
	}
	return []PlanStage{
		{Name: "control-plane", Select: "role.coordinator", Config: "desired", Image: image, Done: atNewAPIServer, Versions: versions},
		{Name: "nodes", Select: "!role.coordinator", Config: "desired", Image: image, Requires: atNewAPIServer, Versions: versions},
	}
}
