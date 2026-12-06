// Package phase runs the actions of a descriptor's phase that no engine run holds, such as the
// remove phase of chalkctl node remove and the revoke phase of a revocation: each action's hook on
// the target, on the first node its on.anyOf selects that answers, or on every node its on.each
// selects, through HookService.
package phase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/hookcall"
)

// Node is a node of the cluster: its name and its desired documents, which its roles are of.
type Node struct {
	Name      string
	Documents []config.Document
}

// Runner runs actions on a cluster's nodes.
type Runner struct {
	Compiled *orchestration.Compiled
	// Cluster is the cluster's name; Run the run the calls name, under which chalkd keeps a write
	// hook's result.
	Cluster, Run string
	// Nodes are the cluster's nodes, in the order an on.anyOf tries them.
	Nodes []Node
	// Call runs fn on a connection to the node; its error names the node.
	Call func(ctx context.Context, node string, fn func(conn *client.Conn) error) error
	// Say, when set, hears each answer.
	Say func(format string, args ...any)
	// Steps are the OK answers of the actions run, by hook, as a bootstrap's clusterId reads
	// them: {"facts": …, "message": …}. Actions sets it.
	Steps map[string]any
}

// Actions runs the steps of the phase in order, about target, empty for none, with the variables
// of place and extra, such as entry for the revoke phase. A RETRY is asked again after its
// delay until ctx ends; a DENIED with a reason of the step's done counts as OK; another DENIED
// or a failed hook stops the phase.
func (r *Runner) Actions(ctx context.Context, phase string, place orchestration.Place, steps []orchestration.Step, target string, extra map[string]any) error {
	vars := r.vars(target, extra)
	for i, s := range steps {
		if s.When != "" {
			ok, err := r.Compiled.Bool(place, s.When, vars(target))
			if err != nil {
				return fmt.Errorf("%s: when %q: %w", s.Hook, s.When, err)
			}
			if !ok {
				continue
			}
		}
		if err := r.step(ctx, fmt.Sprintf("%s/%d-%s", phase, i, s.Hook), place, s, target, vars); err != nil {
			return err
		}
	}
	return nil
}

// vars are the variables of an expression about node: node and role, target, the cluster and
// extra.
func (r *Runner) vars(target string, extra map[string]any) func(node string) map[string]any {
	flavor := r.Compiled.Bundle.Descriptor.Flavor
	nodes := map[string]map[string]any{}
	var list []any
	for _, n := range r.Nodes {
		node := orchestration.DeclaredNode(flavor, n.Name, n.Documents)
		node["role"] = r.Compiled.DeclaredRoles(node)
		nodes[n.Name] = node
		list = append(list, node)
	}
	cluster := map[string]any{"name": r.Cluster, "nodes": list}
	return func(name string) map[string]any {
		v := map[string]any{"cluster": cluster}
		if n, ok := nodes[name]; ok {
			v["node"], v["role"] = n, n["role"]
		}
		if t, ok := nodes[target]; ok {
			v["target"] = t
		}
		for k, e := range extra {
			v[k] = e
		}
		return v
	}
}

// step runs one step where its on says.
func (r *Runner) step(ctx context.Context, step string, place orchestration.Place, s orchestration.Step, target string, vars func(string) map[string]any) error {
	if s.On.Target {
		return r.call(ctx, step, place, s, target, target, vars)
	}
	expr := s.On.AnyOf
	if expr == "" {
		expr = s.On.Each
	}
	var names []string
	for _, n := range r.Nodes {
		ok, err := r.Compiled.Bool(place, expr, vars(n.Name))
		if err != nil {
			return fmt.Errorf("%s: %s: on %q: %w", s.Hook, n.Name, expr, err)
		}
		if ok {
			names = append(names, n.Name)
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("%s: no node of cluster %s is one of %q", s.Hook, r.Cluster, expr)
	}
	if s.On.Each != "" {
		for _, name := range names {
			if err := r.call(ctx, step, place, s, name, target, vars); err != nil {
				return err
			}
		}
		return nil
	}
	write := r.Compiled.Bundle.Writes(s.Hook)
	var err error
	for _, name := range names {
		if err = r.call(ctx, step, place, s, name, target, vars); err == nil {
			return nil
		}
		// A node that answered is the step's node. A read passes over a node it did not reach, a
		// write only over one its call never left for, since the node may have run it.
		if answered(err) || write && !client.NotSent(err) || !write && client.FromNode(err) || ctx.Err() != nil {
			return err
		}
	}
	return err
}

// answered reports whether err is a hook's answer or its failure.
func answered(err error) bool {
	_, denied := errors.AsType[*hookcall.Denied](err)
	_, failed := errors.AsType[*hookcall.Failed](err)
	return denied || failed
}

// call calls the step's hook on the node on, about target, again after each RETRY's delay.
func (r *Runner) call(ctx context.Context, step string, place orchestration.Place, s orchestration.Step, on, target string, vars func(string) map[string]any) error {
	args := map[string]any{}
	for name, e := range s.Args {
		v, err := r.Compiled.Eval(place, e, vars(on))
		if err != nil {
			return fmt.Errorf("%s: the argument %s: %w", s.Hook, name, err)
		}
		args[name] = v
	}
	in, err := structpb.NewStruct(args)
	if err != nil {
		return err
	}
	for attempt := uint32(1); ; attempt++ {
		var a *hookcall.Answer
		err := r.Call(ctx, on, func(conn *client.Conn) error {
			var err error
			a, err = hookcall.Call(ctx, conn, hookcall.Request{
				Hook: s.Hook, Cluster: r.Cluster, Run: r.Run, Step: step, Target: target, Args: in, Attempt: attempt,
			})
			return err
		})
		denied, isDenied := errors.AsType[*hookcall.Denied](err)
		retry, isRetry := errors.AsType[*hookcall.Retry](err)
		switch {
		case err == nil:
			r.say("%s on %s: OK %q", s.Hook, on, a.Message)
			if r.Steps == nil {
				r.Steps = map[string]any{}
			}
			facts := a.Facts
			if facts == nil {
				facts = map[string]any{}
			}
			r.Steps[s.Hook] = map[string]any{"facts": facts, "message": a.Message}
			return nil
		case isDenied && denied.Done(s.Done):
			r.say("%s on %s: DENIED %s (done) %q", s.Hook, on, denied.Reason, denied.Message)
			return nil
		case !isRetry:
			return err
		}
		r.say("%s on %s: RETRY %q", s.Hook, on, retry.Message)
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ctx.Err(), retry)
		case <-time.After(max(retry.After, time.Second)):
		}
	}
}

func (r *Runner) say(format string, args ...any) {
	if r.Say != nil {
		r.Say(format, args...)
	}
}
