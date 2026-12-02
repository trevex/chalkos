package kubernetes_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/kubetest"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
)

// bootstrapped is the Kubernetes status of a bootstrapped control plane that lists the nodes
// named as revoked.
func bootstrapped(revoked ...string) *kubernetesv1.StatusResponse {
	k := &kubernetesv1.StatusResponse{Kind: k8s.KindControlPlane, Phase: kubernetesv1.Phase_PHASE_BOOTSTRAPPED}
	for _, name := range revoked {
		k.RevokedNodes = append(k.RevokedNodes, &kubernetesv1.RevokedNode{Name: name, RevokedAt: timestamppb.New(time.Date(2026, 10, 23, 13, 0, 0, 0, time.UTC))})
	}
	return k
}

// Admit refuses a revoked node with its time and lets another through; with no control plane
// answering it says the list is unknown.
func TestAdmit(t *testing.T) {
	var _ sdkflavor.Revocation = sdkkubernetes.Flavor{}
	c := docCluster{
		"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}"),
		"w1":  kubetest.NodeDoc("w1", "{type: "+k8s.KindWorker+"}"),
		"w2":  kubetest.NodeDoc("w2", "{type: "+k8s.KindWorker+"}"),
	}
	nodes := sdkkubernetes.StatusNodes(t, c, map[string]*kubernetesv1.StatusResponse{"cp1": bootstrapped("w1")})
	ctx := context.Background()
	err := sdkkubernetes.Flavor{}.Admit(ctx, nodes, "w1", "config apply delivers it a Kubernetes share", false)
	if r, ok := errors.AsType[*sdkflavor.RevokedError](err); !ok || r.Node != "w1" || r.Does == "" || r.Since.IsZero() {
		t.Errorf("w1: %v, want a RevokedError", err)
	}
	if err := (sdkkubernetes.Flavor{}).Admit(ctx, nodes, "w2", "x", false); err != nil {
		t.Errorf("w2: %v", err)
	}
	down := sdkkubernetes.StatusNodes(t, c, nil)
	if _, ok := errors.AsType[*sdkflavor.UnknownRevokedError](sdkkubernetes.Flavor{}.Admit(ctx, down, "w2", "x", false)); !ok {
		t.Error("no control plane answering admits a node")
	}
	// An install counts a control plane that does not answer as not installed yet.
	if err := (sdkkubernetes.Flavor{}).Admit(ctx, down, "w2", "x", true); err != nil {
		t.Errorf("install of w2 while cp1 is down: %v", err)
	}
}

// Revoked lists the named nodes a control plane lists, with when; a partial cluster says why.
func TestRevoked(t *testing.T) {
	c := docCluster{"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}"), "w1": ""}
	nodes := sdkkubernetes.StatusNodes(t, c, map[string]*kubernetesv1.StatusResponse{"cp1": bootstrapped("w1")})
	rs, err := sdkkubernetes.Flavor{}.Revoked(context.Background(), nodes, []string{"w1", "cp1"}, false)
	if err != nil || len(rs) != 1 || rs[0].Node != "w1" || !rs[0].Listed || rs[0].Since.IsZero() {
		t.Errorf("Revoked = %+v, %v", rs, err)
	}
	_, err = sdkkubernetes.Flavor{}.Revoked(context.Background(), sdkkubernetes.StatusNodes(t, partial{}, nil), []string{"w1"}, false)
	if _, ok := errors.AsType[*sdkflavor.PartialClusterError](err); !ok {
		t.Errorf("a partial cluster: %v", err)
	}
}

// An install of the only control plane reads its revoked nodes once it is back.
func TestRevokedLaterOnInstall(t *testing.T) {
	c := docCluster{"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}")}
	rs, err := sdkkubernetes.Flavor{}.Revoked(context.Background(), sdkkubernetes.StatusNodes(t, c, nil), []string{"cp1"}, true)
	if err != nil || len(rs) != 1 || rs[0].Node != "cp1" || !rs[0].Later {
		t.Errorf("Revoked = %+v, %v", rs, err)
	}
}

// partial is a cluster known without its documents.
type partial struct{ docCluster }

func (partial) Partial() bool { return true }

// The control planes hold the node CA.
func TestNodeCAHolders(t *testing.T) {
	c := docCluster{"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}"), "w1": kubetest.NodeDoc("w1", "{type: "+k8s.KindWorker+"}")}
	if got := (sdkkubernetes.Flavor{}).NodeCAHolders(c); len(got) != 1 || got[0] != "cp1" {
		t.Errorf("NodeCAHolders = %v", got)
	}
}

// Refresh refreshes a node still listed and revokes again one the list dropped, and says which it
// did with the new time; it returns the revocations a partial cluster leaves.
func TestRefresh(t *testing.T) {
	c := docCluster{
		"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}"),
		"w1":  kubetest.NodeDoc("w1", "{type: "+k8s.KindWorker+"}"),
		"w2":  kubetest.NodeDoc("w2", "{type: "+k8s.KindWorker+"}"),
	}
	nodes := sdkkubernetes.StatusNodes(t, c, map[string]*kubernetesv1.StatusResponse{"cp1": bootstrapped("w1")})
	rs := []sdkflavor.Revoked{{Node: "w1", Listed: true}, {Node: "w2", Listed: true}}
	refreshed, failed, err := sdkkubernetes.Flavor{}.Refresh(context.Background(), nodes, rs)
	at := time.Date(2026, 12, 2, 10, 41, 7, 0, time.UTC)
	want := []sdkflavor.Refreshed{{Node: "w1", Since: at}, {Node: "w2", Again: true, Since: at}}
	if err != nil || len(failed) != 0 || !slices.EqualFunc(refreshed, want, func(a, b sdkflavor.Refreshed) bool {
		return a.Node == b.Node && a.Again == b.Again && a.Since.Equal(b.Since)
	}) {
		t.Errorf("Refresh = %+v, %+v, %v", refreshed, failed, err)
	}
	refreshed, failed, err = sdkkubernetes.Flavor{}.Refresh(context.Background(), sdkkubernetes.StatusNodes(t, partial{}, nil), rs)
	if _, ok := errors.AsType[*sdkflavor.PartialClusterError](err); !ok || len(refreshed) != 0 || len(failed) != 2 {
		t.Errorf("a partial cluster: %+v, %+v, %v", refreshed, failed, err)
	}
}
