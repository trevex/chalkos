package sim

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation/rotationtest"
)

// The kinds of runs that do not go through the engine: KindRotate rotates the material or group
// of its Target with the rotation driver, as chalkctl rotate does; KindBringUp brings its cluster
// up from nothing through the descriptor's bootstrap and join, as chalkctl config apply does.
const (
	KindRotate  = "rotate"
	KindBringUp = "bring-up"
)

// maxRotationSteps bounds a rotation's steps, so one that never ends ends its trail.
const maxRotationSteps = 200

// rotationLab is a cluster of rotationtest's nodes, in process, for a rotation or a bring-up: its secrets
// are generated from the bundle's secrets.json at the start, and the scenario's answers on a node
// script its hooks. Triggers, models and faults do not reach it.
type rotationLab struct {
	b     *orchestration.Bundle
	decl  *materials.Declarations
	sec   clustersecrets.Secrets
	c     *rotationtest.Cluster
	nodes []rotation.Node
}

// newLab is the rotationLab of cluster c: each node's facts are what its facts hook answers, its
// hookFacts what the hooks they name answer, and its documents its config.
func (sc Scenario) newLab(t *testing.T, w *world, c Cluster) (*rotationLab, error) {
	t.Helper()
	b, err := orchestration.Load(w.under.orch, w.under.hooks)
	if err != nil {
		return nil, err
	}
	decl, err := materials.Decode(w.under.secrets)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	sec, err := clustersecrets.Generate(now)
	if err != nil {
		return nil, err
	}
	if _, err := sec.Sync([]clustersecrets.ClusterDeclarations{{Name: c.Name, Flavor: b.Hooks.Flavor, Declarations: decl}}, now); err != nil {
		return nil, err
	}
	names, _ := c.names()
	var specs []rotationtest.Spec
	for _, name := range names {
		specs = append(specs, rotationtest.Spec{Name: name})
	}
	rc := rotationtest.NewInProcess(t, sec, specs)
	rc.Flavor, rc.Writes = b.Hooks.Flavor, map[string]bool{}
	for name := range b.Hooks.Hooks {
		rc.Writes[name] = b.Writes(name)
	}
	for _, a := range sc.Hooks {
		for name, n := range rc.Nodes {
			if a.On == "" || a.On == name {
				if n.Script == nil {
					n.Script = map[string][]string{}
				}
				n.Script[a.Hook] = a.Answers
			}
		}
	}
	for _, name := range names {
		entry := c.entryOf(name)
		n := rc.Nodes[name]
		n.HookFacts = map[string]map[string]any{}
		for h, f := range entry.HookFacts {
			n.HookFacts[h] = f
		}
		if fh := b.Descriptor.Facts; fh != nil && entry.Facts != nil {
			n.HookFacts[fh.Hook] = entry.Facts
		}
	}
	nodes := rc.RotationNodes(names...)
	for i := range nodes {
		text, err := read(cmpOr(c.entryOf(nodes[i].Name).Config, c.Config))
		if err != nil {
			return nil, err
		}
		docs, err := config.Parse(strings.NewReader(text))
		if err != nil {
			return nil, fmt.Errorf("node %s: config: %w", nodes[i].Name, err)
		}
		nodes[i].Documents, nodes[i].Declarations = docs, decl
	}
	return &rotationLab{b: b, decl: decl, sec: sec, c: rc, nodes: nodes}, nil
}

// rotate runs the rotation of r's target on cluster c, and gives the trail: each line the driver
// says, each pause with its notes and each wait for the finish, and then how the rotation ended.
// It goes past every pause, as an operator who continues at once, and waits each wait in the
// bubble's time.
func (sc Scenario) rotate(t *testing.T, w *world, c Cluster, r Run) (string, error) {
	t.Helper()
	l, err := sc.newLab(t, w, c)
	if err != nil {
		return "", err
	}
	var lines []string
	say := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	d := &rotation.Driver{Say: say, Call: l.c.Call}
	req := rotation.Request{Target: clustersecrets.Target{Cluster: c.Name, Name: r.Target}, Declarations: l.decl, Bundle: l.b, Begin: true}
	trail := func() string { return strings.Join(lines, "\n") + "\n" }
	for range maxRotationSteps {
		p, err := d.Step(t.Context(), secretsStore{&l.sec}, l.nodes, req)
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
	say("rotation did not end in %d steps", maxRotationSteps)
	return trail(), nil
}

// entryOf is the node entry of c that gives node name, of its own or of its group.
func (c Cluster) entryOf(name string) Node {
	names, _ := c.names()
	at := slices.Index(names, name)
	for _, n := range c.Nodes {
		count := 1
		if n.Group != nil {
			count = n.Group.Count
		}
		if at < count {
			return n
		}
		at -= count
	}
	return Node{}
}

// secretsStore keeps a lab's secrets in memory: one driver runs, so its version is constant.
type secretsStore struct{ s *clustersecrets.Secrets }

func (s secretsStore) Load(context.Context) (clustersecrets.Secrets, string, error) {
	c, err := s.s.Clone()
	return c, "", err
}

func (s secretsStore) Save(_ context.Context, sec clustersecrets.Secrets, _ string, _ rotation.Transition) error {
	c, err := sec.Clone()
	*s.s = c
	return err
}
