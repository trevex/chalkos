package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Resume starts the run Plan planned as a resume of Request.Resume, the unfinished run it
// continues, in place of Start. It refuses a plan whose images or config differ from those the run
// recorded, before it sends anything. It takes a new fence over every node of the cluster and keeps
// the run's ID, start, inputs, pinned choices and trail, recording the resume. It then settles the
// trials the run left open: a trial still open is confirmed once the delivered gates pass, and one
// the node ended with the config before it is recorded so, and the node gets its delivery again. A
// target boot that is blessed, or one the node fell back from, the ensure steps find themselves.
func (e *Engine) Resume(ctx context.Context, planned *Record) (context.Context, Taken, error) {
	old := e.req.Resume
	if old == nil {
		return ctx, Taken{}, errors.New("the request names no run to resume")
	}
	e.decidedInputs(planned)
	if err := sameInputs(old, planned); err != nil {
		return ctx, Taken{}, err
	}
	if err := e.allowed(ctx); err != nil {
		return ctx, Taken{}, err
	}
	ctx, taken, err := Take(ctx, e.store(), e.Nodes, TakeRequest{Cluster: old.Cluster, Executor: e.Executor, Read: e.req.All, Raise: e.req.All, Lease: e.lease()})
	if err != nil {
		return ctx, taken, err
	}
	now := time.Now().UTC()
	rec := planned
	rec.ID, rec.Cluster, rec.Started, rec.Updated = old.ID, taken.Record.Cluster, old.Started, now
	rec.Fence, rec.State = taken.Record.Fence, Running
	timeout := rec.Inputs.Timeout
	rec.Inputs = old.Inputs
	rec.Inputs.Timeout = timeout
	rec.Choices, rec.Trail = old.Choices, old.Trail
	rec.Resumes = append(slices.Clone(old.Resumes), Resumed{At: now, Fence: rec.Fence, Executor: e.Executor})
	e.mu.Lock()
	e.rec, e.version = rec, taken.Version
	e.mu.Unlock()
	if err := e.save(ctx); err != nil {
		return ctx, taken, err
	}
	if err := e.reconcile(ctx, old); err != nil {
		return ctx, taken, e.fail(ctx, err)
	}
	return ctx, taken, nil
}

// sameInputs refuses a resume whose plan now changes a node the run did not plan, as an upgrade
// of every node does once the inventory names another, gives a node another image or config than
// the run recorded, or rolls back to another image.
func sameInputs(old, now *Record) error {
	refuse := func(what, is, was string) error {
		return fmt.Errorf("%s %s now, and run %s recorded %s; rerun without --resume to plan afresh", what, is, old.ID, was)
	}
	if len(old.Plan) > 0 && len(now.Plan) > 0 {
		for _, name := range slices.Sorted(maps.Keys(now.Plan[0].Nodes)) {
			if old.Plan[0].Nodes[name] == nil {
				return fmt.Errorf("the run now changes %s, which run %s did not plan; rerun without --resume to plan afresh", name, old.ID)
			}
		}
	}
	was, is := imagesByNode(old.Inputs), imagesByNode(now.Inputs)
	for _, name := range slices.Sorted(maps.Keys(is)) {
		if w, ok := was[name]; ok && w != is[name] {
			return refuse(name+" gets", is[name], w)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(now.Inputs.Documents)) {
		if w, ok := old.Inputs.Documents[name]; ok && w != now.Inputs.Documents[name] {
			return refuse(name+" gets", "config "+now.Inputs.Documents[name], "config "+w)
		}
	}
	if w, n := old.Inputs.RollbackTo, now.Inputs.RollbackTo; w != "" && n != w {
		return refuse("the nodes roll back to", short(n), short(w))
	}
	return nil
}

// imagesByNode names the image each node of in gets, as "k8s-metal c3e8d1a0b2f4".
func imagesByNode(in Inputs) map[string]string {
	by := map[string]string{}
	for name, img := range in.Images {
		for _, node := range img.Nodes {
			by[node] = name + " " + short(img.To)
		}
	}
	return by
}

// short is a root hash in hex, cut to the 12 digits messages name it by.
func short(root string) string { return root[:min(len(root), 12)] }

// trialOpen is TrialOpen, but leaves alone, in a resume, the trial the resumed run left open on
// the node, which Resume settles.
func (e *Engine) trialOpen(name string, st *nodev1.StatusResponse) error {
	if tr, _ := TrialHold(st); tr != nil && e.req.Resume != nil {
		if nr := resumedNode(e.req.Resume, name); nr != nil && nr.Trial != nil && nr.Trial.Version == tr.Version {
			return nil
		}
	}
	return TrialOpen(name, st)
}

// resumedNode is the record of the node in rec's plan; nil without one.
func resumedNode(rec *Record, name string) *NodeRecord {
	if len(rec.Plan) == 0 {
		return nil
	}
	return rec.Plan[0].Nodes[name]
}

// reconcile settles the trials old, the resumed run, left on its nodes.
func (e *Engine) reconcile(ctx context.Context, old *Record) error {
	if len(old.Plan) == 0 {
		return nil
	}
	nodes := old.Plan[0].Nodes
	for _, name := range slices.Sorted(maps.Keys(nodes)) {
		nr := nodes[name]
		if nr.Trial == nil || nr.State == Done {
			continue
		}
		var st *nodev1.StatusResponse
		if err := e.call(ctx, name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
			return conn.Status(ctx, &nodev1.StatusRequest{})
		})); err != nil {
			return err
		}
		state := Done
		switch tr := st.GetTrial(); {
		case tr != nil && tr.Version == nr.Trial.Version:
			deadline := tr.GetDeadline().AsTime()
			if err := e.ConfirmTrial(ctx, name, tr.Version, tr.PreviousVersion, deadline, !time.Now().Before(deadline)); err != nil {
				return err
			}
		case tr == nil && st.GetConfigVersion() == nr.Trial.Previous:
			e.say("%s: config %s was rolled back by the node before the run confirmed it", name, nr.Trial.Version)
			state = Pending
		}
		e.mu.Lock()
		if r := e.nodeRecord(name); r != nil {
			r.State, r.Step, r.Trial = state, "", nil
			if state == Done {
				r.Trial = nr.Trial
			}
		}
		e.mu.Unlock()
		if err := e.save(ctx); err != nil {
			return err
		}
	}
	return nil
}
