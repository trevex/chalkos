package sim

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/bringup"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/phase"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
)

// bringUp brings cluster c up from nothing with pkg/sdk/bringup, as chalkctl config apply does
// with the descriptor's bootstrap and join, and gives the trail: each line the bring-up says,
// then how it ended, and before each delivery the materials it carries with their keys, as the
// descriptor's roles cut them. No node holds materials at the start; the endpoints join.endpoints
// names answer.
func (sc Scenario) bringUp(t *testing.T, w *world, c Cluster) (string, error) {
	t.Helper()
	l, err := sc.newLab(t, w, c)
	if err != nil {
		return "", err
	}
	var descriptor *orchestration.Compiled
	if l.b != nil && l.b.Descriptor != nil {
		if descriptor, err = orchestration.Compile(l.b); err != nil {
			return "", err
		}
	}
	var lines []string
	say := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	call := func(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
		return l.c.Call(ctx, l.sec, rotation.Node{Name: node}, fn)
	}
	r := bringup.Request{
		Bundle: l.b, Cluster: c.Name, Call: call, Poll: 5 * time.Second, Say: say,
		DeliverMaterials: func(ctx context.Context, name string) error {
			var n rotation.Node
			for _, m := range l.nodes {
				if m.Name == name {
					n = m
				}
			}
			cut, err := sdkmaterials.For(nil, descriptor, l.sec, c.Name, l.decl, name, n.Documents, time.Now())
			if err != nil || cut == nil {
				return err
			}
			say("  keys      %s: %s", name, withKeys(cut))
			return call(ctx, name, func(conn *client.Conn) error {
				_, err := conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Materials: cut})
				return err
			})
		},
		Endpoints: func(_ context.Context, names []string) error {
			say("endpoint  %s answer", strings.Join(names, ", "))
			return nil
		},
		Record: func(_ context.Context, id string) error { return l.sec.SetInitialized(c.Name, id, time.Now()) },
	}
	for _, n := range l.nodes {
		r.Nodes = append(r.Nodes, phase.Node{Name: n.Name, Documents: n.Documents})
	}
	if err := bringup.Run(t.Context(), r); err != nil {
		say("bring-up stopped: %v", err)
	} else {
		say("bring-up done")
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// withKeys names the materials of the cut a node receives with their keys or secret values, or
// none: the shares decide them, leaves always carry their keys and are left out.
func withKeys(cut *nodev1.Materials) string {
	var names []string
	for _, m := range cut.GetMaterials() {
		f, err := materials.FilesOf(m)
		switch {
		case err != nil || f.Type == materials.Leaf:
		case f.Type == materials.X509CA || f.Type == materials.SigningKey:
			if len(f.Key) > 0 {
				names = append(names, m.GetName())
			}
		default:
			names = append(names, m.GetName())
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
