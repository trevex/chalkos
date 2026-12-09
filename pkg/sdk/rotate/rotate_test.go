package rotate_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotate"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// Nodes gives every node of the cluster with its documents, in name order on a cluster that
// declares no coordinator.
func TestNodesOfAPlainCluster(t *testing.T) {
	nodes, err := rotate.Nodes(delivertest.Cluster(t, "n2", "n1"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range nodes {
		names = append(names, n.Name)
		if len(n.Documents) == 0 {
			t.Errorf("%s: no documents", n.Name)
		}
	}
	if strings.Join(names, " ") != "n1 n2" {
		t.Fatalf("nodes %v, want n1 n2", names)
	}
}

// Waits ends a rotation at a failed delivery at once, at a node waited for longer than the
// timeout, and at one that did not answer for the silence; a node that moves on to another wait
// starts its timeout again. The bubble's clock moves only with the test's sleeps.
func TestWaitsStop(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		w := rotate.NewWaits(10*time.Minute, time.Minute)
		if err := w.Stop([]rotation.NodeWait{{Node: "n1", What: "n1 to trust", Err: errors.New("no")}}); err != nil {
			t.Fatalf("first wait: %v", err)
		}
		time.Sleep(9 * time.Minute)
		if err := w.Stop([]rotation.NodeWait{{Node: "n1", What: "n1 to serve", Err: errors.New("no")}}); err != nil {
			t.Fatalf("another wait restarts the timeout: %v", err)
		}
		time.Sleep(10 * time.Minute)
		if err := w.Stop([]rotation.NodeWait{{Node: "n1", What: "n1 to serve", Err: errors.New("no")}}); err == nil || !strings.Contains(err.Error(), "waiting for n1 to serve") {
			t.Fatalf("timed out: %v", err)
		}
		if err := w.Stop([]rotation.NodeWait{{Node: "n2", Failed: true, Err: errors.New("refused")}}); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("failed delivery: %v", err)
		}
		w = rotate.NewWaits(10*time.Minute, time.Minute)
		silent := rotation.NodeWait{Node: "cp1", What: "etcd", Unanswered: true, Err: errors.New("unavailable")}
		_ = w.Stop([]rotation.NodeWait{silent})
		time.Sleep(2 * time.Minute)
		if err := w.Stop([]rotation.NodeWait{silent}); err == nil || !strings.Contains(err.Error(), "does not answer") {
			t.Fatalf("silent: %v", err)
		}
	})
}
