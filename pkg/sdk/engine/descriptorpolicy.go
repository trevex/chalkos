package engine

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// descriptorPolicy is the Policy of a flavor whose images carry an orchestration descriptor: its
// roles, waves and phases come from the descriptor, and its steps call HookService.Run.
type descriptorPolicy struct {
	e      *Engine
	flavor string
	c      *orchestration.Compiled
	d      *orchestration.Descriptor
	// flags are the descriptor's flags with the run's --set values, typed.
	flags map[string]any

	mu sync.Mutex
	// nodes are the nodes' variables, made from what the run read of them, until it reads them
	// again, roles their roles and cluster the cluster's variables, made of both; gen counts the
	// reads that dropped them, so variables made from an older read are not kept. They are shared:
	// no caller changes them.
	nodes   map[string]map[string]any
	roles   map[string]map[string]any
	cluster map[string]any
	gen     uint64
	// attempts count each step's calls in this run; said is the answer each step and node said
	// last, so a retried gate says each answer once.
	attempts map[string]uint32
	said     map[string]string
}

var _ Policy = (*descriptorPolicy)(nil)

func newDescriptorPolicy(e *Engine, fl string, c *orchestration.Compiled) *descriptorPolicy {
	p := &descriptorPolicy{e: e, flavor: fl, c: c, d: c.Bundle.Descriptor, attempts: map[string]uint32{}, said: map[string]string{}}
	p.flags = map[string]any{}
	for name, f := range p.d.Flags {
		v := f.Default
		if set, ok := e.req.Set[fl][name]; ok {
			if parsed, err := parseFlag(f.Type, set); err == nil {
				v = parsed
			}
		}
		p.flags[name] = v
	}
	return p
}

// parseFlag reads a --set value as a flag of the type.
func parseFlag(typ, value string) (any, error) {
	switch typ {
	case "bool":
		return strconv.ParseBool(value)
	case "int":
		return strconv.ParseInt(value, 10, 64)
	}
	return value, nil
}

func (p *descriptorPolicy) Flavor() string { return p.flavor }

// Constraints are none: a descriptor's constraints are checked in preflight.
func (p *descriptorPolicy) Constraints() []Constraint { return nil }

// NoCoordinator is the descriptor's message for a held member without a coordinator, nil
// without one: a descriptor's steps say where they run, so a member needs no coordinator.
func (p *descriptorPolicy) NoCoordinator(node string) error {
	if p.d.Messages.NoCoordinator == "" {
		return nil
	}
	return fmt.Errorf(p.d.Messages.NoCoordinator, node)
}

// forget drops the nodes' variables, after the run read the nodes again.
func (p *descriptorPolicy) forget() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nodes, p.roles, p.cluster = nil, nil, nil
	p.gen++
}

// coordinatorRole and memberRole are the names of the roles the engine treats as coordinator and
// member.
func (p *descriptorPolicy) coordinatorRole() string {
	if p.d.Coordinator != "" {
		return p.d.Coordinator
	}
	return "coordinator"
}

func (p *descriptorPolicy) memberRole() string {
	if p.d.Member != "" {
		return p.d.Member
	}
	return "member"
}

// roleMap is the node's roles as a descriptor's role variable: every role's name, true for those
// it has.
func (p *descriptorPolicy) roleMap(name string) (map[string]any, error) {
	p.mu.Lock()
	r, ok := p.roles[name]
	gen := p.gen
	p.mu.Unlock()
	if ok {
		return r, nil
	}
	r, err := p.rolesOver(map[string]any{"node": p.nodeVars(name), "flags": p.flags}, name)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// A read of the nodes since the one r was made from replaced it.
	if p.gen == gen {
		if p.roles == nil {
			p.roles = map[string]map[string]any{}
		}
		p.roles[name] = r
	}
	return r, nil
}

func (p *descriptorPolicy) rolesOver(vars map[string]any, name string) (map[string]any, error) {
	out := map[string]any{}
	for _, role := range slices.Sorted(maps.Keys(p.d.Roles)) {
		v, err := p.c.Bool(orchestration.PlaceRoles, p.d.Roles[role], vars)
		if err != nil {
			return nil, fmt.Errorf("%s: role %s: %w", name, role, err)
		}
		out[role] = v
	}
	return out, nil
}

// role is the node's role in the flavor's cluster, as the descriptor's roles name it over what
// the run read of the node.
func (p *descriptorPolicy) role(name string) (flavor.Role, error) {
	m, err := p.roleMap(name)
	if err != nil {
		return flavor.Role{}, err
	}
	return p.asRole(m), nil
}

func (p *descriptorPolicy) asRole(m map[string]any) flavor.Role {
	r := flavor.Role{Held: p.d.HoldNote}
	for _, name := range slices.Sorted(maps.Keys(m)) {
		if m[name] == true {
			r.Names = append(r.Names, name)
		}
	}
	r.Coordinator = m[p.coordinatorRole()] == true
	r.Member = m[p.memberRole()] == true
	return r
}

// declaredCoordinator reports whether the cluster's documents make the node a coordinator: its
// roles over its desired documents, without facts, where an expression that cannot be evaluated
// counts as false.
func (p *descriptorPolicy) declaredCoordinator(name string) bool {
	expr, ok := p.d.Roles[p.coordinatorRole()]
	if !ok {
		return false
	}
	desired := p.desiredConfig(name)
	node := map[string]any{
		"name": name, "image": map[string]any{}, "config": desired,
		"desired":   map[string]any{"image": map[string]any{}, "config": desired},
		"status":    map[string]any{p.flavor: map[string]any{}},
		"materials": orchestration.NoMaterials(),
	}
	v, err := p.c.Bool(orchestration.PlaceRoles, expr, map[string]any{"node": node, "flags": p.flags})
	return err == nil && v
}

// Phase is the descriptor's phase: each step a Hook whose Run calls the step's hook.
func (p *descriptorPolicy) Phase(ph Phase) PhaseSpec {
	spec, ok := p.d.Phases[string(ph)]
	if !ok {
		return PhaseSpec{}
	}
	out := PhaseSpec{Timeout: time.Duration(spec.Timeout), Rerun: true, OnTimeout: spec.OnTimeout}
	if out.OnTimeout == "" {
		out.OnTimeout = OnTimeoutFail
	}
	for i, s := range spec.Gates {
		h := p.hook(ph, s, true)
		h.Step = fmt.Sprintf("gates[%d]/%s", i, s.Hook)
		out.Gates = append(out.Gates, h)
	}
	for i, s := range spec.Actions {
		h := p.hook(ph, s, false)
		h.Step = fmt.Sprintf("actions[%d]/%s", i, s.Hook)
		out.Actions = append(out.Actions, h)
	}
	return out
}

// hook is the step s of the phase as a Hook: a gate, or an action.
func (p *descriptorPolicy) hook(ph Phase, s orchestration.Step, gate bool) Hook {
	h := Hook{Name: s.Hook, Completion: s.Completion, Run: func(ctx context.Context, x Exec, target string) error {
		return p.runStep(ctx, x, ph, gate, s, target)
	}}
	if s.When != "" {
		h.Applies = func(_ context.Context, _ Exec, target string) (bool, error) {
			vars, err := p.stepVars(target, target)
			if err != nil {
				return false, err
			}
			ok, err := p.c.Bool(orchestration.PlaceStep, s.When, vars)
			if err != nil {
				return false, fmt.Errorf("%s: %s %s's when: %w", target, ph, s.Hook, err)
			}
			return ok, nil
		}
	}
	return h
}

// waves are the waves of the run's nodes of the flavor, names, from the descriptor's order: each
// entry takes the nodes no earlier one took whose select holds, unless its when holds for none of
// them, in batches of its maxParallel, or of the run's MaxUnavailable when 0; the nodes no entry
// takes form the last waves. first are the nodes an entry of maxParallel 1 took.
func (p *descriptorPolicy) waves(names []string) (waves [][]string, first map[string]bool, err error) {
	return p.wavesOf(p.d.Order, names)
}

// wavesOf are the waves of names from order, as waves makes them from the descriptor's.
func (p *descriptorPolicy) wavesOf(order []orchestration.Wave, names []string) (waves [][]string, first map[string]bool, err error) {
	first = map[string]bool{}
	taken := map[string]bool{}
	batch := max(p.e.req.MaxUnavailable, 1)
	for i, w := range order {
		var picked []string
		holds := w.When == ""
		for _, name := range names {
			if taken[name] {
				continue
			}
			vars, err := p.stepVars(name, name)
			if err != nil {
				return nil, nil, err
			}
			sel, err := p.c.Bool(orchestration.PlaceOrder, w.Select, vars)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: order[%d].select: %w", name, i, err)
			}
			if !sel {
				continue
			}
			picked = append(picked, name)
			if w.When != "" {
				when, err := p.c.Bool(orchestration.PlaceOrder, w.When, vars)
				if err != nil {
					return nil, nil, fmt.Errorf("%s: order[%d].when: %w", name, i, err)
				}
				holds = holds || when
			}
		}
		if !holds || len(picked) == 0 {
			continue
		}
		size := batch
		if w.MaxParallel > 0 {
			size = w.MaxParallel
		}
		for _, name := range picked {
			taken[name] = true
			first[name] = w.MaxParallel == 1
		}
		for b := range slices.Chunk(picked, size) {
			waves = append(waves, b)
		}
	}
	var rest []string
	for _, name := range names {
		if !taken[name] {
			rest = append(rest, name)
		}
	}
	for b := range slices.Chunk(rest, batch) {
		waves = append(waves, b)
	}
	return waves, first, nil
}
