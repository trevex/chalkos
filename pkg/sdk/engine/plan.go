package engine

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/anypb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/statusview"
)

// Plan reads the nodes the request names and plans the run: their roles, the coordinators, the
// waves and, for a rollback, the image the nodes vote for. It changes nothing; Start saves the
// record it returns. An upgrade's images are checked against the constraints, unless it recovers
// its nodes.
func (e *Engine) Plan(ctx context.Context, req Request) (*Record, error) {
	if err := e.check(req); err != nil {
		return nil, err
	}
	if req.Until == "" {
		req.Until = UntilReboot
		if req.Kind == KindDeliver {
			req.Until = UntilConfirm
		}
	}
	e.req, e.nodes, e.ordered, e.coordinators, e.descriptorWaves = req, map[string]*node{}, map[string]bool{}, nil, nil
	// A resume withholds config where the run withheld it, whatever the credentials now allow.
	if req.Resume != nil && req.Resume.Inputs.ConfigWithheld {
		e.Withhold("config not delivered: run %s withheld it; each node gives the image its pending config, else carries its own over", req.Resume.ID)
	}
	e.buildPolicies()
	var err error
	switch req.Kind {
	case KindUpgrade:
		if err = e.planUpgrade(ctx); err == nil {
			err = e.checkImages(ctx)
		}
	case KindRollback:
		err = e.planRollback(ctx)
	case KindReboot:
		err = e.planReboot(ctx)
	case KindDeliver:
		err = e.planDeliver(ctx)
	default:
		err = fmt.Errorf("no run of the kind %q", req.Kind)
	}
	if err == nil {
		err = e.planWaves()
	}
	if err == nil {
		err = e.preflight(ctx)
	}
	if err != nil {
		return nil, err
	}
	return e.record(), nil
}

// untils are the Untils a run of each kind stops at; the zero Until is its default.
var untils = map[Kind][]Until{
	KindUpgrade:  {UntilStage, UntilActivate, UntilReboot},
	KindRollback: {UntilActivate, UntilReboot},
	KindReboot:   {UntilReboot},
	KindDeliver:  {UntilDeliver, UntilConfirm},
}

// check refuses a request the engine cannot run as it is set up.
func (e *Engine) check(req Request) error {
	if allowed, ok := untils[req.Kind]; ok && req.Until != "" && !slices.Contains(allowed, req.Until) {
		var names []string
		for _, u := range allowed {
			names = append(names, string(u))
		}
		return fmt.Errorf("a run of the kind %s stops at %s, not at %s", req.Kind, strings.Join(names, " or "), req.Until)
	}
	switch req.Kind {
	case KindUpgrade:
		for _, name := range req.Nodes {
			if req.Images[name] == nil {
				return fmt.Errorf("an upgrade needs an image for %s", name)
			}
		}
		// The record keeps the images by name.
		named := map[string]string{}
		for _, node := range slices.Sorted(maps.Keys(req.Images)) {
			img := req.Images[node]
			first, ok := named[img.Name()]
			if !ok {
				named[img.Name()] = node
			} else if !bytes.Equal(req.Images[first].Header().GetRootHash(), img.Header().GetRootHash()) {
				return fmt.Errorf("%s and %s get different images called %s; an upgrade tells its images apart by their names", first, node, img.Name())
			}
		}
	case KindReboot:
		if len(req.Nodes) != 1 {
			return fmt.Errorf("a reboot takes one node, not %d", len(req.Nodes))
		}
	case KindDeliver:
		if e.FrontEnd == nil || e.Dial == nil {
			return errors.New("a delivery needs the engine's FrontEnd and Dial")
		}
	}
	return nil
}

// record is the run's record as planned.
func (e *Engine) record() *Record {
	r := e.req
	in := Inputs{
		Command: r.Command, Nodes: r.Named, Image: r.Image, Until: r.Until, MaxUnavailable: r.MaxUnavailable,
		Recover: r.Recover, RetryFailed: r.RetryFailed, NoHold: r.NoHold, NoConfirm: r.NoConfirm,
		ConfigWithheld: e.Withheld(), Flags: r.Flags, AllowDisruption: r.AllowDisruption, Set: r.Set,
		AllowDegraded: r.AllowDegraded,
	}
	if r.MaxPause > 0 {
		in.MaxPause = r.MaxPause.String()
	}
	if r.Timeout > 0 {
		in.Timeout = r.Timeout.String()
	}
	if r.Try > 0 {
		in.Try = r.Try.String()
	}
	if e.rollbackTo != nil {
		in.RollbackTo = hex.EncodeToString(e.rollbackTo.GetRootHash())
	}
	for _, name := range slices.Sorted(maps.Keys(r.Images)) {
		img := r.Images[name]
		if in.Images == nil {
			in.Images = map[string]ImageInput{}
		}
		ii := in.Images[img.Name()]
		ii.Nodes = append(ii.Nodes, name)
		ii.To = hex.EncodeToString(img.Header().GetRootHash())
		ii.Source = img.Origin()
		in.Images[img.Name()] = ii
	}
	delivery := DeliveryReboot
	if r.Kind == KindDeliver {
		delivery = DeliveryLive
	}
	stage := Stage{Stage: string(r.Kind), Delivery: delivery, State: Running, Waves: e.waves(), Nodes: map[string]*NodeRecord{}}
	for name, n := range e.nodes {
		stage.Nodes[name] = e.newNodeRecord(n)
	}
	return &Record{APIVersion: APIVersion, Cluster: e.Nodes.Cluster().Name(), Kind: r.Kind, Executor: e.Executor, Inputs: in, Plan: []Stage{stage}, Degraded: e.degradedStart}
}

// newNodeRecord is the record of a node the run has not changed yet, with its role.
func (e *Engine) newNodeRecord(n *node) *NodeRecord {
	nr := &NodeRecord{State: Pending}
	switch {
	case e.goesFirst(n) || n.coordinator():
		nr.Role = "coordinator"
	case n.member():
		nr.Role = "member"
	}
	return nr
}

// observed is what the front end read of name, or else what Observe reads now.
func (e *Engine) observed(ctx context.Context, name string) (Observation, error) {
	if o, ok := e.req.Observed[name]; ok {
		if !e.req.Recover {
			e.see(name, o)
		}
		return o, nil
	}
	return e.Observe(ctx, name, !e.req.Recover)
}

// newNode is the run's node of the observation, with its role as its flavor's descriptor names it,
// else as its flavor's Go roles read it.
func (e *Engine) newNode(name string, o Observation) (*node, error) {
	n := &node{name: name, flavor: o.Info.GetFlavor(), status: o.Status}
	if p, ok := e.policies[n.flavor].(*descriptorPolicy); ok {
		role, err := p.role(name)
		if err != nil {
			return nil, err
		}
		n.policy, n.role = p, role
		return n, nil
	}
	if o.Roled {
		n.policy, n.role = e.policies[n.flavor], o.Role
	}
	return n, nil
}

// planUpgrade plans the upgrade of the nodes the front end chose, each to its image.
func (e *Engine) planUpgrade(ctx context.Context) error {
	obs := map[string]Observation{}
	for _, name := range e.req.Nodes {
		o, err := e.observed(ctx, name)
		if err != nil {
			return err
		}
		obs[name] = o
	}
	if err := e.follow(ctx, obs); err != nil {
		return err
	}
	probed := map[string]bool{}
	for _, name := range e.req.Nodes {
		n, err := e.newNode(name, obs[name])
		if err != nil {
			return err
		}
		n.image = e.req.Images[name]
		e.nodes[name] = n
		probed[name] = n.coordinator()
	}
	return e.coordinate(ctx, probed)
}

// coordinate names the cluster's coordinators, as findCoordinators does; a run that reboots its
// nodes holds each of them, so it stops when one needs a coordinator the cluster lacks.
func (e *Engine) coordinate(ctx context.Context, probed map[string]bool) error {
	if e.req.Recover {
		return nil
	}
	var held []*node
	if e.req.Until == UntilReboot {
		for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
			held = append(held, e.nodes[name])
		}
	}
	return e.findCoordinators(ctx, probed, held)
}

// findCoordinators collects the nodes that act for the others: probed nodes that report the role
// and those the cluster's documents declare, so every node's role is read, also of nodes the run
// leaves alone: as the front end observed them with their roles, else, on a partial cluster,
// probed. With no coordinator, a held member that its flavor holds through one stops the run.
func (e *Engine) findCoordinators(ctx context.Context, probed map[string]bool, held []*node) error {
	c := e.Nodes.Cluster()
	ds := e.descriptors()
	for _, name := range e.req.All {
		if _, ok := probed[name]; !ok {
			if o, seen := e.seenAs(name); seen {
				if p := ds[o.Info.GetFlavor()]; p != nil {
					role, err := p.role(name)
					if err != nil {
						return err
					}
					probed[name] = role.Coordinator
				}
			}
		}
		if _, ok := probed[name]; !ok {
			o := e.req.Observed[name]
			if !o.Roled && c.Partial() {
				var err error
				if o, err = e.Observe(ctx, name, true); err != nil {
					return err
				}
			}
			if o.Roled {
				probed[name] = o.Role.Coordinator
			}
		}
		declared := false
		for _, r := range flavor.Hooks[flavor.Roles](e.Flavors) {
			role, err := r.DeclaredRole(c, name)
			if err != nil {
				return err
			}
			declared = declared || role.Coordinator
		}
		// A descriptor declares the roles of its flavor's nodes; a node not read may be of any.
		o, seen := e.seenAs(name)
		for fl, p := range ds {
			if !seen || o.Info.GetFlavor() == fl {
				declared = declared || p.declaredCoordinator(name)
			}
		}
		if probed[name] || declared {
			e.coordinators = append(e.coordinators, name)
		}
	}
	if len(e.coordinators) == 0 {
		for _, n := range held {
			if n.member() {
				if err := n.policy.NoCoordinator(n.name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// candidates are the nodes named, else every node.
func (e *Engine) candidates() ([]string, error) {
	candidates := e.req.Nodes
	if len(candidates) == 0 {
		candidates = e.req.All
	}
	if len(candidates) == 0 && e.Nodes.Cluster().Partial() {
		return nil, errors.New("without fleet documents, give each node's address with --address NODE=ADDR")
	}
	return candidates, nil
}

// planRollback chooses the image a rollback boots, before any node is sent anything: the one image
// the nodes vote for, as rollbackVote reads it. A node without a vote must run that image already.
// A rerun after a stopped run picks the same image, so it continues rather than rolling nodes
// forward.
func (e *Engine) planRollback(ctx context.Context) error {
	candidates, err := e.candidates()
	if err != nil {
		return err
	}
	obs := map[string]Observation{}
	boots := map[string]*nodev1.BootStatus{}
	votes := map[string][]string{}
	images := map[string]*nodev1.BootImage{}
	for _, name := range candidates {
		o, err := e.observed(ctx, name)
		if err != nil {
			return err
		}
		b := o.Status.GetBoot()
		if b.GetError() != "" {
			return fmt.Errorf("%s: its boot is unknown: %s", name, b.GetError())
		}
		if err := TrialOpen(name, o.Status); err != nil {
			return err
		}
		obs[name], boots[name] = o, b
		if v := rollbackVote(b); v != nil {
			key := hex.EncodeToString(v.GetRootHash())
			votes[key] = append(votes[key], name)
			// A status that names the image's provenance names it best.
			if images[key] == nil || images[key].GetRevision() == "" && images[key].GetTag() == "" {
				images[key] = v
			}
		}
	}
	target, err := rollbackTarget(votes, images)
	if err != nil {
		return err
	}
	for _, name := range candidates {
		if b := boots[name]; rollbackVote(b) == nil && !bytes.Equal(b.GetRunning().GetRootHash(), target.GetRootHash()) {
			return fmt.Errorf("%s does not run %s, which the other nodes roll back to, and keeps no previous image: %s; leave it out by naming the other nodes", name, statusview.BootImageName(target), noPrevious(b))
		}
	}
	e.rollbackTo = target
	if err := e.follow(ctx, obs); err != nil {
		return err
	}
	probed := map[string]bool{}
	for _, name := range candidates {
		n, err := e.newNode(name, obs[name])
		if err != nil {
			return err
		}
		e.nodes[name], probed[name] = n, n.coordinator()
	}
	return e.coordinate(ctx, probed)
}

// rollbackVote is the image a rollback boots on a node, as its status names it: the image a
// rollback got it to already, which it runs or boots next, or else its previous image; nil
// without either.
func rollbackVote(b *nodev1.BootStatus) *nodev1.BootImage {
	if b.GetRollback() != nil {
		return b.GetRollback()
	}
	return b.GetPrevious()
}

// rollbackTarget is the one image the votes name; an error when they name none or several.
func rollbackTarget(votes map[string][]string, images map[string]*nodev1.BootImage) (*nodev1.BootImage, error) {
	switch len(votes) {
	case 0:
		return nil, errors.New("no node keeps a previous image to roll back to: an upgrade found healthy keeps the image before it, until the next upgrade")
	case 1:
		for key := range images {
			return images[key], nil
		}
	}
	var parts []string
	for _, key := range slices.Sorted(maps.Keys(votes)) {
		parts = append(parts, strings.Join(votes[key], ", ")+" to "+statusview.BootImageName(images[key]))
	}
	return nil, fmt.Errorf("the nodes roll back to different images: %s; roll them back separately by naming their nodes", strings.Join(parts, "; "))
}

// noPrevious says why a node's status names no previous image.
func noPrevious(b *nodev1.BootStatus) string {
	switch {
	case b.GetStagedState() == nodev1.SlotState_SLOT_STATE_STAGED:
		return "its inactive slot holds " + statusview.BootImageName(b.GetStaged()) + ", staged; chalkctl node activate makes it boot next"
	case b.GetStaged() != nil:
		return "its inactive slot holds " + statusview.BootImageName(b.GetStaged()) + ", which boots next; chalkctl node reboot boots it"
	}
	return "its inactive slot holds no image it booted before, as after an install, or an upgrade or rollback it fell back from"
}

// TrialHold says what of the status st holds back changes to a node, as the node refuses them: an
// unreadable trial record, which holds back every change but a rollback, or else tr, an open
// trial. A trial whose node runs the config from before it again, after a failed rollback at the
// deadline, holds nothing back: the node finishes that rollback first.
func TrialHold(st *nodev1.StatusResponse) (tr *nodev1.ConfigTrial, unreadable bool) {
	if st.GetTrialError() != "" {
		return nil, true
	}
	if tr = st.GetTrial(); tr == nil || st.GetConfigVersion() == tr.PreviousVersion {
		return nil, false
	}
	return tr, false
}

// TrialOpen refuses a change to a node that TrialHold holds back, which the node refuses too.
func TrialOpen(name string, st *nodev1.StatusResponse) error {
	tr, unreadable := TrialHold(st)
	if unreadable {
		return &flavor.NodeError{Node: name, Err: fmt.Errorf("%s: the record of a config's trial cannot be read: %s; other changes are refused until chalkctl config rollback %s restores the previous config", name, st.GetTrialError(), name), Named: true}
	}
	if tr == nil {
		return nil
	}
	return &flavor.NodeError{Node: name, Err: fmt.Errorf("%s runs config %s on trial until %s; confirm it with chalkctl config confirm %s, or roll it back with chalkctl config rollback %s, first",
		name, tr.Version, statusview.DeadlineOf(tr), name, name), Named: true}
}

// planReboot plans the reboot of one node into the image it boots next: the one an upgrade or a
// rollback activated, or else the one it runs.
func (e *Engine) planReboot(ctx context.Context) error {
	name := e.req.Nodes[0]
	o, err := e.observed(ctx, name)
	if err != nil {
		return err
	}
	if boot := o.Status.GetBoot(); boot.GetError() != "" {
		return fmt.Errorf("%s: its boot is unknown: %s", name, boot.GetError())
	}
	if err := e.follow(ctx, map[string]Observation{name: o}); err != nil {
		return err
	}
	n, err := e.newNode(name, o)
	if err != nil {
		return err
	}
	e.nodes[name] = n
	if e.req.NoHold {
		return nil
	}
	return e.findCoordinators(ctx, map[string]bool{name: n.coordinator()}, []*node{n})
}

// planDeliver reads, before anything is delivered, each node's flavor and, for several nodes, a
// resume or a front end that refreshes, its status and the version it gets. Only when a constraint
// reports a change does it read the nodes' roles, have the constraints check the versions the
// cluster's nodes run, and find the coordinators.
func (e *Engine) planDeliver(ctx context.Context) error {
	names := e.req.Nodes
	obs := map[string]Observation{}
	for _, name := range names {
		n := &node{name: name}
		if err := e.Nodes.Call(ctx, name, func(conn *client.Conn) error {
			info, err := conn.Info(ctx, &nodev1.InfoRequest{})
			if err != nil {
				return err
			}
			n.flavor = info.GetFlavor()
			o := Observation{Info: info}
			// A recovery follows no descriptor, and reads the core API alone.
			if n.flavor != "" && !e.req.Recover {
				if o.Bundle, _, err = e.contractOf(ctx, conn, false); err != nil {
					return err
				}
			}
			obs[name] = o
			// Several nodes are checked before the first gets anything; one node is checked by its
			// delivery, unless a resume or a refresh reads what it runs.
			_, refresher := e.FrontEnd.(Refresher)
			if len(names) > 1 || e.req.Resume != nil || refresher {
				st, err := conn.Status(ctx, &nodev1.StatusRequest{})
				if err != nil {
					return err
				}
				if err := e.trialOpen(name, st); err != nil {
					return err
				}
				if n.version, err = e.FrontEnd.Version(ctx, conn, name); err != nil {
					return err
				}
				n.runs, n.status = st.ConfigVersion, st
				if r, ok := e.FrontEnd.(Refresher); ok && n.runs == n.version {
					if n.refresh, err = r.Refresh(ctx, conn, name); err != nil {
						return err
					}
				}
				// One node without a refresh is checked by its delivery all the same, which it gets
				// also when it runs the config.
				if len(names) == 1 && e.req.Resume == nil && !n.refresh {
					n.version, n.runs, n.status = "", "", nil
				}
			}
			// A flavor with a descriptor orders a delivery by its order alone.
			if o.Bundle != nil && o.Bundle.Descriptor != nil {
				return nil
			}
			return e.changes(ctx, conn, n)
		}); err != nil {
			return err
		}
		e.nodes[name] = n
	}
	if err := e.follow(ctx, obs); err != nil {
		return err
	}
	for _, name := range names {
		n := e.nodes[name]
		if p, ok := e.policies[n.flavor].(*descriptorPolicy); ok {
			role, err := p.role(name)
			if err != nil {
				return err
			}
			n.policy, n.role = p, role
		}
	}
	if err := e.planWaves(); err != nil {
		return err
	}
	if !e.Ordered() {
		return nil
	}
	if e.req.RefuseOrdered != nil {
		return e.req.RefuseOrdered
	}
	// The next node gets the config only once a coordinator's trial is confirmed, so that the
	// coordinator, should its trial end in a rollback, runs no older config than the others.
	if e.req.NoConfirm && e.req.Until != UntilDeliver && len(names) > 1 {
		return errors.New("an ordered delivery confirms each coordinator's trial before the next node gets the config, so it cannot leave the trials of several nodes open; deliver to one node at a time to leave its trial open")
	}
	probed := map[string]bool{}
	for _, name := range names {
		n := e.nodes[name]
		if n.policy != nil {
			probed[name] = n.coordinator()
			continue
		}
		if err := e.Nodes.Call(ctx, name, func(conn *client.Conn) error {
			role, roled, err := e.readRole(ctx, conn, n.flavor)
			if roled {
				n.policy, n.role = e.policies[n.flavor], role
			}
			return err
		}); err != nil {
			return err
		}
		probed[name] = n.coordinator()
	}
	for _, fl := range slices.Sorted(maps.Keys(e.ordered)) {
		p := e.policies[fl]
		for _, c := range p.Constraints() {
			if err := c.CheckConfig(ctx, e.constraintExec(p), names); err != nil {
				return err
			}
		}
	}
	return e.findCoordinators(ctx, probed, nil)
}

// changes asks the constraints of the node's flavor whether the delivery changes what they bound
// against the config the node runs, which it reads on conn, says what it changes, and orders the
// delivery by the flavor when one does.
func (e *Engine) changes(ctx context.Context, conn *client.Conn, n *node) error {
	p := e.policies[n.flavor]
	if p == nil || len(p.Constraints()) == 0 {
		return nil
	}
	running, err := sdk.SlotConfig(ctx, conn, false)
	if err != nil {
		return err
	}
	for _, c := range p.Constraints() {
		change, err := c.Changes(e.constraintExec(p), n.name, running)
		if err != nil {
			return err
		}
		if change != "" {
			e.say("%s: the config changes %s", n.name, change)
			e.ordered[n.flavor] = true
		}
	}
	return nil
}

// checkImages has the constraints refuse images whose facts would break their bounds against what
// the cluster's nodes run, before any node is sent its image.
func (e *Engine) checkImages(ctx context.Context) error {
	if e.req.Recover {
		return nil
	}
	facts := map[string]*anypb.Any{}
	for name, n := range e.nodes {
		if n.image != nil && n.image.Facts() != nil {
			facts[name] = n.image.Facts()
		}
	}
	for _, fl := range slices.Sorted(maps.Keys(e.policies)) {
		p := e.policies[fl]
		for _, c := range p.Constraints() {
			if err := c.CheckImages(ctx, e.constraintExec(p), facts); err != nil {
				return err
			}
		}
	}
	return nil
}

// ConfigChanges says what the cluster's config changes on node, against running, the config it
// runs, of what any flavor's constraint bounds; "" for nothing. An upgrade refuses such config.
func (e *Engine) ConfigChanges(node string, running config.Redacted) (string, error) {
	for _, fl := range slices.Sorted(maps.Keys(e.policies)) {
		p := e.policies[fl]
		for _, c := range p.Constraints() {
			change, err := c.Changes(e.constraintExec(p), node, running)
			if err != nil || change != "" {
				return change, err
			}
		}
	}
	return "", nil
}

// Constrained reports whether a flavor's policy of the run bounds what config delivers.
func (e *Engine) Constrained() bool {
	for _, p := range e.policies {
		if len(p.Constraints()) > 0 {
			return true
		}
	}
	return false
}

// deliverySummary says which nodes run what the ordered flavors' constraints bound, once a
// delivery stopped, and for a flavor with a descriptor whose delivery went in order, which of the
// run's nodes show which value of each of its status columns, read again, as
// "APISERVER 1.37.2: cp1".
func (e *Engine) deliverySummary(ctx context.Context) {
	for _, fl := range slices.Sorted(maps.Keys(e.ordered)) {
		p := e.policies[fl]
		for _, c := range p.Constraints() {
			for _, line := range c.Summary(ctx, e.constraintExec(p)) {
				e.say("%s", line)
			}
		}
	}
	read := false
	for _, fl := range slices.Sorted(maps.Keys(e.policies)) {
		p, ok := e.policies[fl].(*descriptorPolicy)
		if !ok || len(p.d.Status.Columns) == 0 {
			continue
		}
		var names []string
		ordered := false
		for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
			if n := e.nodes[name]; n.flavor == fl {
				names = append(names, name)
				ordered = ordered || n.first
			}
		}
		if !ordered {
			continue
		}
		if !read {
			e.refresh(ctx)
			read = true
		}
		for _, col := range p.d.Status.Columns {
			by := map[string][]string{}
			for _, name := range names {
				v := "unknown"
				if role, err := p.roleMap(name); err == nil {
					if out, err := p.c.Eval(orchestration.PlaceStatus, col.Value, map[string]any{"node": p.nodeVars(name), "role": role}); err == nil && fmt.Sprint(out) != "" {
						v = fmt.Sprint(out)
					}
				}
				by[v] = append(by[v], name)
			}
			for _, v := range slices.Sorted(maps.Keys(by)) {
				e.say("%s %s: %s", col.Name, v, strings.Join(by[v], ", "))
			}
		}
	}
}
