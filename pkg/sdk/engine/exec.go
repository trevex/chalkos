package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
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
	return x.e.viaNodes(ctx, x.step, false, names, next, func(_ string, conn *client.Conn) error { return fn(conn) })
}

// viaNodes calls fn on the first of names that answers: the run's pinned choice for step first,
// then the others in order, moving on past those whose error next accepts. It pins the node it
// tries in the record before it calls it; for a write, as sent, which a call that never left
// takes back, so a crash during the call leaves a record that says it may have reached the node.
// It asks no other node once the run may send nothing more, cannot save its choice, or was
// refused for a newer fence.
func (e *Engine) viaNodes(ctx context.Context, step string, write bool, names []string, next func(error) bool, fn func(name string, conn *client.Conn) error) (string, error) {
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
		before := e.choice(step)
		if refused = e.pin(ctx, step, name, write); refused != nil {
			return refused
		}
		// The lease may have lapsed while the pin was saved.
		if refused = e.allowed(ctx); refused != nil {
			return refused
		}
		tried = name
		err := e.call(ctx, name, fn)
		// A write's call that never left takes back the sent its pin said, unless an earlier call
		// may have reached the node.
		if write && client.NotSent(err) && !(before.Node == name && before.Sent) {
			// A pin that cannot be taken back stops the step here: another node must not run it.
			if serr := e.pin(ctx, step, name, false); serr != nil && ctx.Err() == nil {
				refused = serr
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

// pin records that the hook step tries node, before the call, with whether a call may have
// reached it, and saves the record; another node than before was sent nothing yet.
func (e *Engine) pin(ctx context.Context, step, node string, sent bool) error {
	e.mu.Lock()
	if e.rec == nil {
		e.mu.Unlock()
		return nil
	}
	c := Choice{Step: step, Node: node, Sent: sent}
	i := slices.IndexFunc(e.rec.Choices, func(c Choice) bool { return c.Step == step })
	var before *Choice
	if i >= 0 {
		before = &Choice{}
		*before = e.rec.Choices[i]
	}
	switch {
	case i < 0:
		e.rec.Choices = append(e.rec.Choices, c)
	case e.rec.Choices[i] == c:
		e.mu.Unlock()
		return nil
	default:
		e.rec.Choices[i] = c
	}
	e.mu.Unlock()
	// A choice the record could not keep is not taken: the next try saves it again.
	if err := e.save(ctx); err != nil {
		e.mu.Lock()
		i := slices.IndexFunc(e.rec.Choices, func(c Choice) bool { return c.Step == step })
		switch {
		case i >= 0 && before != nil:
			e.rec.Choices[i] = *before
		case i >= 0:
			e.rec.Choices = slices.Delete(e.rec.Choices, i, i+1)
		}
		e.mu.Unlock()
		return err
	}
	return nil
}

// constraintExec is the Exec of a policy's constraints.
func (e *Engine) constraintExec(p Policy) exec {
	return exec{e: e, flavor: p.Flavor(), step: string(e.req.Kind) + "/constraints/" + p.Flavor()}
}
