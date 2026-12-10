package engine

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
)

// Resume starts the run Plan planned as a resume of Request.Resume, the unfinished run it
// continues, in place of Start. It refuses a plan whose images or config differ from those the run
// recorded, before it sends anything. It takes a new fence over every node of the cluster and keeps
// the run's ID, start, inputs, pinned choices and trail, recording the resume. It then settles what
// the run sent, so nothing is sent twice: a trial the run delivered and the node still runs is
// confirmed once the delivered gates pass, and one the node ended with the config before is
// recorded so, and the node gets its delivery again; a trial the run had started rolling back is
// rolled back, and its failure ends the resume; a node the run sent its reboot, which took it
// or answered it, is waited for and released without a second hold or reboot. A target boot that is
// blessed, or one the node fell back from, the ensure steps find themselves.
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
	ctx, taken, err := Take(ctx, e.store(), e.Nodes, TakeRequest{Cluster: old.Cluster, Executor: e.Executor, Read: e.req.All, Raise: e.req.All, Lease: e.lease(),
		TrustGeneration: e.TrustGeneration, Secrets: e.Secrets, Trust: e.Trust})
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
	rec.Choices, rec.Trail, rec.Degraded, rec.Settling = old.Choices, old.Trail, old.Degraded, old.Settling
	rec.Resumes = append(slices.Clone(old.Resumes), Resumed{At: now, Fence: rec.Fence, Executor: e.Executor})
	rec.Plans = old.Plans
	keepNodes(rec, old)
	// The stages of the resumed run's plan stay recorded until the plan hook's new answer, which
	// must start with them, replaces them; a refused one leaves them for the next resume.
	if slices.ContainsFunc(old.Plan, func(st Stage) bool { return st.Select != "" }) {
		var err error
		if rec.Plan, err = clonePlan(old.Plan); err != nil {
			return ctx, taken, err
		}
	}
	e.mu.Lock()
	e.rec, e.version = rec, taken.Version
	e.mu.Unlock()
	if err := e.save(ctx); err != nil {
		return ctx, taken, err
	}
	if err := e.planStages(ctx, old); err != nil {
		return ctx, taken, e.fail(ctx, err)
	}
	if err := e.reconcile(ctx, old); err != nil {
		return ctx, taken, e.fail(ctx, err)
	}
	return ctx, taken, nil
}

// sameInputs refuses a resume whose plan now changes a node the run did not plan, as an upgrade of
// every node does once the cluster files name another, leaves out a node the run did not finish,
// gives a node another image or config than the run recorded, or none where it recorded one, or
// rolls back to another image.
func sameInputs(old, now *Record) error {
	refuse := func(what, is, was string) error {
		return fmt.Errorf("%s %s now, and run %s recorded %s; rerun without --resume to plan afresh", what, is, old.ID, was)
	}
	if len(old.Plan) > 0 && len(now.Plan) > 0 {
		was, is := planNodes(old), planNodes(now)
		for _, name := range slices.Sorted(maps.Keys(is)) {
			if was[name] == nil {
				return fmt.Errorf("the run now changes %s, which run %s did not plan; rerun without --resume to plan afresh", name, old.ID)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(was)) {
			if is[name] == nil && !untouched(was[name]) {
				return fmt.Errorf("the run now leaves out %s, which run %s did not finish; rerun without --resume to plan afresh", name, old.ID)
			}
		}
	}
	was, is := imagesByNode(old.Inputs), imagesByNode(now.Inputs)
	for _, name := range slices.Sorted(maps.Keys(is)) {
		if w, ok := was[name]; ok && w.root != is[name].root {
			return refuse(name+" gets", is[name].name, w.name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(old.Inputs.Documents)) {
		w := old.Inputs.Documents[name]
		switch n, ok := now.Inputs.Documents[name]; {
		case ok && n != w:
			return refuse(name+" gets", "config "+n, "config "+w)
		case !ok && resumedNode(now, name) != nil:
			return refuse(name+" gets", "no config", "config "+w)
		}
	}
	if w, n := old.Inputs.RollbackTo, now.Inputs.RollbackTo; w != "" && n != w {
		return refuse("the nodes roll back to", short(n), short(w))
	}
	if w, n := old.Inputs.AllowDisruption, now.Inputs.AllowDisruption; w != n {
		return refuse("disruption is", allowed(n), allowed(w))
	}
	if !maps.EqualFunc(old.Inputs.Set, now.Inputs.Set, maps.Equal) {
		return refuse("the flags set are", setFlags(now.Inputs.Set), setFlags(old.Inputs.Set))
	}
	return nil
}

// setFlags says the --set values, in sameInputs' words.
func setFlags(set Options) string {
	var parts []string
	for _, fl := range slices.Sorted(maps.Keys(set)) {
		for _, name := range slices.Sorted(maps.Keys(set[fl])) {
			parts = append(parts, fl+"."+name+"="+set[fl][name])
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// allowed says whether a run allows disruption, in sameInputs' words.
func allowed(disruption bool) string {
	if disruption {
		return "allowed"
	}
	return "not allowed"
}

// untouched reports whether the run finished the node, or sent it nothing: a resume may leave it
// out.
func untouched(nr *NodeRecord) bool {
	switch nr.State {
	case Done, FellBack:
		return true
	case Pending:
		return nr.Step == "" && nr.Expect == nil && !nr.Held
	}
	return false
}

// nodeImage is the image a node gets: its root hash, and its name as messages give it.
type nodeImage struct{ root, name string }

// imagesByNode is the image each node of in gets, named with its short root hash unless its name
// holds it, as "k8s-metal c3e8d1a0b2f4".
func imagesByNode(in Inputs) map[string]nodeImage {
	by := map[string]nodeImage{}
	for name, img := range in.Images {
		if !strings.Contains(name, short(img.To)) {
			name += " " + short(img.To)
		}
		for _, node := range img.Nodes {
			by[node] = nodeImage{root: img.To, name: name}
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
		if nr := resumedNode(e.req.Resume, name); nr != nil && runTrial(nr) == tr.Version {
			return nil
		}
	}
	return TrialOpen(name, st)
}

// resumedNode is the record of the node in rec's plan, as planNodes picks it; nil without one.
func resumedNode(rec *Record, name string) *NodeRecord {
	return planNodes(rec)[name]
}

// planNodes are the records of the nodes of rec's plan, by name: of the last stage that started
// and takes the node, else of the first that takes it.
func planNodes(rec *Record) map[string]*NodeRecord {
	out := map[string]*NodeRecord{}
	for _, st := range rec.Plan {
		for name, nr := range st.Nodes {
			if out[name] == nil || st.State != "" {
				out[name] = nr
			}
		}
	}
	return out
}

// keepNodes has each node of rec's plan stand where old, the resumed run, left it, with the role
// rec gives it, until reconcile settles it, so a resume that fails before then leaves the next one
// what it needs: in a stage of old's plan, as that stage left it, and the stage keeps its state;
// else as planNodes picks it.
func keepNodes(rec, old *Record) {
	for i := range rec.Plan {
		st := &rec.Plan[i]
		same := i < len(old.Plan) && old.Plan[i].Stage == st.Stage
		// A stage that ran keeps its state; one its done skipped is looked at again, so the nodes
		// it moved to the rest stage go there again.
		if same && old.Plan[i].State == Succeeded && old.Plan[i].Skipped == "" {
			st.State = Succeeded
		}
		for name, nr := range st.Nodes {
			was := resumedNode(old, name)
			if same {
				was = old.Plan[i].Nodes[name]
			}
			if was != nil {
				kept := *was
				kept.Role = nr.Role
				st.Nodes[name] = &kept
			}
		}
	}
}

// runTrial is the version of the config the run delivered the node on trial: as it recorded the
// trial, or as it sent the delivery without recording its answer; "" without one.
func runTrial(nr *NodeRecord) string {
	switch {
	case nr.Trial != nil:
		return nr.Trial.Version
	case nr.Step == "ensure-delivered" && nr.Expect != nil:
		return nr.Expect.Version
	}
	return ""
}

// rebootSent reports whether the run dispatched the node's reboot, which it may have sent: with a
// boot ID before it, which tells whether the node took it, or answered, as its step says, which
// tells so for a node without one.
func rebootSent(nr *NodeRecord) bool {
	return nr.Expect != nil && (nr.Expect.NotBootID != "" || nr.Step == "ensure-booted") && nr.State != Done && nr.State != FellBack
}

// reconcile settles what old, the resumed run, left on its nodes, so the resume sends nothing
// again that the run sent: the trials it left open, and the reboots it sent.
func (e *Engine) reconcile(ctx context.Context, old *Record) error {
	nodes := planNodes(old)
	for _, name := range slices.Sorted(maps.Keys(nodes)) {
		nr := nodes[name]
		trial, reboot := runTrial(nr) != "" && nr.State != Done, rebootSent(nr) && e.nodes[name] != nil
		if !trial && !reboot {
			continue
		}
		var st *nodev1.StatusResponse
		if err := e.call(ctx, name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
			return conn.Status(ctx, &nodev1.StatusRequest{})
		})); err != nil {
			return err
		}
		var err error
		if trial {
			err = e.settleTrial(ctx, name, nr, st)
		} else {
			err = e.resumeReboot(name, nr, st)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// settleTrial settles the trial the resumed run delivered the node, as its record nr says, which
// st, the node's status, finds: one still open is confirmed once the delivered gates pass, and one
// the node ended with the config before it is recorded so, and the node gets its delivery again.
func (e *Engine) settleTrial(ctx context.Context, name string, nr *NodeRecord, st *nodev1.StatusResponse) error {
	if nr.Step == "rollback-trial" && nr.Trial != nil {
		return e.finishRollback(ctx, name, nr, st)
	}
	version := runTrial(nr)
	tr := st.GetTrial()
	open := tr != nil && tr.Version == version
	if open && nr.Trial == nil {
		e.say("%s: runs config %s on trial, which the run delivered before it was resumed", name, version)
	}
	state := Done
	switch {
	case open:
		// The trial is recorded before its confirmation, which records its step, so a resume after
		// a failed confirmation still finds it.
		deadline := tr.GetDeadline().AsTime()
		e.mu.Lock()
		if r := e.nodeRecord(name); r != nil {
			r.Trial = &TrialRecord{Version: tr.Version, Previous: tr.PreviousVersion, Deadline: deadline.UTC()}
		}
		e.mu.Unlock()
		if err := e.save(ctx); err != nil {
			return err
		}
		if err := e.ConfirmTrial(ctx, name, tr.Version, tr.PreviousVersion, deadline, !time.Now().Before(deadline)); err != nil {
			return err
		}
	case nr.Trial == nil:
		// The node did not take the delivery, or ended its trial: the delivery sees to it again.
		state = Pending
	case tr == nil && st.GetConfigVersion() == nr.Trial.Previous:
		e.say("%s: config %s was rolled back by the node before the run confirmed it", name, version)
		state = Pending
	}
	e.mu.Lock()
	if r := e.nodeRecord(name); r != nil {
		r.State, r.Step = state, ""
		if state == Pending {
			r.Trial, r.Expect = nil, nil
		}
	}
	e.mu.Unlock()
	return e.save(ctx)
}

// finishRollback finishes the rollback of the trial the resumed run had started rolling back on
// the node, as its record nr says, rather than confirm it: a trial st, the node's status, finds
// still open is rolled back to the recorded previous config, and a node that runs it already is
// recorded rolled back. The trial's failure stands, so the run ends with it.
func (e *Engine) finishRollback(ctx context.Context, name string, nr *NodeRecord, st *nodev1.StatusResponse) error {
	version, previous := nr.Trial.Version, nr.Trial.Previous
	if nr.Expect != nil && nr.Expect.Version != "" {
		previous = nr.Expect.Version
	}
	err := error(&flavor.NodeError{Node: name, Err: fmt.Errorf("config %s was not confirmed within its trial; the run was rolling it back when it stopped", version)})
	switch tr := st.GetTrial(); {
	case tr != nil && tr.Version == version:
		err = e.rollbackTrial(ctx, name, version, previous, tr.GetDeadline().AsTime(), err)
	case st.GetConfigVersion() == previous:
		e.say("%s runs config %s again: config %s was rolled back", name, previous, version)
		err = &TrialRolledBackError{Err: err}
	}
	e.markFailed(ctx, e.runNode(name), err)
	return err
}

// resumeReboot has the resume wait for the boot of the reboot the resumed run dispatched the node,
// as its record nr says, rather than reboot it again, once st, the node's status, finds that the
// node took it, by a boot ID other than the one before, or the run recorded the node's answer. A
// node the run held stays held, and is released once the boot is found healthy.
func (e *Engine) resumeReboot(name string, nr *NodeRecord, st *nodev1.StatusResponse) error {
	id := st.GetBoot().GetBootId()
	if nr.Step != "ensure-booted" && (id == "" || id == nr.Expect.NotBootID) {
		return nil
	}
	root, err := hex.DecodeString(nr.Expect.RootHash)
	if err != nil {
		return fmt.Errorf("%s: the run recorded the image of its reboot as %q: %w", name, nr.Expect.RootHash, err)
	}
	n := e.nodes[name]
	image := statusview.BootImageName(&nodev1.BootImage{RootHash: root})
	if e.req.Kind == KindReboot {
		if running := st.GetBoot().GetRunning(); bytes.Equal(running.GetRootHash(), root) {
			image = statusview.BootImageName(running)
		}
	} else {
		image, _ = e.target(n)
	}
	n.rebooted = &bootTarget{image: image, root: root, before: nr.Expect.NotBootID, same: e.req.Kind == KindReboot}
	n.held = nr.Held
	return nil
}

// clonePlan is a copy of plan that shares nothing with it.
func clonePlan(plan []Stage) ([]Stage, error) {
	data, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	var out []Stage
	return out, json.Unmarshal(data, &out)
}
