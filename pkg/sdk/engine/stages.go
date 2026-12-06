package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/orchestration"
)

// planStages asks the plan hook of each descriptor the run follows that names one how to take the
// run's nodes of its flavor to what they are given, and makes the record's plan of its answers:
// each stage takes the nodes of the flavor its select holds for, in waves of its order, and a node
// may be in several stages; the nodes no stage gives what the run gives them go through the rest
// stage, as a run without a plan takes them. A run that recovers its nodes, a rollback and a
// reboot plan nothing. It runs after the run took its fence, which a call of a staged hook needs.
// A resume of old plans afresh: it refuses a plan whose stages old's do not lead, before it saves
// anything, each node of the new plan stands where old left it, and the resume goes on with the
// first stage old did not finish.
func (e *Engine) planStages(ctx context.Context, old *Record) error {
	if e.req.Recover || e.req.Kind != KindUpgrade && e.req.Kind != KindDeliver {
		return nil
	}
	ds := e.descriptors()
	var (
		stages   []Stage
		planners []*descriptorPolicy
	)
	e.firsts = map[string]bool{}
	for name, n := range e.nodes {
		e.firsts[name] = n.first
	}
	finished := map[string]bool{}
	for _, fl := range slices.Sorted(maps.Keys(ds)) {
		p := ds[fl]
		names := e.runNodesOf(p)
		if p.d.Plan == nil || len(names) == 0 {
			continue
		}
		plan, err := e.callPlan(ctx, p)
		if err != nil {
			return err
		}
		for _, s := range plan.Stages {
			st, err := e.placeStage(p, s, names)
			if err != nil {
				return fmt.Errorf("the plan of %s: stage %s: %w", fl, s.Name, err)
			}
			if e.finishes(st) {
				for name := range st.Nodes {
					finished[name] = true
				}
			}
			stages, planners = append(stages, st), append(planners, p)
		}
	}
	if old != nil {
		was := planned(old.Plan)
		if len(was) > len(stages) || !slices.EqualFunc(was, stages[:len(was)], sameStage) {
			return fmt.Errorf("the plan changed since run %s: %s → %s; run the command again without --resume", old.ID, stageNames(was), stageNames(stages))
		}
	}
	if planners == nil {
		return nil
	}
	var rest []string
	for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
		if !finished[name] {
			rest = append(rest, name)
		}
	}
	if len(rest) > 0 {
		stages, planners = append(stages, e.restStage(rest)), append(planners, nil)
	}
	e.mu.Lock()
	e.rec.Plan = stages
	e.rec.Plans++
	if old != nil {
		keepNodes(e.rec, old)
		// A resume goes on with the first stage the resumed run did not finish.
		for e.at < len(e.rec.Plan) && e.rec.Plan[e.at].State == Succeeded {
			e.at++
		}
	}
	e.mu.Unlock()
	e.planners = planners
	return e.save(ctx)
}

// finishes reports whether the stage gives its nodes what the run gives them: an upgrade's the
// desired image, with the desired config, a delivery's the desired config.
func (e *Engine) finishes(st Stage) bool {
	if e.req.Kind == KindUpgrade {
		return st.Image == orchestration.ImageDesired
	}
	return st.Config != nil && st.Config.Desired
}

// Patches are the merge patches the stage the run is in gives the node, which a front end's
// delivery applies to the node's running documents, as IntermediateDocuments does; none when the
// stage gives it the desired config, or does not take it.
func (e *Engine) Patches(node string) []orchestration.StagePatch {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rec == nil || e.at >= len(e.rec.Plan) {
		return nil
	}
	st := e.rec.Plan[e.at]
	if st.Nodes[node] == nil || st.Config == nil {
		return nil
	}
	return st.Config.Patches
}

// configStage reports whether the stage the run is in gives its nodes config alone, on the image
// they run.
func (e *Engine) configStage() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.at < len(e.rec.Plan) && e.rec.Plan[e.at].Image == orchestration.ImageRunning
}

// runNodesOf are the run's nodes that p orchestrates, by name.
func (e *Engine) runNodesOf(p *descriptorPolicy) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
		if e.nodes[name].policy == Policy(p) {
			names = append(names, name)
		}
	}
	return names
}

// planned are the stages of a plan hook's answer in plan: none for a run without one.
func planned(plan []Stage) []Stage {
	return slices.DeleteFunc(slices.Clone(plan), func(st Stage) bool { return st.Select == "" })
}

// sameStage reports whether two stages are the same stage of a plan: of one name, selecting,
// requiring and giving the same.
func sameStage(a, b Stage) bool {
	type def struct {
		Stage, Select, Requires, Done, Image string
		Versions                             map[string]any
		Config                               *orchestration.StageConfig
		Order                                []orchestration.Wave
	}
	return sameJSON(def{a.Stage, a.Select, a.Requires, a.Done, a.Image, a.Versions, a.Config, a.Order}, def{b.Stage, b.Select, b.Requires, b.Done, b.Image, b.Versions, b.Config, b.Order})
}

// stageNames are the stages' names, as "control-plane, addons", or "none".
func stageNames(stages []Stage) string {
	var names []string
	for _, st := range stages {
		names = append(names, st.Stage)
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// callPlan calls p's plan hook on the node planNode picks and decodes its answer. A RETRY is
// asked again after its delay, until the run's timeout; a DENIED refuses the run with the hook's
// reason and message.
func (e *Engine) callPlan(ctx context.Context, p *descriptorPolicy) (*orchestration.Plan, error) {
	node, staged, err := e.planNode(ctx, p)
	if err != nil {
		return nil, err
	}
	where := "running image"
	if staged {
		where = "image staged"
	}
	hookName := p.d.Plan.Hook
	e.say("plan: %s/%s on %s (%s), descriptor %s", p.flavor, hookName, node, where, shortDigest(p.c.Bundle.Digest))
	args, err := toStruct(e.planArgs(p))
	if err != nil {
		return nil, fmt.Errorf("the arguments of %s/%s: %w", p.flavor, hookName, err)
	}
	e.mu.Lock()
	attempt := uint32(e.rec.Plans) + 1
	e.mu.Unlock()
	deadline := time.Now().Add(e.timeout())
	for {
		req := &hookv1.RunRequest{
			Hook: hookName, Cluster: e.Nodes.Cluster().Name(), Run: e.runID(), Step: string(e.req.Kind) + "/plan/" + p.flavor,
			Args: args, Attempt: attempt, Staged: staged,
		}
		var resp *hookv1.RunResponse
		if err := e.call(ctx, node, func(conn *client.Conn) error {
			var err error
			resp, err = hookv1connect.NewHookServiceClient(conn.RPC()).Run(ctx, req)
			return err
		}); err != nil {
			return nil, fmt.Errorf("the plan hook %s/%s: %w", p.flavor, hookName, err)
		}
		switch resp.Result {
		case hookv1.RunResponse_RESULT_OK:
			data, err := resp.GetFacts().MarshalJSON()
			if err != nil {
				return nil, err
			}
			plan, err := orchestration.DecodePlan(data)
			if err != nil {
				return nil, fmt.Errorf("the plan %s/%s answered on %s: %w", p.flavor, hookName, node, err)
			}
			return plan, nil
		case hookv1.RunResponse_RESULT_DENIED:
			refused := fmt.Sprintf("plan refused by %s/%s on %s (%s): %s", p.flavor, hookName, node, reasonOf(resp), resp.Message)
			if !staged {
				refused += "; nothing was changed"
			}
			return nil, errors.New(refused)
		case hookv1.RunResponse_RESULT_RETRY:
			wait := resp.GetRetryAfter().AsDuration()
			if time.Now().Add(wait).After(deadline) {
				return nil, fmt.Errorf("the plan hook %s/%s on %s answered RETRY until the run's timeout: %s", p.flavor, hookName, node, resp.Message)
			}
			select {
			case <-ctx.Done():
				return nil, context.Cause(ctx)
			case <-time.After(wait):
			}
			attempt++
		default:
			return nil, fmt.Errorf("the plan hook %s/%s on %s answered %s", p.flavor, hookName, node, resp.Result)
		}
	}
}

// toStruct is a JSON-like value as a Struct.
func toStruct(v map[string]any) (*structpb.Struct, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	s := &structpb.Struct{}
	return s, s.UnmarshalJSON(data)
}

// planNode is the node whose image plans p's stages, and whether it plans from the image staged
// there: for an upgrade, the first coordinator of the flavor that runs the bundle the run follows,
// from its running image, or else the first coordinator the run takes, else its first node, once
// the engine staged its image there; for a delivery, the first coordinator, else the first node,
// of the flavor, from its running image.
func (e *Engine) planNode(ctx context.Context, p *descriptorPolicy) (string, bool, error) {
	var coordinators []string
	for _, name := range p.clusterNodes() {
		role, err := p.role(name)
		if err != nil {
			return "", false, err
		}
		if role.Coordinator {
			coordinators = append(coordinators, name)
		}
	}
	if e.req.Kind == KindDeliver {
		if len(coordinators) > 0 {
			return coordinators[0], false, nil
		}
		return p.clusterNodes()[0], false, nil
	}
	for _, name := range coordinators {
		if o, _ := e.seenAs(name); o.Bundle != nil && o.Bundle.Digest == p.c.Bundle.Digest {
			return name, false, nil
		}
	}
	run := e.runNodesOf(p)
	name := run[0]
	if i := slices.IndexFunc(run, func(name string) bool { return slices.Contains(coordinators, name) }); i >= 0 {
		name = run[i]
	}
	n := e.nodes[name]
	o, err := e.Observe(ctx, name, true)
	if err != nil {
		return "", false, err
	}
	if bytes.Equal(o.Status.GetBoot().GetRunning().GetRootHash(), n.image.Header().GetRootHash()) {
		return name, false, nil
	}
	if _, err := e.stage(ctx, n, o.Status); err != nil {
		return "", false, err
	}
	return name, true, nil
}

// planArgs are the plan hook's arguments: every node of the flavor the run read, with the config
// and image facts it runs and is given, and its facts hook's answer, and the run's flags of the
// descriptor. The desired documents are the cluster's; the running ones are given only when the
// descriptor reads them, as reading them takes the admin role, and otherwise the running config is
// its version alone.
func (e *Engine) planArgs(p *descriptorPolicy) map[string]any {
	nodes := map[string]any{}
	for _, name := range p.clusterNodes() {
		nv := p.nodeVars(name)
		nodes[name] = map[string]any{
			"running": map[string]any{"config": nv["config"], "image": nv["image"]},
			"desired": nv["desired"],
			"status":  nv["status"].(map[string]any)[p.flavor],
		}
	}
	return map[string]any{"nodes": nodes, "flags": p.flags}
}

// placeStage is the record's stage of s, a stage p's plan hook answered: its expressions compiled,
// and its nodes those of names its select holds for, in waves of its order. An upgrade's stage
// gives the desired image with the desired config, or config alone on the running image: the
// desired config or merge patches on the running documents, which only the admin role delivers.
// A delivery's stage gives config alone.
func (e *Engine) placeStage(p *descriptorPolicy, s orchestration.Stage, names []string) (Stage, error) {
	patches := s.Config != nil && !s.Config.Desired
	switch {
	case s.Image == orchestration.ImageDesired && e.req.Kind == KindDeliver:
		return Stage{}, errors.New("it changes the image, which a delivery does not; chalkctl upgrade installs images")
	case s.Image == orchestration.ImageDesired && patches:
		return Stage{}, errors.New("it gives merge patches with the desired image, which the engine does not deliver; give the image with the desired config")
	case s.Image == orchestration.ImageRunning && s.Config == nil:
		return Stage{}, errors.New("it keeps the image the nodes run and gives no config, so it changes nothing")
	case s.Image == orchestration.ImageRunning && e.req.Kind == KindUpgrade && e.Withheld():
		return Stage{}, errors.New("it delivers config alone, which the run withholds: below the admin role a node takes no config")
	}
	for _, x := range []struct {
		what, expr string
		place      orchestration.Place
	}{{"select", s.Select, orchestration.PlaceStage}, {"requires", s.Requires, orchestration.PlaceStageRule}, {"done", s.Done, orchestration.PlaceStageRule}} {
		if x.expr == "" {
			continue
		}
		if err := p.c.CheckBool(x.place, x.expr); err != nil {
			return Stage{}, fmt.Errorf("%s: %w", x.what, err)
		}
	}
	for i, w := range s.Order {
		for _, x := range []struct{ what, expr string }{{"select", w.Select}, {"when", w.When}} {
			if x.expr == "" {
				continue
			}
			if err := p.c.CheckBool(orchestration.PlaceOrder, x.expr); err != nil {
				return Stage{}, fmt.Errorf("order[%d].%s: %w", i, x.what, err)
			}
		}
	}
	cluster, err := p.clusterVars()
	if err != nil {
		return Stage{}, err
	}
	stage := stageVars(s.Name, s.Versions)
	var picked []string
	for _, name := range names {
		role, err := p.roleMap(name)
		if err != nil {
			return Stage{}, err
		}
		sel, err := p.c.Bool(orchestration.PlaceStage, s.Select, map[string]any{"node": p.nodeVars(name), "role": role, "cluster": cluster, "stage": stage, "flags": p.flags})
		if err != nil {
			return Stage{}, fmt.Errorf("%s: select: %w", name, err)
		}
		if sel {
			picked = append(picked, name)
		}
	}
	order := s.Order
	if len(order) == 0 {
		order = p.d.Order
	}
	waves, first, err := p.wavesOf(order, picked)
	if err != nil {
		return Stage{}, err
	}
	// A node the stage's order takes in none of its entries is no first node in the stage,
	// whatever the descriptor's order made it; beginStage makes it so.
	if first == nil {
		first = map[string]bool{}
	}
	st := e.stageOf(s.Name, s.Image, waves, picked)
	st.Select, st.Requires, st.Done, st.Versions, st.Config, st.Image, st.Order = s.Select, s.Requires, s.Done, s.Versions, s.Config, s.Image, s.Order
	st.first = first
	return st, nil
}

// stageVars is a stage as its expressions read it: its name and versions.
func stageVars(name string, versions map[string]any) map[string]any {
	if versions == nil {
		versions = map[string]any{}
	}
	return map[string]any{"name": name, "versions": versions}
}

// stageOf is a stage called name, of the waves, whose nodes are names, giving them the image, as a
// stage of a plan names it, or what the run's kind gives with none: a reboot's delivery when it
// gives an upgrade's image, else a live one. A delivery that stops at its first delivery takes its
// nodes one at a time.
func (e *Engine) stageOf(name, image string, waves [][]string, names []string) Stage {
	if e.req.Kind == KindDeliver && e.req.Until == UntilDeliver {
		var one [][]string
		for _, w := range waves {
			for _, n := range w {
				one = append(one, []string{n})
			}
		}
		waves = one
	}
	delivery := DeliveryReboot
	if e.req.Kind == KindDeliver || image == orchestration.ImageRunning {
		delivery = DeliveryLive
	}
	st := Stage{Stage: name, Delivery: delivery, Waves: waves, Nodes: map[string]*NodeRecord{}}
	if waves == nil {
		st.Waves = [][]string{}
	}
	for _, n := range names {
		st.Nodes[n] = e.newNodeRecord(e.nodes[n])
	}
	return st
}

// restStage is the stage after a plan's stages, of the names, in the waves a run without a plan
// takes them in.
func (e *Engine) restStage(names []string) Stage {
	var waves [][]string
	for _, w := range e.waves() {
		w = slices.DeleteFunc(slices.Clone(w), func(n string) bool { return !slices.Contains(names, n) })
		if len(w) > 0 {
			waves = append(waves, w)
		}
	}
	return e.stageOf(orchestration.RestStage, "", waves, names)
}

// beginStage starts the stage of the plan step runs, and reports whether it skipped it. A stage of
// a plan is skipped when its done holds, and its nodes go to the rest stage, whose steps leave a
// node that needs nothing as it is. Otherwise its requires must hold. A stage after the run's first
// wave reads the cluster afresh first.
func (e *Engine) beginStage(ctx context.Context) (bool, error) {
	st := &e.rec.Plan[e.at]
	var p *descriptorPolicy
	if e.at < len(e.planners) {
		p = e.planners[e.at]
	}
	if p == nil && st.Stage != orchestration.RestStage {
		return false, nil
	}
	if p == nil {
		if e.ran > 0 {
			e.refresh(ctx)
		}
	} else if err := e.readStage(ctx, p, st); err != nil {
		return false, err
	}
	number := e.at + 1
	skip := func(why string) (bool, error) {
		e.mu.Lock()
		// toRest may have moved the plan.
		st = &e.rec.Plan[e.at]
		st.State, st.Skipped = Succeeded, why
		e.mu.Unlock()
		e.say("stage %d  %s  skipped: %s", number, st.Stage, why)
		return true, e.save(ctx)
	}
	var names []string
	for _, w := range st.Waves {
		names = append(names, w...)
	}
	// A stage of a plan that takes none of the run's nodes gives nothing, so it requires nothing.
	if p != nil && len(names) == 0 {
		return skip("it takes none of the run's nodes")
	}
	if p != nil {
		cluster, err := p.clusterVars()
		if err != nil {
			return false, err
		}
		vars := map[string]any{"cluster": cluster, "stage": stageVars(st.Stage, st.Versions), "flags": p.flags}
		if st.Done != "" {
			done, err := p.c.Bool(orchestration.PlaceStageRule, st.Done, vars)
			if err != nil {
				return false, fmt.Errorf("stage %s: done: %w", st.Stage, err)
			}
			if done {
				e.toRest(names)
				return skip("done")
			}
		}
		if err := p.stageConstraints(st); err != nil {
			return false, err
		}
		if st.Requires != "" {
			holds, err := p.c.Bool(orchestration.PlaceStageRule, st.Requires, vars)
			if err != nil {
				return false, fmt.Errorf("stage %s: requires: %w", st.Stage, err)
			}
			if !holds {
				err := fmt.Errorf("stage %s requires %s, which does not hold", st.Stage, st.Requires)
				if len(st.Versions) > 0 {
					data, _ := json.Marshal(st.Versions)
					err = fmt.Errorf("%w: stage.versions are %s", err, data)
				}
				return false, err
			}
		}
	}
	e.mu.Lock()
	st.State = Running
	for name, nr := range st.Nodes {
		nr.Delivery = e.nodeDelivery(st, name)
		// The nodes go first as the stage's order makes them, a stage of the run's kind's as the
		// plan's waves made them.
		if n := e.nodes[name]; n != nil {
			n.first = e.firsts[name]
			if st.first != nil {
				n.first = st.first[name]
			}
		}
	}
	e.mu.Unlock()
	e.say("stage %d  %s  %s  %s", number, st.Stage, st.Delivery, wavesLine(st.Waves))
	return false, e.save(ctx)
}

// wavesLine says a stage's waves, as "cp1 → cp2 → w1 w2".
func wavesLine(waves [][]string) string {
	var parts []string
	for _, w := range waves {
		parts = append(parts, strings.Join(w, " "))
	}
	return strings.Join(parts, " → ")
}

// endStage records the stage of the plan step ran done, and makes the next one the stage step
// runs.
func (e *Engine) endStage(ctx context.Context) error {
	e.mu.Lock()
	e.rec.Plan[e.at].State = Succeeded
	e.at, e.wave = e.at+1, 0
	e.mu.Unlock()
	return e.save(ctx)
}

// nodeDelivery is the delivery class of the node in the stage: a reboot when the stage boots it into
// another image than it runs, else a live delivery of its config. The lock is held.
func (e *Engine) nodeDelivery(st *Stage, name string) string {
	n := e.nodes[name]
	if st.Delivery == DeliveryLive || n == nil || n.image == nil {
		return DeliveryLive
	}
	if o, ok := e.seenAs(name); ok && bytes.Equal(o.Status.GetBoot().GetRunning().GetRootHash(), n.image.Header().GetRootHash()) {
		return DeliveryLive
	}
	return DeliveryReboot
}

// toRest moves the names from the stage step runs, which done skips, to the rest stage, which it
// adds when the plan has none, when the stage gives them what the run gives them and no later
// stage of the plan does.
func (e *Engine) toRest(names []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.finishes(e.rec.Plan[e.at]) {
		return
	}
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		for _, st := range e.rec.Plan[e.at+1:] {
			if st.Stage != orchestration.RestStage && st.Nodes[name] != nil && e.finishes(st) {
				return true
			}
		}
		return false
	})
	if len(names) == 0 {
		return
	}
	last := len(e.rec.Plan) - 1
	rest := names
	if e.rec.Plan[last].Stage == orchestration.RestStage && last > e.at {
		for _, w := range e.rec.Plan[last].Waves {
			for _, name := range w {
				if !slices.Contains(rest, name) {
					rest = append(rest, name)
				}
			}
		}
		e.rec.Plan = e.rec.Plan[:last]
		e.planners = e.planners[:last]
	}
	// A node keeps its record, as a resumed run left it, held or rebooting.
	kept := map[string]*NodeRecord{}
	for _, st := range e.rec.Plan[e.at:] {
		for name, nr := range st.Nodes {
			if slices.Contains(rest, name) && kept[name] == nil {
				kept[name] = nr
			}
		}
	}
	skipped := &e.rec.Plan[e.at]
	for _, name := range names {
		delete(skipped.Nodes, name)
	}
	skipped.Waves = [][]string{}
	st := e.restStage(rest)
	maps.Copy(st.Nodes, kept)
	e.rec.Plan = append(e.rec.Plan, st)
	e.planners = append(e.planners, nil)
}

// readStage reads the cluster again as the stage starts, for its done, requires and the
// descriptor's constraints: a node of p's flavor the run read before and cannot read now fails
// the stage, rather than have a rule read what the node reported before. A stage without rules
// reads it as each wave does.
func (e *Engine) readStage(ctx context.Context, p *descriptorPolicy, st *Stage) error {
	if st.Done == "" && st.Requires == "" && len(p.d.Constraints) == 0 {
		if e.ran > 0 {
			e.refresh(ctx)
		}
		return nil
	}
	for _, name := range e.clusterNames() {
		o, seen := e.seenAs(name)
		if seen && o.Info.GetFlavor() != p.flavor {
			continue
		}
		if _, err := e.Observe(ctx, name, true); err != nil && seen {
			return fmt.Errorf("stage %s: %w", st.Stage, err)
		}
	}
	return nil
}

// stageConstraints refuses the stage when a constraint of the descriptor does not hold over the
// cluster as the stage leaves it: each node of the stage with the image and config the stage gives
// it, and each other node as it runs.
func (p *descriptorPolicy) stageConstraints(st *Stage) error {
	if len(p.d.Constraints) == 0 {
		return nil
	}
	cluster, err := p.clusterVars()
	if err != nil {
		return err
	}
	for _, v := range cluster["nodes"].([]any) {
		n := v.(map[string]any)
		name := n["name"].(string)
		running := map[string]any{"image": n["image"], "config": n["config"]}
		var change map[string]any
		if st.Nodes[name] == nil {
			change, err = p.unchanged(name)
		} else {
			desired := n["desired"].(map[string]any)
			after := maps.Clone(running)
			image := st.Image == orchestration.ImageDesired && p.changesImage(name)
			if image {
				after["image"] = desired["image"]
			}
			switch {
			case st.Config != nil && !st.Config.Desired:
				after["config"] = patchedVars(n["config"].(map[string]any), st.Config.Patches)
			case st.Image == orchestration.ImageRunning && st.Config != nil, st.Image == orchestration.ImageDesired && p.delivers(name):
				after["config"] = desired["config"]
			}
			change, err = p.changeOver(name, p.nodeVars(name), after, image, changedDocuments(n["config"], after["config"]))
			running = after
		}
		if err != nil {
			return err
		}
		running["change"] = change
		n["after"] = running
	}
	vars := map[string]any{"cluster": cluster, "change": p.noChange(), "flags": p.flags}
	for _, r := range p.d.Constraints {
		if err := p.rule(orchestration.PlaceConstraint, "constraint", r, vars); err != nil {
			return fmt.Errorf("stage %s: %w", st.Stage, err)
		}
	}
	return nil
}

// patchedVars is a node's config as a descriptor reads it with the patches merged into its
// documents, and no version.
func patchedVars(cfg map[string]any, patches []orchestration.StagePatch) map[string]any {
	var docs []any
	for _, d := range cfg["documents"].([]any) {
		doc := d.(map[string]any)
		for _, p := range patches {
			if doc["kind"] == p.Kind && doc["name"] == p.Name {
				doc = mergePatch(doc, p.Patch)
			}
		}
		docs = append(docs, doc)
	}
	if docs == nil {
		docs = []any{}
	}
	return map[string]any{"version": "", "documents": docs}
}

// stageVersion reads, before a stage of a plan delivers config to the node, the version of the
// config the stage gives it, as the front end makes it, and the one it runs.
func (e *Engine) stageVersion(ctx context.Context, n *node) error {
	return e.call(ctx, n.name, func(conn *client.Conn) error {
		version, err := e.FrontEnd.Version(ctx, conn, n.name)
		if err != nil {
			return err
		}
		st, err := conn.Status(ctx, &nodev1.StatusRequest{})
		if err != nil {
			return err
		}
		n.version, n.runs, n.status = version, st.GetConfigVersion(), st
		return nil
	})
}
