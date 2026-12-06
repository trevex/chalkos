package rotation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/hookcall"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
)

// descriptorRotations runs the rotation of a material or group that its flavor's descriptor
// declares (orchestration.Rotation). In every phase the nodes its each selects take the phase one
// at a time: before must pass on a node before its turn, the node gets its materials, the hooks
// run on it, each asked again after a RETRY until it answers otherwise, and the node counts once
// it holds its materials and gate passes on it. The other holders get their
// materials side by side after them, as in the generic rotation. Once every node applied the
// refresh, refresh runs. The finish waits for finishAfter after the switch and for finishGate, and
// the rotation pauses after the phases of pauseAfter, where notes gives what the operator reads.
type descriptorRotations struct {
	c   *orchestration.Compiled
	rot orchestration.Rotation
}

var _ rotations = descriptorRotations{}

// descriptorRotationOf is what the bundle's descriptor declares of the rotation of t; false
// without an entry.
func descriptorRotationOf(b *orchestration.Bundle, t clustersecrets.Target) (descriptorRotations, bool, error) {
	if b == nil || b.Descriptor == nil {
		return descriptorRotations{}, false, nil
	}
	rot, ok := b.Descriptor.Rotations[t.Name]
	if !ok {
		return descriptorRotations{}, false, nil
	}
	c, err := orchestration.Compile(b)
	if err != nil {
		return descriptorRotations{}, false, err
	}
	return descriptorRotations{c: c, rot: rot}, true, nil
}

// runVars are what a rotation's expressions read: each node passed that takes part, with its
// roles, by name, and the cluster and the rotation.
type runVars struct {
	nodes    map[string]map[string]any
	cluster  map[string]any
	rotation map[string]any
}

func (x descriptorRotations) varsOf(r *Run) runVars {
	flavor := x.c.Bundle.Descriptor.Flavor
	v := runVars{nodes: map[string]map[string]any{}}
	var list []any
	for _, n := range r.Nodes() {
		node := orchestration.DeclaredNode(flavor, n.Name, n.Documents)
		node["role"] = x.c.DeclaredRoles(node)
		v.nodes[n.Name] = node
		list = append(list, node)
	}
	rot := r.Rotation()
	materials := []any{}
	for _, m := range rot.Materials {
		materials = append(materials, m)
	}
	v.cluster = map[string]any{"name": r.cluster, "nodes": list}
	v.rotation = map[string]any{"target": rot.Target, "phase": string(rot.Phase), "materials": materials}
	return v
}

// of are the variables of an expression about the node on, as node, and target, empty for a step
// of no target.
func (v runVars) of(on, target string) map[string]any {
	vars := map[string]any{"node": v.nodes[on], "role": v.nodes[on]["role"], "cluster": v.cluster, "rotation": v.rotation}
	if target != "" {
		vars["target"] = v.nodes[target]
	}
	return vars
}

// inTurn are the nodes that take part that each selects, in the order passed.
func (x descriptorRotations) inTurn(r *Run, v runVars) ([]string, error) {
	var names []string
	for _, n := range r.Nodes() {
		ok := true
		if x.rot.Each != "" {
			var err error
			if ok, err = x.c.Bool(orchestration.PlaceRotation, x.rot.Each, v.of(n.Name, n.Name)); err != nil {
				return nil, fmt.Errorf("%s: each %q: %w", n.Name, x.rot.Each, err)
			}
		}
		if ok {
			names = append(names, n.Name)
		}
	}
	return names, nil
}

// CheckStart refuses a rotation whose each selects none of the nodes that take part.
func (x descriptorRotations) CheckStart(_ context.Context, r *Run) error {
	names, err := x.inTurn(r, x.varsOf(r))
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("the rotation of %s runs on the nodes its each %q selects, and it selects none of the nodes of cluster %s", r.Target(), x.rot.Each, r.cluster)
	}
	return nil
}

// Converge takes the nodes each selects through the phase in turn, then delivers the other
// holders their materials side by side, and runs refresh once every node applied the refresh.
func (x descriptorRotations) Converge(ctx context.Context, r *Run) ([]NodeWait, error) {
	rot := r.Rotation()
	v := x.varsOf(r)
	names, err := x.inTurn(r, v)
	if err != nil {
		return nil, err
	}
	phase := string(rot.Phase)
	c := Convergence{
		What: "to apply the " + phase + " phase",
		Done: "%s applied the " + phase + " phase",
		Deliver: func(ctx context.Context, name string) error {
			if err := r.DeliverMaterials(ctx, name); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(ctx, r.Timeout())
			defer cancel()
			for i, s := range x.rot.Hooks {
				if err := x.untilAnswered(ctx, r, v, s, fmt.Sprintf("hooks[%d]", i), name); err != nil {
					return err
				}
			}
			return nil
		},
		Check: func(ctx context.Context, name string, st *nodev1.StatusResponse) error {
			if err := holds(r, name, st); err != nil {
				return err
			}
			if x.rot.Gate != nil {
				_, err := x.call(ctx, r, v, *x.rot.Gate, "gate", name, name)
				return err
			}
			return nil
		},
	}
	ready := func(ctx context.Context, name string) *NodeWait {
		if x.rot.Before == nil {
			return nil
		}
		if _, err := x.call(ctx, r, v, *x.rot.Before, "before", name, name); err != nil {
			return &NodeWait{Node: name, What: fmt.Sprintf("%s to pass on %s", x.rot.Before.Hook, name), Err: err}
		}
		return nil
	}
	if waits := r.ConvergeInTurn(ctx, names, c, ready); len(waits) > 0 {
		return waits, nil
	}
	holders, err := r.holders(func(name string) bool { return !slices.Contains(names, name) })
	if err != nil {
		return nil, err
	}
	if waits := r.Converge(ctx, holders, materialConvergence(r)); len(waits) > 0 {
		return waits, nil
	}
	if rot.Phase != clustersecrets.PhaseRefresh || rot.Applied || x.rot.Refresh == nil {
		return nil, nil
	}
	return x.runRefresh(ctx, r, v, "refresh")
}

// untilAnswered calls a hook of hooks on the node in its turn, again after each RETRY's delay,
// until it answers otherwise or ctx ends: hooks run as part of the node's delivery.
func (x descriptorRotations) untilAnswered(ctx context.Context, r *Run, v runVars, s orchestration.Step, path, name string) error {
	for {
		_, err := x.call(ctx, r, v, s, path, name, name)
		retry, ok := errors.AsType[*hookcall.Retry](err)
		if !ok {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ctx.Err(), retry)
		case <-time.After(max(retry.After, time.Second)):
		}
	}
}

// runRefresh runs refresh under the step name: a RETRY waits for it, DENIED or a failed hook stops
// the phase.
func (x descriptorRotations) runRefresh(ctx context.Context, r *Run, v runVars, step string) ([]NodeWait, error) {
	on, err := x.onAll(ctx, r, v, *x.rot.Refresh, step)
	if retry, ok := errors.AsType[*hookcall.Retry](err); ok {
		return []NodeWait{{Node: on, What: fmt.Sprintf("%s to finish on %s", x.rot.Refresh.Hook, on), Err: retry}}, nil
	}
	return nil, err
}

// holds checks that the node holds its materials as the secrets give it now and that its granted
// units run with them.
func holds(r *Run, name string, st *nodev1.StatusResponse) error {
	n, err := r.node(name)
	if err != nil {
		return err
	}
	cut, err := r.cut(n)
	if err != nil {
		return err
	}
	if !sdkmaterials.Current(st.GetMaterials(), cut) {
		return errors.New("holds other materials than the secrets give it")
	}
	return UnitsRestarted(name, st)
}

func (descriptorRotations) Complete(context.Context, *Run) error { return nil }

// PausesAfter pauses after the phases of pauseAfter.
func (x descriptorRotations) PausesAfter(_ clustersecrets.Target, phase clustersecrets.Phase) bool {
	return slices.Contains(x.rot.PauseAfter, string(phase))
}

// Paused gives the message lines of notes, of each node it runs on.
func (x descriptorRotations) Paused(ctx context.Context, r *Run) ([]string, error) {
	if x.rot.Notes == nil {
		return nil, nil
	}
	var notes []string
	_, err := x.on(ctx, r, x.varsOf(r), *x.rot.Notes, "notes", func(a *hookcall.Answer) {
		for line := range strings.Lines(a.Message) {
			if line = strings.TrimSpace(line); line != "" {
				notes = append(notes, line)
			}
		}
	})
	return notes, err
}

// FinishGuard waits until finishAfter, evaluated now, has passed since the switch, unless now, and
// then for finishGate. A RETRY of finishGate runs refresh again, at most once per Timeout.
func (x descriptorRotations) FinishGuard(ctx context.Context, r *Run, now bool) (*Guard, error) {
	v := x.varsOf(r)
	if x.rot.FinishAfter != "" && !now {
		d, err := x.c.Duration(orchestration.PlaceRotationFinish, x.rot.FinishAfter, map[string]any{"cluster": v.cluster, "rotation": v.rotation})
		if err != nil {
			return nil, fmt.Errorf("finishAfter: %w", err)
		}
		if until := r.Rotation().Switched.Add(d); time.Now().Before(until) {
			return &Guard{Reason: fmt.Sprintf("the old value is in use until %s, %s after the switch", until.UTC().Format(time.RFC3339), d), Until: until, Overridable: true}, nil
		}
	}
	if x.rot.FinishGate == nil {
		return nil, nil
	}
	on, err := x.onAll(ctx, r, v, *x.rot.FinishGate, "finishGate")
	retry, ok := errors.AsType[*hookcall.Retry](err)
	if !ok {
		return nil, err
	}
	if x.rot.Refresh != nil && (r.Last("refresh again").IsZero() || time.Since(r.Last("refresh again")) >= r.Timeout()) {
		r.Done("refresh again")
		if _, err := x.runRefresh(ctx, r, v, fmt.Sprintf("refresh-%d", time.Now().UnixNano())); err != nil {
			return nil, err
		}
	}
	return &Guard{Reason: fmt.Sprintf("%s on %s answered RETRY: %s", x.rot.FinishGate.Hook, on, retry.Message)}, nil
}

func (descriptorRotations) Finished(clustersecrets.Target) (string, string) {
	return "every holder has the new value only", ""
}

// onAll runs the step on.anyOf or on.each and passes once it answers OK everywhere; it returns the
// node of the last call.
func (x descriptorRotations) onAll(ctx context.Context, r *Run, v runVars, s orchestration.Step, path string) (string, error) {
	return x.on(ctx, r, v, s, path, func(*hookcall.Answer) {})
}

// on runs a step of no target: on the first node of its on.anyOf that answers, or on every node
// of its on.each, in the order passed, until one does not answer OK. Each OK answer goes to ok.
// It returns the node of the last call.
func (x descriptorRotations) on(ctx context.Context, r *Run, v runVars, s orchestration.Step, path string, ok func(*hookcall.Answer)) (string, error) {
	expr := s.On.AnyOf
	if expr == "" {
		expr = s.On.Each
	}
	var names []string
	for _, n := range r.Nodes() {
		match, err := x.c.Bool(orchestration.PlaceRotation, expr, v.of(n.Name, ""))
		if err != nil {
			return n.Name, fmt.Errorf("%s: on %q: %w", n.Name, expr, err)
		}
		if match {
			names = append(names, n.Name)
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("%s: no node of cluster %s is one of %q", path, r.cluster, expr)
	}
	if s.On.Each != "" {
		for _, name := range names {
			a, err := x.call(ctx, r, v, s, path, name, "")
			if err != nil {
				return name, err
			}
			ok(a)
		}
		return names[len(names)-1], nil
	}
	write := x.c.Bundle.Writes(s.Hook)
	var last error
	for _, name := range names {
		a, err := x.call(ctx, r, v, s, path, name, "")
		if err == nil {
			ok(a)
			return name, nil
		}
		// A node that answered is the step's node. A read passes over a node it did not reach, a
		// write only over one its call never left for, since the node may have run it.
		if answered(err) || write && !client.NotSent(err) || !write && client.FromNode(err) || ctx.Err() != nil {
			return name, err
		}
		last = err
	}
	return names[len(names)-1], last
}

// answered reports whether err is a hook's answer or its failure, rather than a call that did not
// reach its node.
func answered(err error) bool {
	_, denied := errors.AsType[*hookcall.Denied](err)
	_, retry := errors.AsType[*hookcall.Retry](err)
	_, failed := errors.AsType[*hookcall.Failed](err)
	return denied || retry || failed
}

// call calls the step's hook once on the node on, about target, empty for a step of no target,
// with its arguments evaluated for them, under the rotation's run and the step's path in the
// phase, and says its answer once. DENIED with a reason of the step's done counts as OK; RETRY,
// DENIED and a failed hook are hookcall's errors.
func (x descriptorRotations) call(ctx context.Context, r *Run, v runVars, s orchestration.Step, path, on, target string) (*hookcall.Answer, error) {
	rot := r.Rotation()
	vars := v.of(on, target)
	if s.When != "" {
		ok, err := x.c.Bool(orchestration.PlaceRotation, s.When, vars)
		if err != nil || !ok {
			return &hookcall.Answer{}, err
		}
	}
	args := map[string]any{}
	for name, e := range s.Args {
		val, err := x.c.Eval(orchestration.PlaceRotation, e, vars)
		if err != nil {
			return nil, fmt.Errorf("%s: the argument %s: %w", s.Hook, name, err)
		}
		args[name] = val
	}
	in, err := structpb.NewStruct(args)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.Timeout())
	defer cancel()
	var a *hookcall.Answer
	err = r.Call(ctx, on, func(conn *client.Conn) error {
		var err error
		a, err = hookcall.Call(ctx, conn, hookcall.Request{
			Hook: s.Hook, Cluster: r.cluster, Run: runID(r.cluster, rot), Step: string(rot.Phase) + "/" + path, Target: target, Args: in,
		})
		return err
	})
	about := ""
	if target != "" {
		about = target + ": "
	}
	word, message := "OK", ""
	denied, isDenied := errors.AsType[*hookcall.Denied](err)
	retry, isRetry := errors.AsType[*hookcall.Retry](err)
	switch {
	case err == nil:
		message = a.Message
	case isDenied && denied.Done(s.Done):
		word, message, err, a = "DENIED "+denied.Reason+" (done)", denied.Message, nil, &hookcall.Answer{Message: denied.Message}
	case isDenied:
		word, message = "DENIED "+denied.Reason, denied.Message
	case isRetry:
		word, message = "RETRY", retry.Message
	default:
		return nil, err
	}
	r.SayOnce("  %s%s %s on %s: %s %q", about, path, s.Hook, on, word, message)
	return a, err
}

// runID is the run a rotation's hook calls name, under which chalkd keeps a write hook's result:
// one per rotation, told apart by when it began.
func runID(cluster string, rot clustersecrets.Rotation) string {
	return fmt.Sprintf("rotate-%s-%s-%d", cluster, rot.Target, rot.Begun.UnixNano())
}
