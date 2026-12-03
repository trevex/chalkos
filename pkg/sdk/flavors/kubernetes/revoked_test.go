package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
)

// RevokedNodes counts a control plane whose image has no Kubernetes flavor among those not
// bootstrapped: alone it leaves the list empty, beside one that gives the list it is passed over.
func TestRevokedNodesWithoutTheKubernetesFlavor(t *testing.T) {
	read := &kubernetesv1.StatusResponse{State: "bootstrapped", Phase: kubernetesv1.Phase_PHASE_BOOTSTRAPPED,
		RevokedNodes: []*kubernetesv1.RevokedNode{{Name: "w1"}}}
	status := func(_ context.Context, name string) (*kubernetesv1.StatusResponse, error) {
		switch name {
		case "read":
			return read, nil
		case "down":
			return nil, errors.New("connection refused")
		}
		return nil, fmt.Errorf("%s: %w", name, ErrNoKubernetes)
	}
	if list, err := RevokedNodes(context.Background(), []string{"router"}, status); err != nil || len(list) != 0 {
		t.Errorf("without the flavor: %v, %v; want no revoked node", list, err)
	}
	if list, err := RevokedNodes(context.Background(), []string{"router", "read"}, status); err != nil || list["w1"] == nil {
		t.Errorf("beside a control plane that reads them: %v, %v; want w1", list, err)
	}
	_, err := RevokedNodes(context.Background(), []string{"router", "down"}, status)
	if err == nil || !strings.Contains(err.Error(), "router: is not bootstrapped: no Kubernetes") || !strings.Contains(err.Error(), "down: connection refused") {
		t.Errorf("beside one that is down: %v, want a refusal naming both", err)
	}
}

// A control plane that is not installed yet counts among those not bootstrapped, whether its
// error is a NotInstalledYet or a pointer to one.
func TestRevokedNodesBeforeInstall(t *testing.T) {
	for _, notInstalled := range []error{NotInstalledYet{Err: errors.New("no answer")}, &NotInstalledYet{Err: errors.New("no answer")}} {
		status := func(context.Context, string) (*kubernetesv1.StatusResponse, error) {
			return nil, fmt.Errorf("cp1: %w", notInstalled)
		}
		if list, err := RevokedNodes(context.Background(), []string{"cp1"}, status); err != nil || len(list) != 0 {
			t.Errorf("%T: %v, %v; want no revoked node", notInstalled, list, err)
		}
	}
}

// A control plane that left etcd or lost its etcd data gives no list and says why by its state.
func TestRevokedNodesNamesTheStateOfOneThatGivesNoList(t *testing.T) {
	status := func(_ context.Context, name string) (*kubernetesv1.StatusResponse, error) {
		return &kubernetesv1.StatusResponse{State: "etcd data missing: restore etcd or reinstall the node", Phase: kubernetesv1.Phase_PHASE_ETCD_DATA_MISSING}, nil
	}
	_, err := RevokedNodes(context.Background(), []string{"cp1"}, status)
	if err == nil || !strings.Contains(err.Error(), "cp1: etcd data missing: restore etcd or reinstall the node") {
		t.Errorf("err = %v, want the control plane's state", err)
	}
}

// The lines after a prune name the nodes dropped and say how full the list is, with how to make
// room past 80%.
func TestPrunedLines(t *testing.T) {
	for _, tc := range []struct {
		resp *kubernetesv1.PruneRevokedResponse
		want string
	}{
		{&kubernetesv1.PruneRevokedResponse{ListLength: 2, ListCapacity: 90_000},
			"dropped no node from the revoked nodes\nthe revoked nodes fill 0% of their room"},
		{&kubernetesv1.PruneRevokedResponse{Pruned: []string{"w1", "w2"}, ListLength: 45_000, ListCapacity: 90_000},
			"dropped 2 nodes from the revoked nodes, which nothing lets back in: w1, w2\nthe revoked nodes fill 50% of their room"},
		{&kubernetesv1.PruneRevokedResponse{Pruned: []string{"w1"}, ListLength: 81_000, ListCapacity: 90_000},
			"dropped 1 node from the revoked nodes, which nothing lets back in: w1\nthe revoked nodes fill 90% of their room; " + RevokedRoomAdvice},
	} {
		if got := PrunedLines(tc.resp, RevokedRoomAdvice); got != tc.want {
			t.Errorf("PrunedLines(%v) = %q, want %q", tc.resp, got, tc.want)
		}
	}
	if strings.Contains(RevokedRoomAdvice, "chalkctl") {
		t.Errorf("RevokedRoomAdvice names a client's command: %q", RevokedRoomAdvice)
	}
	if got := FillLine(81_000, 90_000, ""); got != "the revoked nodes fill 90% of their room" {
		t.Errorf("FillLine without advice = %q", got)
	}
}
