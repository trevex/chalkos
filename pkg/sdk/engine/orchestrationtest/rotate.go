package orchestrationtest

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// maxSteps bounds a rotation's steps, so a script whose rotation never ends ends its trail.
const maxSteps = 200

// rotate runs the rotation of the script's target on a cluster lab of its nodes, whose secrets
// are generated from secrets.json at the bubble's start, and gives the trail: each line the driver
// says, each pause with its notes and each wait for the finish, and then how the rotation ended.
// It goes past every pause, as an operator who continues at once, and waits each wait in the
// bubble's time.
func rotate(t *testing.T, orch, hooks, secrets []byte, s Script) (string, error) {
	t.Helper()
	l, err := newLab(t, orch, hooks, secrets, s)
	if err != nil {
		return "", err
	}
	b, decl, sec, c, nodes := l.b, l.decl, l.sec, l.c, l.nodes
	var lines []string
	say := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	d := &rotation.Driver{Say: say, Call: c.Call}
	target := clustersecrets.Target{Cluster: "lab", Name: s.Target}
	req := rotation.Request{Target: target, Declarations: decl, Bundle: b, Begin: true}
	trail := func() string { return strings.Join(lines, "\n") + "\n" }
	for range maxSteps {
		p, err := d.Step(t.Context(), store{&sec}, nodes, req)
		switch {
		case err != nil:
			say("rotation stopped: %v", err)
			return trail(), nil
		case p.Finished != nil:
			say("rotation %s is finished: %s", p.Finished.Target, p.Finished.State)
			return trail(), nil
		case p.WaitingFor.Proceed != nil:
			g := p.WaitingFor.Proceed
			say("paused after the %s phase", g.Phase)
			for _, n := range g.Notes {
				say("  note: %s", n)
			}
			req.Proceed = g.Next
		case p.WaitingFor.Guard != nil:
			say("the finish waits: %s", p.WaitingFor.Guard.Reason)
		}
		time.Sleep(p.RequeueAfter)
	}
	say("rotation did not end in %d steps", maxSteps)
	return trail(), nil
}

// store keeps the secrets in memory: a rotation's script runs one driver, so its version is
// constant.
type store struct{ s *clustersecrets.Secrets }

func (s store) Load(context.Context) (clustersecrets.Secrets, string, error) {
	c, err := s.s.Clone()
	return c, "", err
}

func (s store) Save(_ context.Context, sec clustersecrets.Secrets, _ string, _ rotation.Transition) error {
	c, err := sec.Clone()
	*s.s = c
	return err
}

// lab is a script's cluster lab of fake nodes in process, whose secrets are generated from the
// image's secrets.json at the bubble's start, and whose hooks answer from the script.
type lab struct {
	b     *orchestration.Bundle
	decl  *materials.Declarations
	sec   clustersecrets.Secrets
	c     *rotationtest.Cluster
	nodes []rotation.Node
}

func newLab(t *testing.T, orch, hooks, secrets []byte, s Script) (*lab, error) {
	t.Helper()
	b, err := orchestration.Load(orch, hooks)
	if err != nil {
		return nil, err
	}
	if b == nil || b.Hooks == nil {
		return nil, fmt.Errorf("the script needs the image's hooks")
	}
	decl, err := materials.Decode(secrets)
	if err != nil {
		return nil, err
	}
	if len(s.Nodes) == 0 {
		return nil, fmt.Errorf("the script has no nodes")
	}
	now := time.Now()
	sec, err := clustersecrets.Generate(now)
	if err != nil {
		return nil, err
	}
	if _, err := sec.Sync([]clustersecrets.ClusterDeclarations{{Name: "lab", Flavor: b.Hooks.Flavor, Declarations: decl}}, now); err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(s.Nodes))
	var specs []rotationtest.Spec
	for _, name := range names {
		specs = append(specs, rotationtest.Spec{Name: name})
	}
	c := rotationtest.NewInProcess(t, sec, specs)
	c.Flavor, c.Writes = b.Hooks.Flavor, map[string]bool{}
	for name := range b.Hooks.Hooks {
		c.Writes[name] = b.Writes(name)
	}
	for h, byNode := range s.Hooks {
		if _, _, ok := b.Hooks.Hook(h); !ok {
			return nil, fmt.Errorf("hooks.%s: the image has no hook %s", h, h)
		}
		for name, answers := range byNode {
			n, ok := c.Nodes[name]
			if !ok {
				return nil, fmt.Errorf("hooks.%s: no node %s", h, name)
			}
			if n.Script == nil {
				n.Script = map[string][]string{}
			}
			n.Script[h] = answers
		}
	}
	for name, sn := range s.Nodes {
		n := c.Nodes[name]
		n.HookFacts = map[string]map[string]any{}
		for h, f := range sn.HookFacts {
			n.HookFacts[h] = f
		}
		if fh := b.Descriptor.Facts; fh != nil && sn.Status[b.Hooks.Flavor] != nil {
			n.HookFacts[fh.Hook] = sn.Status[b.Hooks.Flavor]
		}
	}
	nodes := c.RotationNodes(names...)
	for i, n := range nodes {
		docs, err := config.Parse(strings.NewReader(s.Nodes[n.Name].Config))
		if err != nil {
			return nil, fmt.Errorf("nodes.%s.config: %w", n.Name, err)
		}
		nodes[i].Documents, nodes[i].Declarations = docs, decl
	}
	return &lab{b: b, decl: decl, sec: sec, c: c, nodes: nodes}, nil
}
