package sim

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"cel.dev/cel-go/common/types"

	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// modelState is a cluster's model state under simulation, which only the holder of the
// cluster's lock reads and writes.
type modelState struct {
	cluster map[string]any
	nodes   map[string]map[string]any
	// faulted are the nodes an injected fault took down; run is the cluster's run under way.
	faulted map[string]bool
	run     map[string]any
	// events counts the cluster's events, the place of the next one in its history; version
	// counts the changes of the state, snapped the version of the last snapshot, and snapshots
	// keep the state after each change.
	events, version, snapped int
	snapshots                []snapshot
	// broke are the invariants that broke already.
	broke map[string]bool
}

// snapshot is a cluster's model state after a change: after the history's event at index, at a
// virtual time.
type snapshot struct {
	index   int
	at      time.Time
	cluster map[string]any
	nodes   []any
}

// newModelState is c's model state: the model's defaults, then the scenario's.
func newModelState(m *Model, c Cluster) *modelState {
	ms := &modelState{cluster: maps.Clone(m.State.Cluster), nodes: map[string]map[string]any{}, faulted: map[string]bool{},
		run: map[string]any{"state": "", "kind": ""}, broke: map[string]bool{}}
	if ms.cluster == nil {
		ms.cluster = map[string]any{}
	}
	maps.Copy(ms.cluster, c.State)
	names, _ := c.names()
	at := 0
	for _, n := range c.Nodes {
		count := 1
		if n.Group != nil {
			count = n.Group.Count
		}
		for range count {
			s := maps.Clone(m.State.Node)
			if s == nil {
				s = map[string]any{}
			}
			maps.Copy(s, n.State)
			ms.nodes[names[at]] = s
			at++
		}
	}
	ms.snap(-1, epoch)
	return ms
}

// snap keeps the state as of the event at index.
func (ms *modelState) snap(index int, at time.Time) {
	var nodes []any
	for _, name := range slices.Sorted(maps.Keys(ms.nodes)) {
		n := maps.Clone(ms.nodes[name])
		n["name"] = name
		nodes = append(nodes, n)
	}
	ms.snapshots = append(ms.snapshots, snapshot{index: index, at: at, cluster: maps.Clone(ms.cluster), nodes: nodes})
}

// view is node n of cl as a model's expressions see it: its state and the built-ins.
func (rt *runtime) view(cl *simnode.Cluster, ms *modelState, name string) map[string]any {
	v := maps.Clone(ms.nodes[name])
	if v == nil {
		v = map[string]any{}
	}
	v["name"] = name
	if n, ok := cl.Nodes[name]; ok {
		v["rebooting"] = n.Rebooting()
		v["up"] = !n.Down && !n.Rebooting() && len(n.DownFrom) == 0
		v["faulted"] = ms.faulted[name]
		v["image"] = rt.imageNames[string(n.Running)]
		v["staged"] = rt.imageNames[string(n.Staged)]
		v["config"] = n.Version
		v["trial"] = n.Trial()
	}
	return v
}

// vars are the variables of a model's expressions on cluster for node and target, with the
// call's arguments and attempt.
func (rt *runtime) vars(cluster, node, target string, call *simnode.Call) map[string]any {
	cl, ms := rt.clusters[cluster], rt.models[cluster]
	var nodes []any
	for _, name := range slices.Sorted(maps.Keys(cl.Nodes)) {
		nodes = append(nodes, rt.view(cl, ms, name))
	}
	vars := map[string]any{
		"cluster": ms.cluster, "node": rt.view(cl, ms, node), "target": rt.view(cl, ms, target), "nodes": nodes,
		"run": ms.run, "now": time.Since(epoch), "args": map[string]any{}, "attempt": 0,
	}
	if call != nil {
		if call.Args != nil {
			vars["args"] = call.Args
		}
		vars["attempt"] = int64(call.Attempt)
	}
	return vars
}

// problem reports a problem of the simulation once.
func (rt *runtime) problem(format string, args ...any) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	p := fmt.Sprintf(format, args...)
	if !slices.Contains(rt.problems, p) {
		rt.problems = append(rt.problems, p)
	}
}

// set evaluates every expression of s with vars, then sets the fields, of cluster's state, of
// node's or of target's. The cluster's lock is held.
func (rt *runtime) set(cluster, path string, s map[string]string, node, target string, vars map[string]any) error {
	ms := rt.models[cluster]
	values := map[string]any{}
	for key := range s {
		v, err := rt.w.model.eval(path+".set."+key, vars)
		if err != nil {
			return err
		}
		if values[key], err = native(v); err != nil {
			return fmt.Errorf("%s.set.%s: %w", path, key, err)
		}
	}
	for key, v := range values {
		scope, field, _ := strings.Cut(key, ".")
		switch scope {
		case "cluster":
			ms.cluster[field] = v
		case "node":
			ms.nodes[node][field] = v
		case "target":
			if t, ok := ms.nodes[target]; ok {
				t[field] = v
			}
		}
	}
	if len(values) > 0 {
		ms.version++
	}
	return nil
}

// modelAnswer is the model's answer to call on cluster, whose lock is held: the first rule of
// the hook that holds, which may set state and the hook's facts.
func (rt *runtime) modelAnswer(cluster string, call simnode.Call) (string, bool) {
	rules := rt.w.model.m.Hooks[call.Hook]
	for i, r := range rules {
		path := fmt.Sprintf("model.hooks.%s[%d]", call.Hook, i)
		vars := rt.vars(cluster, call.Node, call.Target, &call)
		ok, err := rt.w.model.holds(path+".when", vars)
		if err != nil {
			rt.problem("%v, on %s on %s", err, call.Hook, call.Node)
			continue
		}
		if !ok {
			continue
		}
		answer := cmpOr(r.Answer, "OK")
		if r.Message != "" {
			v, err := rt.w.model.eval(path+".message", vars)
			if err != nil {
				rt.problem("%v, on %s on %s", err, call.Hook, call.Node)
				return "", false
			}
			msg, _ := v.(types.String)
			if word, _, _ := strings.Cut(answer, " "); word == "RETRY" && !strings.Contains(answer, " ") {
				// A RETRY's message follows its delay.
				answer += " 0s"
			}
			answer += " " + string(msg)
		}
		if r.Facts != "" {
			v, err := rt.w.model.eval(path+".facts", vars)
			var facts any
			if err == nil {
				facts, err = native(v)
			}
			m, ok := facts.(map[string]any)
			if err != nil || !ok {
				rt.problem("%s: the facts are not a map (%v), on %s on %s", path, err, call.Hook, call.Node)
				return "", false
			}
			n := rt.clusters[cluster].Nodes[call.Node]
			if n.HookFacts == nil {
				n.HookFacts = map[string]map[string]any{}
			}
			n.HookFacts[call.Hook] = m
		}
		if err := rt.set(cluster, path, r.Set, call.Node, call.Target, vars); err != nil {
			rt.problem("%v, on %s on %s", err, call.Hook, call.Node)
		}
		return answer, true
	}
	return "", false
}

// react applies the model's reactions to e on cluster, whose lock is held; a reaction with
// After happens later, its When then. The state settles after each change.
func (rt *runtime) react(cluster string, e simnode.Event) {
	ms := rt.models[cluster]
	ms.events++
	switch {
	case e.Kind == KindRun && e.Run != "":
		ms.run["state"] = runState(e.Detail, ms.run["state"])
		ms.run["kind"] = rt.runKinds[e.Run]
	case e.Kind == simnode.KindRequest:
		return
	}
	if e.Node != "" {
		for i, r := range rt.w.model.m.Events[string(e.Kind)] {
			path := fmt.Sprintf("model.events.%s[%d]", e.Kind, i)
			apply := func() {
				vars := rt.vars(cluster, e.Node, "", nil)
				ok, err := rt.w.model.holds(path+".when", vars)
				if err == nil && ok {
					err = rt.set(cluster, path, r.Set, e.Node, "", vars)
				}
				if err != nil {
					rt.problem("%v, on %s", err, e)
				}
			}
			if r.After > 0 {
				rt.after(r.After, action{cluster: cluster, do: func() {
					apply()
					rt.settle(cluster, fmt.Sprintf("%s's reaction to %q", path, e))
				}})
				continue
			}
			apply()
		}
	}
	rt.settle(cluster, fmt.Sprintf("%q", e))
}

// runState is the state of a run after the event of detail, as a run's record names it.
func runState(detail string, was any) string {
	switch detail {
	case "started", "resumed":
		return "Running"
	case "paused":
		return "Paused"
	case "stopped":
		return "Stopped"
	case "failed":
		return "Failed"
	case "fenced":
		return "Fenced"
	case "succeeded":
		return "Succeeded"
	case "rolled-back":
		return "RolledBack"
	}
	s, _ := was.(string)
	return s
}

// settle checks the model's invariants after a change of cluster, whose lock is held, and keeps
// the state when it changed.
func (rt *runtime) settle(cluster, after string) {
	ms := rt.models[cluster]
	if ms.version != ms.snapped {
		ms.snap(ms.events-1, time.Now())
		ms.snapped = ms.version
	}
	vars := rt.vars(cluster, "", "", nil)
	for i, inv := range rt.w.model.m.Invariants {
		path := fmt.Sprintf("model.invariants[%d]", i)
		if inv.Always != "" && !ms.broke[inv.Name] {
			ok, err := rt.w.model.holds(path+".always", vars)
			if err != nil || !ok {
				ms.broke[inv.Name] = true
				if err != nil {
					rt.problem("invariant %s of cluster %s: %v", inv.Name, cluster, err)
				} else {
					rt.problem("invariant %s of cluster %s broke at +%v, after %s", inv.Name, cluster, time.Since(epoch), after)
				}
			}
		}
		if inv.Sometimes != "" {
			if ok, err := rt.w.model.holds(path+".sometimes", vars); err == nil && ok {
				rt.mu.Lock()
				rt.sometimes[inv.Name] = true
				rt.mu.Unlock()
			}
		}
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
