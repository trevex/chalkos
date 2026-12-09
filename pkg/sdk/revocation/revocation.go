// Package revocation changes a cluster's revocation lists, as chalkctl node revoke, unrevoke,
// prune-revoked and remove do and the controller's Operations do: it takes a token of the cluster,
// runs its pending revocations, writes the lists into the store, has the cluster's flavor take the
// revocation, and pushes the new trust to every node. Each step is a call of its own, so an
// executor can record what it is about to write before it writes it.
package revocation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
)

// ErrUnchanged is what a change passed to Lists returns to write nothing.
var ErrUnchanged = errors.New("the lists are unchanged")

// Change is a change of one cluster's lists.
type Change struct {
	// Secrets are the cluster's secrets as the change leaves them.
	Secrets *clustersecrets.Secrets
	// Update reads the store again, has change change the secrets it holds then, writes them
	// unless change returned ErrUnchanged, and returns them as written, or as read. It retries
	// another writer's conflict.
	Update func(ctx context.Context, change func(*clustersecrets.Secrets) error) (clustersecrets.Secrets, error)
	// Setup reaches the cluster's nodes and gives its documents and the bundle of its images; its
	// Secrets must be Secrets, so its pending revocations and trust bundles follow the change. Nil
	// without cluster documents, as chalkctl with a secrets file alone: the change then takes no
	// token, runs no flavor part and pushes nothing.
	Setup *runsetup.Setup
	// Store is the cluster's run store, which the token goes into; Lease, when set, the executor's
	// hold of the cluster, which Take checks before it raises the nodes.
	Store engine.Store
	Lease engine.Lease

	ctx   context.Context
	fence client.Fence
}

// Fence takes a token of the cluster over every node that answers and raises them to it, refusing
// a store older than the nodes' trust before anything changes, and gives each node the trust it
// lacks.
func (c *Change) Fence(ctx context.Context) error {
	if c.Setup == nil {
		return nil
	}
	st := c.Setup
	names := st.Cluster.NodeNames()
	req := st.TakeRequest(names, names)
	req.Lease, req.Trust = c.Lease, st.CatchUpTrust()
	cctx, taken, err := engine.Take(ctx, c.Store, st.Nodes, req)
	if err != nil {
		return fmt.Errorf("cluster %s: %w", st.Cluster.Name(), err)
	}
	st.Report(taken, c.Secrets.TrustGeneration)
	c.ctx, c.fence = cctx, taken.Fence
	return nil
}

// Context is ctx carrying the token Fence took; ctx as it is before.
func (c *Change) Context(ctx context.Context) context.Context {
	if c.ctx == nil {
		return ctx
	}
	return client.WithFence(ctx, c.fence)
}

// Token is the token Fence took.
func (c *Change) Token() (client.Fence, bool) { return c.fence, c.ctx != nil }

// RunPending runs the cluster's pending revocations under its token and drops those that succeed
// from the store.
func (c *Change) RunPending(ctx context.Context) {
	if c.Setup == nil {
		return
	}
	c.Setup.ClearPending = func(_ context.Context, names []string) error {
		_, err := c.update(context.WithoutCancel(ctx), func(s *clustersecrets.Secrets) error {
			changed := false
			for _, n := range names {
				changed = s.ClearPending(n) || changed
			}
			if !changed {
				return ErrUnchanged
			}
			return nil
		})
		if errors.Is(err, ErrUnchanged) {
			return nil
		}
		return err
	}
	c.Setup.RunPending(c.Context(ctx))
}

// Lists writes change into the store as it is then, and returns the trust generation before it.
// ErrUnchanged from change comes back, and nothing is written.
func (c *Change) Lists(ctx context.Context, change func(*clustersecrets.Secrets) error) (from uint64, err error) {
	from = c.Secrets.TrustGeneration
	_, err = c.update(ctx, func(s *clustersecrets.Secrets) error {
		from = s.TrustGeneration
		return change(s)
	})
	return from, err
}

// update writes change through Update and keeps what it wrote, or read, as the secrets the change
// leaves.
func (c *Change) update(ctx context.Context, change func(*clustersecrets.Secrets) error) (clustersecrets.Secrets, error) {
	s, err := c.Update(ctx, change)
	if err == nil || errors.Is(err, ErrUnchanged) {
		*c.Secrets = s
	}
	return s, err
}

// Listed reports whether the cluster's documents declare name as a node.
func (c *Change) Listed(name string) bool {
	return c.Setup != nil && !c.Setup.Cluster.Partial() && c.Setup.Cluster.Fleet().Pool(name) != nil
}

// Entry has the cluster's flavor take the revocation of name, retired or with its cutoff: the
// revoke phase of the descriptor of its images, under the token. One that fails is recorded
// pending in the store, which the cluster's next command runs again, and Entry reports it pending
// with a warning. A name the documents do not list takes nothing.
func (c *Change) Entry(ctx context.Context, name string, retired bool) (pending bool, err error) {
	if !c.Listed(name) {
		return false, nil
	}
	st := c.Setup
	err = st.RevokeEntry(c.Context(ctx), *c.Secrets, name, retired)
	if err == nil {
		return false, nil
	}
	if warn := st.Output.Warn; warn != nil {
		warn("cluster %s (%s): %v; the revocation is pending, and the cluster's next command runs it again", st.Cluster.Name(), st.Cluster.Fleet().Spec.Flavor, err)
	}
	_, err = c.update(context.WithoutCancel(ctx), func(s *clustersecrets.Secrets) error {
		s.RecordPending([]clustersecrets.PendingRevocation{{Name: name, Retired: retired}}, time.Now())
		return nil
	})
	return true, err
}

// RemovePhase runs the remove phase of the descriptor of the cluster's images about the node
// name, under the token, as the run of the ID run: chalkd keeps each action's result by run and
// step, so the same run again repeats no action that answered. A cluster whose images declare no
// remove actions does nothing.
func (c *Change) RemovePhase(ctx context.Context, name, run string) error {
	if c.Setup == nil {
		return nil
	}
	b, err := c.Setup.Cluster.Bundle()
	if err != nil {
		return err
	}
	if b == nil || b.Descriptor == nil || len(b.Descriptor.Phases["remove"].Actions) == 0 {
		return nil
	}
	return c.Setup.RunActions(c.Context(ctx), b, "remove", run, orchestration.PlaceStep, name, nil)
}

// Push gives every node of the cluster its trust bundle, under the token, once the trust
// generation moved on from from. A push that fails, and a node that refuses the bundle, fail it
// once every node was asked.
func (c *Change) Push(ctx context.Context, from uint64) (runsetup.PushReport, error) {
	if c.Setup == nil || c.Secrets.TrustGeneration == from {
		return runsetup.PushReport{}, nil
	}
	st := c.Setup
	rep, err := runsetup.PushTrust(c.Context(ctx), st.Nodes, *c.Secrets, st.Cluster.NodeNames())
	if err != nil {
		return rep, fmt.Errorf("cluster %s: %w", st.Cluster.Name(), err)
	}
	slices.Sort(rep.Pushed)
	return rep, rep.Refused()
}
