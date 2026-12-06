package chalkd

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/check"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/config/slot"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/rules"
	"github.com/trevex/chalkos/pkg/strs"
	"github.com/trevex/chalkos/pkg/tool"
	"github.com/trevex/chalkos/pkg/tool/systemctl"
)

// applyRequest is an ApplyConfig request once its config is translated: the identity the node
// runs from now on, empty to keep its own; the config set it keeps, checked against the running
// image's schemas; and the rest of the request.
type applyRequest struct {
	identity string
	next     slot.Stored
	msg      *nodev1.ApplyConfigRequest
	// try is how long the config is on trial; zero applies it for good.
	try time.Duration
}

func (s *Server) ApplyConfig(ctx context.Context, req *nodev1.ApplyConfigRequest) (*nodev1.ApplyConfigResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.muBy.hold("a config delivery")()
	if err := rpc.FenceStill(ctx); err != nil {
		return nil, err
	}
	if req.IgnoreReadiness && (req.Config == "" || req.Staged || req.DiscardPending ||
		req.Materials != nil || req.Trust != nil || len(req.NodeCertificate) != 0 || len(req.NodeKey) != 0) {
		return nil, rpc.Errorf(connect.CodeInvalidArgument, "ignore_readiness requires a config-only delivery to the running image")
	}
	// A config on trial is confirmed or rolled back before the node takes another delivery.
	if err := s.refuseOnTrial("another delivery", false); err != nil {
		return nil, err
	}
	try, err := trialOf(req)
	if err != nil {
		return nil, err
	}
	// Upgrades write slots and the pending config; TryLock so a running upgrade, image rollback or
	// trial deadline, which takes s.mu while it holds s.upgrading, refuses us instead of
	// deadlocking.
	if req.Config != "" || req.DiscardPending {
		if !s.upgrading.TryLock() {
			return nil, rpc.Errorf(connect.CodeAborted, "an upgrade, an image rollback or the rollback at a trial's deadline is running; apply the config once it ended")
		}
		defer s.upgrading.Unlock()
		defer s.upgradingBy.hold("a config delivery")()
	}
	if req.DiscardPending {
		return s.discardPending(req)
	}
	if req.Staged {
		return s.applyStaged(ctx, req)
	}
	r := applyRequest{msg: req, try: try}
	if req.Config != "" {
		name, err := s.name()
		if err != nil {
			return nil, err
		}
		t, schemas, err := s.runningTarget()
		if err != nil {
			return nil, err
		}
		c, err := configure(name, req.Config, schemas, t)
		if err != nil {
			return nil, err
		}
		r.identity, r.next = string(c.Identity), c
	}
	if req.DryRun {
		return s.dryRun(ctx, r)
	}
	if try > 0 {
		return s.applyTrial(ctx, r)
	}
	return s.apply(ctx, r)
}

// dryRun checks an ApplyConfig request as apply does, the trial's conditions with try, and
// answers with what the delivery would do in place of doing it, the staged image's slot or the
// pending config among it; the caller holds s.mu and, for a request with config, s.upgrading.
func (s *Server) dryRun(ctx context.Context, r applyRequest) (*nodev1.ApplyConfigResponse, error) {
	d, err := s.planDelivery(ctx, r)
	if err != nil {
		return nil, err
	}
	defer d.staged.Discard()
	second, err := s.planSecond(ctx, d)
	if err != nil {
		return nil, err
	}
	o, warnings, err := s.outcome(ctx, d.fx, d.staged.States(), d.msg.FallbackSecret)
	if err != nil {
		return nil, err
	}
	p, err := check.PlanOf(d.fx.checkEffects(), o)
	if err != nil {
		return nil, err
	}
	if r.msg.IgnoreReadiness {
		warnings = append(warnings, "failed runtime readiness checks would be ignored: their effects would continue")
	}
	plan := &nodev1.Plan{Outputs: p.Outputs}
	if !d.keep {
		plan.Version, plan.Replaces = d.stored.Version, d.replaced
	}
	for _, e := range p.Effects {
		plan.Effects = append(plan.Effects, &nodev1.PlannedEffect{Name: e.Name, FiredBy: e.FiredBy, Actions: e.Actions})
	}
	resp := &nodev1.ApplyConfigResponse{Plan: plan, Warnings: warnings}
	resp.Changes = append(resp.Changes, storageChanges(d.machine.changes)...)
	if r.try > 0 {
		if err := checkSecondTrial(second); err != nil {
			return nil, err
		}
	}
	second.plan(resp)
	return resp, nil
}

// apply delivers an ApplyConfig request whose config is translated: to the running image, then
// to the staged image's slot or the pending config, as planSecond plans it before anything
// changes. The caller holds s.mu and, for a request with config, s.upgrading.
func (s *Server) apply(ctx context.Context, r applyRequest) (*nodev1.ApplyConfigResponse, error) {
	d, err := s.planDelivery(ctx, r)
	if err != nil {
		return nil, err
	}
	defer d.staged.Discard()
	second, err := s.planSecond(ctx, d)
	if err != nil {
		s.refused(d.fx)
		return nil, err
	}
	d.resumeEffects = true
	resp, _, err := d.commit(ctx)
	if err != nil {
		return nil, err
	}
	if err := second.write(ctx, s, d.stored.Version, d.msg.FallbackSecret, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// delivery is an ApplyConfig request that passed the checks made before the node changes; the
// trust's own checks come first in commit.
type delivery struct {
	s   *Server
	msg *nodev1.ApplyConfigRequest
	// keep is set for a request without config: the node keeps its identity and documents.
	keep bool
	// dir is the running image's config slot, and stored the config written to it; unset with keep.
	dir    string
	stored slot.Stored
	// replaced is the version of the config the slot held, which the delivery replaces; unset
	// with keep.
	replaced string
	// identity is the identity the node runs once the delivery is applied.
	identity delivered
	// osCA is the OS CAs the node trusts once the delivery is applied.
	osCA string
	// materials writes the delivered materials on STATE; nil without materials.
	materials func(stateDir string) error
	// commits are what the image's flavor changes, as it planned the delivery.
	commits []flavor.Commit
	// held is set for a delivery of the config the slot runs already, which writes the slot no
	// more: it applies the config and takes the effects, as the end of a trial's rollback does.
	held bool
	// resumeEffects allows a plain ApplyConfig to reuse a failed attempt's checkpoints.
	// Trial and rollback deliveries always run their effects.
	resumeEffects bool
	// until, when set, is the latest the delivery may run once it wrote the slot: a trial's deadline.
	until time.Time
	// machine is what the config adds to the machine's storage; empty with keep.
	machine machineChange
	fx      *pendingEffects
	staged  *outputs.Staged
}

// planDelivery checks an ApplyConfig request against the node before anything changes, so a
// refused request changes nothing. The caller discards the staged outputs of the delivery.
func (s *Server) planDelivery(ctx context.Context, r applyRequest) (*delivery, error) {
	m := r.msg
	// Without config the node keeps its own, which the materials are checked against.
	d := &delivery{s: s, msg: m, keep: r.identity == ""}
	if d.keep && m.Materials == nil && len(m.NodeCertificate) == 0 && m.Trust == nil {
		return nil, rpc.Errorf(connect.CodeInvalidArgument, "the request delivers no config, materials, node certificate or trust")
	}
	// A node certificate is checked against what the node trusts when it arrives.
	if m.Trust != nil && len(m.NodeCertificate) > 0 {
		return nil, rpc.Errorf(connect.CodeInvalidArgument, "deliver the trust bundle and a node certificate one after the other")
	}
	var err error
	if d.osCA, err = s.trustFor(ctx, m.Trust); err != nil {
		return nil, err
	}
	dir, prev, found, err := s.runningSlot()
	if err != nil {
		return nil, err
	}
	data := r.identity
	if d.keep {
		if !found {
			return nil, rpc.Errorf(connect.CodeFailedPrecondition, "STATE holds no config for the running image, so the node has no identity to keep; deliver config with chalkctl config apply")
		}
		data = string(prev.Identity)
	} else {
		d.dir, d.stored, d.replaced = dir, r.next, prev.Version
	}
	if d.identity, err = s.parseIdentity(data); err != nil {
		return nil, err
	}
	// The rules, the effects and the renderers see the node by the name its node certificate gives.
	name, err := s.name()
	if err != nil {
		return nil, err
	}
	// The materials are checked against the running image's declarations, and the flavors check
	// them and what the config gives them, before the rules.
	if d.materials, err = planMaterials(m.Materials, s.Loader.Contract.Secrets, materialsDir(s.Paths.StateDir)); err != nil {
		return nil, err
	}
	if err := s.checkMaterialsTrust(m.Materials, m.Trust); err != nil {
		return nil, err
	}
	var docs config.Documents
	if !d.keep {
		docs = r.next.Documents
	}
	if d.commits, err = flavor.Plan(ctx, flavor.ActiveHooks[flavor.Delivery](s.Plugins), flavor.Planned{
		Materials: m.Materials, Identity: d.identity.data, Documents: docs, OSCA: d.osCA, Trust: m.Trust != nil,
		ForceRenewals: s.RenewOnApplyConfig,
	}); err != nil {
		return nil, err
	}
	// What the rules, validators, effects and outputs read of the delivery and of the running slot.
	// A delivery without config keeps the running slot's documents.
	old := config.Redact(prev.Documents)
	next := old
	if !d.keep {
		next = config.Redact(r.next.Documents)
	}
	// The running image checks the delivery in the stages of its checker, between the checks of
	// the machine: its rules and validators here, its renderers last.
	img, err := s.runningImage()
	if err != nil {
		return nil, err
	}
	if !d.keep {
		// The image's rules compare the config with the running slot's and the storage STATE
		// records, and read the node's facts. A missing or mistyped fallback secret is refused
		// before the node trusts the delivered OS CAs.
		f := s.factsFor(ctx, next, old, m.FallbackSecret)
		if err := img.Rules(rules.Input{Documents: next, Old: old, Node: name, Facts: f}); err != nil {
			return nil, s.elsewhere(err, d.identity.section, nil)
		}
		// The image's validators check what its rules do not; a delivery without config changes no
		// document, so it runs none.
		if err := img.Validate(ctx, name, next); err != nil {
			return nil, err
		}
	}
	if err := s.checkNodeCertificate(m.NodeCertificate, m.NodeKey); err != nil {
		return nil, err
	}
	if !d.keep {
		if d.machine, err = s.machineChanges(d.identity.section); err != nil {
			return nil, err
		}
	}
	// A config on trial must be one its rollback undoes whole.
	if r.try > 0 {
		if err := checkTrial(found, d.replaced, r.next.Version, d.machine); err != nil {
			return nil, err
		}
	}
	// The effects compare the delivery with the running slot, the facts once it is applied with
	// the facts loaded now, and the outputs rendered from it with those the node serves. Both read
	// the documents with the schemas of the image whose slot holds them, the running image's.
	if d.fx, err = s.effectsOf(ctx, name, next, old, img.Schemas, m.FallbackSecret, m.DryRun); err != nil {
		return nil, err
	}
	// Every output renders from the delivered documents and passes its check, so a delivery a
	// service would reject is refused whole. A delivery without config changes no document, so an
	// output that fails does not refuse it.
	if d.staged, err = s.renderOutputs(ctx, img, name, next, !d.keep, m.DryRun); err != nil {
		s.refused(d.fx)
		return nil, err
	}
	return d, nil
}

// commit applies a planned delivery. The changes come in this order:
//  1. the OS CAs, which the flavor checked against what it keeps;
//  2. the machine's storage, the identity and what the flavor derives from the config;
//  3. the node certificate, the materials and what the flavor keeps of them;
//  4. the running slot, last, which keeps the config it replaces as the image's previous one;
//  5. the effects.
//
// Until the slot is written, STATE holds the identity and documents the node ran before, which a
// boot applies whole. A retry applies the identity and the granted units' config again. The
// baseline records what the delivery applies before its first change, so
// a retry, or any later delivery, takes the effects of what a failed or interrupted attempt
// changed. storage.json is the machine's, not an image's: applyStorage records the section once
// its additive changes are made, so a retry makes none twice.
//
// started reports whether a commit that failed got past its refusals, recording the attempt and
// the OS CAs' own checks, and may have changed the node. A refused commit changed nothing and
// records no activation.
func (d *delivery) commit(ctx context.Context) (_ *nodev1.ApplyConfigResponse, started bool, err error) {
	s, m := d.s, d.msg
	if err := s.recordAttempt(d.fx, d.staged.States()); err != nil {
		s.refused(d.fx)
		return nil, false, err
	}
	if m.Trust != nil {
		if err := s.Certificate.ReplaceTrust(m.Trust, peerOf(ctx)...); err != nil {
			if isRefusedTrust(err) {
				s.refused(d.fx)
				return nil, false, err
			}
			return nil, true, err
		}
		log.Printf("trusting %s and %s of cluster %s from now on", strs.Count(strings.Count(d.osCA, "-----BEGIN CERTIFICATE-----"), "OS CA"),
			strs.Count(len(s.Certificate.NodeCAs()), "node CA"), s.Certificate.Cluster())
		s.closeRefused()
	}
	resp, err := d.apply(ctx)
	return resp, true, err
}

// apply makes the changes of a commit after the OS CAs and records them as the config's
// activation.
func (d *delivery) apply(ctx context.Context) (_ *nodev1.ApplyConfigResponse, err error) {
	s, m := d.s, d.msg
	// granted are the units whose granted materials the delivery changed.
	var granted []string
	activation := d.beginActivation()
	defer func() { activation.finish(err) }()
	if !d.keep {
		activation.step("apply machine storage")
		if err := s.applyMachine(ctx, d.machine, m.FallbackSecret); err != nil {
			return nil, err
		}
		// Without materials, the delivery grants those the node holds: a retry after a delivery
		// that kept materials but failed to grant them changes the granted units' files here,
		// which applying the identity would grant again without restarting a unit.
		if d.materials == nil {
			activation.step("grant materials")
			var err error
			if granted, err = s.Loader.GrantMaterials(); err != nil {
				s.failedPartWay(ctx, d.fx, m.FallbackSecret)
				return nil, rpc.Errorf(connect.CodeInternal, "%w", err)
			}
		}
		// networkd and chrony read the identity's units and time servers again as their effects say.
		activation.step("apply node identity")
		if err := s.Loader.Apply(d.identity.data); err != nil {
			return nil, fmt.Errorf("apply the identity: %w", err)
		}
		for _, c := range d.commits {
			if c.Config == nil {
				continue
			}
			activation.step("apply flavor config")
			if err := c.Config(); err != nil {
				s.failedPartWay(ctx, d.fx, m.FallbackSecret)
				return nil, rpc.Errorf(connect.CodeInternal, "%w", err)
			}
		}
	}
	if len(m.NodeCertificate) > 0 {
		activation.step("replace node certificate")
		if err := s.Certificate.Replace(string(m.NodeCertificate), string(m.NodeKey), time.Now()); err != nil {
			s.failedPartWay(ctx, d.fx, m.FallbackSecret)
			return nil, rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
		}
		log.Printf("serving a delivered node certificate; it expires %s", s.Certificate.Current().Leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if d.materials != nil {
		activation.step("keep materials")
		if err := d.materials(s.Paths.StateDir); err != nil {
			s.failedPartWay(ctx, d.fx, m.FallbackSecret)
			return nil, rpc.Errorf(connect.CodeInternal, "%w", err)
		}
		var err error
		if granted, err = s.Loader.GrantMaterials(); err != nil {
			s.failedPartWay(ctx, d.fx, m.FallbackSecret)
			return nil, rpc.Errorf(connect.CodeInternal, "%w", err)
		}
	}
	for _, c := range d.commits {
		if c.State == nil {
			continue
		}
		activation.step("apply flavor state")
		if err := c.State(s.Paths.StateDir); err != nil {
			s.failedPartWay(ctx, d.fx, m.FallbackSecret)
			return nil, rpc.Errorf(connect.CodeInternal, "%w", err)
		}
	}
	// From the slot's write on, the client going away no longer stops the delivery.
	ctx, cancel := deliveryContext(ctx, s.lifetime(), d.until)
	defer cancel()
	// The documents and the identity are written in one rename.
	if !d.keep && !d.held {
		activation.step("store config")
		d.stored.Identity = d.identity.data
		if err := slot.WriteKeepingPrevious(d.dir, d.stored); err != nil {
			s.failedPartWay(ctx, d.fx, m.FallbackSecret)
			return nil, fmt.Errorf("store the config: %w", err)
		}
	}
	// A delivery of materials, or one that granted the units new files, restarts the granted
	// units that do not run with their files.
	grantedChanged := d.materials != nil || len(granted) > 0
	restarted, warnings, err := s.consume(ctx, d.fx, d.staged, activation, !d.keep, m.FallbackSecret, m.IgnoreReadiness)
	if err != nil {
		// The units' files are written: they are restarted now, whatever stopped the effects.
		if grantedChanged {
			s.restartGranted(ctx, granted, nil)
		}
		return nil, err
	}
	if grantedChanged {
		if w := s.restartGranted(ctx, granted, restarted); w != "" {
			warnings = append(warnings, w)
		}
	}
	// A delivery without config, as a rotation's, renews nothing: forced renewals would restart
	// services on top of the restarts the rotation waits for. Renewals come after the loops started
	// again, which would end a renewal under way. The flavors plan their own renewals alike.
	if s.RenewOnApplyConfig && !d.keep && s.Renewal != nil && s.Renewal.Renew != nil {
		log.Print("renewing the node certificate, as this test image does after each config")
		s.Renewal.Force()
	}
	for _, c := range d.commits {
		if c.Applied != nil {
			c.Applied()
		}
	}
	resp := &nodev1.ApplyConfigResponse{RestartedUnits: restarted, Warnings: warnings}
	resp.Changes = append(resp.Changes, storageChanges(d.machine.changes)...)
	return resp, nil
}

// restartGranted restarts, after a delivery of materials or one that granted new files, the units
// whose granted files it changed and the pending ones, which an earlier delivery's restart left on the files before and
// its retry finds current; but not those its effects restarted already: a unit reads its
// credentials when it starts. A unit that runs, or is starting or stopping, is try-restarted, so
// one that stopped meanwhile stays stopped; a pending unit that failed, which ran before, is
// restarted. A restart that fails is a warning: the materials are delivered, and Status reports
// the unit as pending.
func (s *Server) restartGranted(ctx context.Context, changed, restarted []string) string {
	pending, err := s.pendingUnits(ctx)
	if err != nil {
		log.Printf("read which granted units run with their files: %v; restarting those whose files changed", err)
	}
	var tryRestart, restart []string
	for _, unit := range changed {
		if !slices.Contains(restarted, unit) && !slices.ContainsFunc(pending, func(u systemctl.UnitStart) bool { return u.Unit == unit }) {
			tryRestart = append(tryRestart, unit)
		}
	}
	for _, u := range pending {
		switch {
		case slices.Contains(restarted, u.Unit):
		case u.ActiveState == "failed":
			restart = append(restart, u.Unit)
		default:
			tryRestart = append(tryRestart, u.Unit)
		}
	}
	slices.Sort(tryRestart)
	var warnings []string
	for _, run := range []struct {
		verb  string
		units []string
	}{{"try-restart", tryRestart}, {"restart", restart}} {
		verb, units := run.verb, run.units
		if len(units) == 0 {
			continue
		}
		if _, err := tool.Run(ctx, s.Run, "systemctl", append([]string{verb}, units...)...); err != nil {
			warning := fmt.Sprintf("restart the units that do not run with their granted materials, %s: %v", strings.Join(units, ", "), err)
			log.Print(warning)
			warnings = append(warnings, warning)
			continue
		}
		log.Printf("%sed %s, which did not run with their granted materials", verb, strings.Join(units, ", "))
	}
	return strings.Join(warnings, "; ")
}
