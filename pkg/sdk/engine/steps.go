package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// runStep runs the step s of phase ph, a gate or an action, for target: on the target, on one
// node of on.anyOf, pinned in the record and kept across a resume, or on every node of on.each, at
// most maxParallel at once. Each call is HookService.Run with the run's cluster, ID and the step's
// name, and its arguments evaluated for the node it runs on. RETRY waits its delay; DENIED with a
// reason of done counts as OK; otherwise a gate's DENIED is retried until the phase's timeout and
// an action's ends the run. A disruptive gate whose condition holds passes only with
// AllowDisruption, without its hook.
func (p *descriptorPolicy) runStep(ctx context.Context, x Exec, ph Phase, gate bool, s orchestration.Step, target string) error {
	step := x.(exec).step
	if s.Disruptive != nil {
		holds, reason, err := p.disruption(s, target)
		switch {
		case err != nil:
			return poll.Permanent{Err: err}
		case holds && !p.e.req.AllowDisruption:
			return poll.Permanent{Err: fmt.Errorf("%s; pass --allow-disruption to go ahead", reason)}
		case holds:
			p.say(step, "", fmt.Sprintf("%s: %s gate %s: disruptive, allowed: %q", target, ph, s.Hook, reason))
			return nil
		}
	}
	call := func(ctx context.Context, node string, conn *client.Conn) error {
		return p.call(ctx, conn, ph, gate, s, step, node, target)
	}
	switch {
	case s.On.AnyOf != "":
		names, err := p.matching(s.On.AnyOf, target)
		if err != nil {
			return poll.Permanent{Err: err}
		}
		// A write asks the node it pinned again, although the selector no longer matches it:
		// that node may have run it. Once a call may have reached it, the write is asked of it
		// alone, also when a later call does not reach it.
		write := p.writes(s.Hook)
		pin := p.e.choice(step)
		sent := write && pin.Sent
		switch {
		case sent:
			names = []string{pin.Node}
		case len(names) == 0:
			return fmt.Errorf("%s: no node of the cluster is one of %s's on.anyOf %q", target, s.Hook, s.On.AnyOf)
		case write && pin.Node != "" && !slices.Contains(names, pin.Node):
			names = append([]string{pin.Node}, names...)
		}
		// A node that answered, whatever it answered, is the step's node. A read passes over a
		// node it did not reach; a write only over one its call never left for, since the node
		// may have run one whose answer was lost. A call that could not be made, as for arguments
		// that do not evaluate, fails on every node.
		_, err = p.e.viaNodes(ctx, step, write, names, func(err error) bool {
			_, answer := errors.AsType[hookAnswer](err)
			_, permanent := errors.AsType[poll.Permanent](err)
			if answer || permanent {
				return false
			}
			if write {
				return client.NotSent(err)
			}
			return !client.FromNode(err)
		}, func(name string, conn *client.Conn) error {
			return call(ctx, name, conn)
		})
		// A write whose call may have reached its node asks that node again, which replays the
		// result it kept.
		_, answer := errors.AsType[hookAnswer](err)
		_, permanent := errors.AsType[poll.Permanent](err)
		if write && err != nil && !answer && !permanent && !client.FromNode(err) && (sent || p.e.choice(step).Sent) && ctx.Err() == nil {
			return poll.Later{After: p.e.poll(), Err: err}
		}
		return err
	case s.On.Each != "":
		// A gate passes for no node of the cluster the run could not read: such a node is read
		// again on each attempt, and the gate retried until it was.
		if gate {
			p.e.readUnread(ctx)
		}
		names, err := p.matching(s.On.Each, target)
		if err != nil {
			return poll.Permanent{Err: err}
		}
		err = p.each(ctx, x, names, max(s.MaxParallel, 1), !gate, call)
		if _, permanent := errors.AsType[poll.Permanent](err); permanent || !gate {
			return err
		}
		if unread := p.e.unread(); len(unread) > 0 {
			return errors.Join(err, fmt.Errorf("%s: %s does not pass on a node the run could not read: %s", target, s.Hook, strs.And(unread)))
		}
		return err
	}
	return x.Call(ctx, target, func(conn *client.Conn) error { return call(ctx, target, conn) })
}

// disruption reports whether the step's disruptive condition holds for target, with its reason,
// or one naming the gate when it evaluates empty.
func (p *descriptorPolicy) disruption(s orchestration.Step, target string) (bool, string, error) {
	vars, err := p.stepVars(target, target)
	if err != nil {
		return false, "", err
	}
	holds, err := p.c.Bool(orchestration.PlaceStep, s.Disruptive.When, vars)
	if err != nil || !holds {
		return false, "", err
	}
	v, err := p.c.Eval(orchestration.PlaceStep, s.Disruptive.Reason, vars)
	if err != nil {
		return false, "", err
	}
	return true, cmp.Or(fmt.Sprint(v), "the gate "+s.Hook+" disrupts the cluster"), nil
}

// matching are the cluster's nodes, by name, for which expr holds as a step's on with the node as
// node and target as target.
func (p *descriptorPolicy) matching(expr, target string) ([]string, error) {
	var names []string
	for _, name := range p.clusterNodes() {
		vars, err := p.stepVars(name, target)
		if err != nil {
			return nil, err
		}
		ok, err := p.c.Bool(orchestration.PlaceStep, expr, vars)
		if err != nil {
			return nil, fmt.Errorf("%s: on %q: %w", name, expr, err)
		}
		if ok {
			names = append(names, name)
		}
	}
	return names, nil
}

// each calls call on every node of names, at most parallel at once; with stopAtDenial, as for an
// action, no batch starts after one that gave a permanent error. A permanent error wins over
// another, which wins over a retry, which waits the longest delay asked for; without
// stopAtDenial, as for a gate, another error waits that delay too.
func (p *descriptorPolicy) each(ctx context.Context, x Exec, names []string, parallel int, stopAtDenial bool, call func(ctx context.Context, node string, conn *client.Conn) error) error {
	errs := make([]error, len(names))
	for i, batch := 0, names; len(batch) > 0; i += parallel {
		n := min(parallel, len(batch))
		var wg sync.WaitGroup
		for j, name := range batch[:n] {
			wg.Go(func() {
				errs[i+j] = x.Call(ctx, name, func(conn *client.Conn) error { return call(ctx, name, conn) })
			})
		}
		wg.Wait()
		batch = batch[n:]
		if stopAtDenial && slices.ContainsFunc(errs[i:i+n], func(err error) bool {
			_, denied := errors.AsType[poll.Permanent](err)
			return denied
		}) {
			break
		}
	}
	var plain error
	var later *poll.Later
	for _, err := range errs {
		if err == nil {
			continue
		}
		if _, ok := errors.AsType[poll.Permanent](err); ok {
			return err
		}
		if l, ok := errors.AsType[poll.Later](err); ok {
			if later == nil || l.After > later.After {
				later = &l
			}
			continue
		}
		if plain == nil {
			plain = err
		}
	}
	switch {
	// A gate that one node denies is asked again no sooner than another node asked for.
	case plain != nil && later != nil && !stopAtDenial:
		return poll.Later{After: later.After, Err: plain}
	case plain != nil:
		return plain
	case later != nil:
		return *later
	}
	return nil
}

// call calls the step's hook once on node, about target, and judges its answer.
func (p *descriptorPolicy) call(ctx context.Context, conn *client.Conn, ph Phase, gate bool, s orchestration.Step, step, node, target string) error {
	resp, err := p.run(client.Unbounded(ctx), conn, s, step, node, target)
	if err != nil {
		if _, args := errors.AsType[argsError](err); args {
			return poll.Permanent{Err: err}
		}
		// A hook that failed rather than answered, or was called wrong, fails the same way when
		// called again: the run stops at the step, which --resume calls again.
		if client.IsReason(err, reason.HookFailed) || client.IsReason(err, reason.HookArgs) {
			return poll.Permanent{Err: fmt.Errorf("%s on %s: %w", s.Hook, node, err)}
		}
		return err
	}
	kind := "action"
	if gate {
		kind = "gate"
	}
	word := answerWord(resp)
	denied := reasonOf(resp)
	done := resp.Result == hookv1.RunResponse_RESULT_DENIED && (slices.Contains(s.Done, denied) || slices.Contains(s.Done, resp.Reason.GetReason()))
	if done {
		word += " (done)"
	}
	p.say(step, node, fmt.Sprintf("%s: %s %s %s on %s: %s %q", target, ph, kind, s.Hook, node, word, resp.Message))
	switch {
	case resp.Result == hookv1.RunResponse_RESULT_OK, done:
		return nil
	case resp.Result == hookv1.RunResponse_RESULT_RETRY:
		after := resp.RetryAfter.AsDuration()
		if after <= 0 {
			after = p.e.poll()
		}
		return hookAnswer{poll.Later{After: after, Err: fmt.Errorf("%s on %s answered %s: %s", s.Hook, node, word, resp.Message)}, resp}
	case resp.Result == hookv1.RunResponse_RESULT_DENIED:
		err := fmt.Errorf("%s on %s denied it: %s: %s", s.Hook, node, denied, resp.Message)
		if gate {
			return hookAnswer{err, resp}
		}
		return hookAnswer{poll.Permanent{Err: err}, resp}
	}
	return poll.Permanent{Err: fmt.Errorf("%s on %s answered %s", s.Hook, node, resp.Result)}
}

// writes reports whether the hook of the flavor's hook table writes.
func (p *descriptorPolicy) writes(hookName string) bool {
	if p.c.Bundle.Hooks == nil {
		return false
	}
	_, schema, ok := p.c.Bundle.Hooks.Hook(hookName)
	return ok && schema.GetEffect() == hookv1.HookSchema_EFFECT_WRITE
}

// run calls the hook of the step s once on node, about target, with its arguments evaluated for
// the node, as the step's next attempt, bounded as ctx is: a step's call is unbounded, a health
// look's has the client's timeout. An argument that cannot be evaluated is an argsError.
func (p *descriptorPolicy) run(ctx context.Context, conn *client.Conn, s orchestration.Step, step, node, target string) (*hookv1.RunResponse, error) {
	in, err := p.args(s, node, target)
	if err != nil {
		return nil, argsError{err}
	}
	p.mu.Lock()
	p.attempts[step]++
	attempt := p.attempts[step]
	p.mu.Unlock()
	return hookv1connect.NewHookServiceClient(conn.RPC()).Run(ctx, &hookv1.RunRequest{
		Hook: s.Hook, Cluster: p.e.Nodes.Cluster().Name(), Run: p.e.runID(), Step: step, Target: target, Args: in, Attempt: attempt,
	})
}

// argsError is the error of a step whose arguments cannot be evaluated.
type argsError struct{ error }

func (a argsError) Unwrap() error { return a.error }

// args are the step's arguments, evaluated for the step run on node about target.
func (p *descriptorPolicy) args(s orchestration.Step, node, target string) (*structpb.Struct, error) {
	vars, err := p.stepVars(node, target)
	if err != nil {
		return nil, err
	}
	args := map[string]any{}
	for name, expr := range s.Args {
		if args[name], err = p.c.Eval(orchestration.PlaceStep, expr, vars); err != nil {
			return nil, fmt.Errorf("%s: %s's argument %s: %w", target, s.Hook, name, err)
		}
	}
	in, err := structpb.NewStruct(args)
	if err != nil {
		return nil, fmt.Errorf("%s: %s's arguments: %w", target, s.Hook, err)
	}
	return in, nil
}

// hookAnswer is a hook's answer, resp, that does not let the run go on, as opposed to a call that
// did not reach its node, which an on.anyOf step tries on the next.
type hookAnswer struct {
	error
	resp *hookv1.RunResponse
}

func (a hookAnswer) Unwrap() error { return a.error }

// say says the line of a step's answer on node unless it said the same line last.
func (p *descriptorPolicy) say(step, node, line string) {
	key := step + "\x00" + node
	p.mu.Lock()
	same := p.said[key] == line
	p.said[key] = line
	p.mu.Unlock()
	if !same {
		p.e.say("%s", line)
	}
}
