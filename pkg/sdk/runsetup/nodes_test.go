package runsetup_test

import (
	"context"
	"errors"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// TestNodesCallNamesTheNode checks a call's errors: Check's refusal as it is, a call's error
// named by the node, and a failed dial as one that sent nothing.
func TestNodesCallNamesTheNode(t *testing.T) {
	sim := simnode.New("lab", nil, nil, &simnode.Node{Name: "n1"})
	n := runsetup.Nodes{
		Of: sim.Cluster(),
		Check: func(node string) error {
			if node == "n9" {
				return errors.New("the cluster lab has no node n9")
			}
			return nil
		},
		Dial: sim.Dial,
	}
	if err := n.Call(t.Context(), "n9", func(*client.Conn) error { return nil }); err == nil || err.Error() != "the cluster lab has no node n9" {
		t.Errorf("Call of a node Check refuses = %v", err)
	}
	if err := n.Call(t.Context(), "n1", func(*client.Conn) error { return nil }); err != nil {
		t.Errorf("Call = %v", err)
	}
	err := n.Call(t.Context(), "n1", func(*client.Conn) error { return errors.New("boom") })
	if e, ok := errors.AsType[*flavor.NodeError](err); !ok || e.Node != "n1" {
		t.Errorf("Call's error = %v, want one that names n1", err)
	}
	n.Dial = func(context.Context, string) (*client.Conn, error) { return nil, errors.New("refused") }
	if err := n.Call(t.Context(), "n1", func(*client.Conn) error { return nil }); !client.NotSent(err) {
		t.Errorf("Call after a failed dial = %v, want one that sent nothing", err)
	}
	if n.Cluster().Name() != "lab" {
		t.Errorf("Cluster = %q", n.Cluster().Name())
	}
	var first string
	if _, err := n.ViaFirst(t.Context(), []string{"n1"}, func(error) bool { return true }, func(*client.Conn) error { first = "n1"; return nil }); err == nil || first != "" {
		t.Errorf("ViaFirst with no node answering = %v, ran on %q", err, first)
	}
}
