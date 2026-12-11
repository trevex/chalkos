package engine

import (
	"context"
	"strings"
	"testing"
)

// A disruption takes one node and needs HandOver; it stops only at reboot and takes no NoHold.
func TestDisruptPlanChecks(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	hand := func(context.Context, string) error { return nil }
	for _, c := range []struct {
		name string
		req  Request
		want string
	}{
		{"two nodes", Request{Kind: KindDisrupt, Nodes: []string{"cp1", "w1"}, HandOver: hand}, "a disruption takes one node, not 2"},
		{"no HandOver", Request{Kind: KindDisrupt, Nodes: []string{"w1"}}, "a disruption needs HandOver"},
		{"no hold", Request{Kind: KindDisrupt, Nodes: []string{"w1"}, HandOver: hand, NoHold: true}, "a disruption always holds its node"},
		{"until stage", Request{Kind: KindDisrupt, Nodes: []string{"w1"}, HandOver: hand, Until: UntilStage}, "a run of the kind disrupt stops at reboot, not at stage"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out lines
			c.req.All = l.names()
			_, err := l.engineOf(&out).Plan(context.Background(), c.req)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Plan = %v, want %q", err, c.want)
			}
		})
	}
}
