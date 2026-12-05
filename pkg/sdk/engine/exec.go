package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// exec is the Exec of a node's hook or of a constraint: step names the hook in the record's pinned
// choices and in its calls' result keys, as "upgrade/cp3/beforeReboot/etcd-quorum".
type exec struct {
	e      *Engine
	flavor string
	step   string
}

// execFor is the Exec of the node's hook h in phase p. Its step names the hold the node is in
// from its second on, as "upgrade/cp3/h2/beforeReboot/etcd-quorum", for the hold's phases and its
// release alike: chalkd keeps a write hook's result by run and step, so a node held again in the
// same run, as after a resume of a run that released it, runs its hooks again rather than getting
// the results of the hold before, while a resume of an open hold or of its release gets them.
func (e *Engine) execFor(n *node, p Phase, h Hook) exec {
	step := string(e.req.Kind) + "/" + n.name + "/"
	e.mu.Lock()
	if r := e.nodeRecord(n.name); r != nil && r.Holds > 1 {
		step += fmt.Sprintf("h%d/", r.Holds)
	}
	e.mu.Unlock()
	return exec{e: e, flavor: n.flavor, step: step + string(p) + "/" + cmp.Or(h.Step, h.Name)}
}

func (x exec) Say(format string, args ...any) { x.e.say(format, args...) }
func (x exec) Poll() time.Duration            { return x.e.poll() }
func (x exec) Cluster() flavor.Cluster        { return x.e.Nodes.Cluster() }
func (x exec) Option(name string) string      { return x.e.req.Options[x.flavor][name] }

// Call calls fn on node once the run may still send something: a hook's call may change the node.
func (x exec) Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
	if err := x.e.allowed(ctx); err != nil {
		return err
	}
	return x.e.call(ctx, node, fn)
}

func (x exec) Via(ctx context.Context, prefer string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	names := slices.Clone(x.e.coordinators)
	if i := slices.Index(names, prefer); i > 0 {
		names = append([]string{prefer}, slices.Delete(names, i, i+1)...)
	}
	if len(names) == 0 {
		return "", ErrNoCoordinator
	}
	return x.e.viaNodes(ctx, x.step, names, next, func(_ string, conn *client.Conn) error { return fn(conn) })
}

// viaNodes calls fn on the first of names that answers: the run's pinned choice for step first,
// then the others in order, moving on past those whose error next accepts. It pins the node it
// tries in the record before it calls it, and records the pin sent once a call may have reached
// it. It asks no other node once the run may send nothing
// more, cannot save its choice, or was refused for a newer fence.
func (e *Engine) viaNodes(ctx context.Context, step string, names []string, next func(error) bool, fn func(name string, conn *client.Conn) error) (string, error) {
	names = slices.Clone(names)
	if pinned := e.pinned(step); pinned != "" {
		if i := slices.Index(names, pinned); i > 0 {
			names = append([]string{pinned}, slices.Delete(names, i, i+1)...)
		}
	}
	var refused error
	var tried string
	return flavor.ViaFirst(ctx, func(ctx context.Context, name string, fn func(*client.Conn) error) error {
		if refused = e.allowed(ctx); refused != nil {
			return refused
		}
		if refused = e.pin(ctx, step, name); refused != nil {
			return refused
		}
		// The lease may have lapsed while the pin was saved.
		if refused = e.allowed(ctx); refused != nil {
			return refused
		}
		tried = name
		err := e.call(ctx, name, fn)
		if !client.NotSent(err) {
			if serr := e.sent(ctx, step); serr != nil && ctx.Err() == nil {
				return errors.Join(err, serr)
			}
		}
		return err
	}, names, func(err error) bool {
		_, fenced := Fenced(err)
		return refused == nil && !fenced && next(err)
	}, func(conn *client.Conn) error { return fn(tried, conn) })
}

func (x exec) Each(ctx context.Context, names []string, fn func(ctx context.Context, conn *client.Conn) (any, error)) []NodeResult {
	if names == nil {
		names = x.e.req.All
	}
	var all []NodeResult
	for _, name := range names {
		var r *NodeResult
		err := x.e.call(ctx, name, func(conn *client.Conn) error {
			info, err := conn.Info(ctx, &nodev1.InfoRequest{})
			if err != nil {
				return err
			}
			if info.GetFlavor() == x.flavor {
				// A run's callback may change the node: it gets the node only while the run's
				// lease holds. A plan reads the nodes before the run has one.
				if x.e.started() {
					if err := x.e.allowed(ctx); err != nil {
						r = &NodeResult{Node: name, Err: err}
						return nil
					}
				}
				v, err := fn(ctx, conn)
				// A callback refused for a newer fence ends the run as a call does.
				x.e.noteFenced(err)
				r = &NodeResult{Node: name, Value: v, Err: err}
			}
			return nil
		})
		switch {
		case err != nil:
			all = append(all, NodeResult{Node: name, Err: err})
		case r != nil:
			all = append(all, *r)
		}
	}
	return all
}

// pinned is the node the run pinned for the hook step; "" without one.
func (e *Engine) pinned(step string) string { return e.choice(step).Node }

// choice is the run's choice for the hook step; the zero Choice without one.
func (e *Engine) choice(step string) Choice {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rec == nil {
		return Choice{}
	}
	for _, c := range e.rec.Choices {
		if c.Step == step {
			return c
		}
	}
	return Choice{}
}

// pin records that the hook step tries node, before the call, and saves the record; a choice of
// another node than before was sent nothing yet.
func (e *Engine) pin(ctx context.Context, step, node string) error {
	e.mu.Lock()
	if e.rec == nil {
		e.mu.Unlock()
		return nil
	}
	i := slices.IndexFunc(e.rec.Choices, func(c Choice) bool { return c.Step == step })
	switch {
	case i < 0:
		e.rec.Choices = append(e.rec.Choices, Choice{Step: step, Node: node})
	case e.rec.Choices[i].Node != node:
		e.rec.Choices[i] = Choice{Step: step, Node: node}
	}
	e.mu.Unlock()
	return e.save(ctx)
}

// sent records that a call of the hook step may have reached its pinned node, and saves the
// record when that is news.
func (e *Engine) sent(ctx context.Context, step string) error {
	e.mu.Lock()
	if e.rec == nil {
		e.mu.Unlock()
		return nil
	}
	i := slices.IndexFunc(e.rec.Choices, func(c Choice) bool { return c.Step == step })
	if i < 0 || e.rec.Choices[i].Sent {
		e.mu.Unlock()
		return nil
	}
	e.rec.Choices[i].Sent = true
	e.mu.Unlock()
	return e.save(ctx)
}

// constraintExec is the Exec of a policy's constraints.
func (e *Engine) constraintExec(p Policy) exec {
	return exec{e: e, flavor: p.Flavor(), step: string(e.req.Kind) + "/constraints/" + p.Flavor()}
}
