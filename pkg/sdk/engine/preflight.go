package engine

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/constants"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// preflight checks, before the run starts, what the descriptors of its flavors require: the
// --set values are flags of their flavor's descriptor, the consistency rules hold over the
// cluster's desired documents, the constraints over the state the run leaves the cluster in, and
// no disruptive gate the run passes holds unless it allows disruption, whose reasons it says, and
// the cluster's health is OK, unless the run allows it degraded. A recovering run checks none of
// it. Every run first refuses to reboot a node of the container platform, before any hook holds
// it.
func (e *Engine) preflight(ctx context.Context) error {
	if err := e.checkReboots(); err != nil {
		return err
	}
	if e.req.Recover {
		return nil
	}
	ds := e.descriptors()
	if err := e.checkSet(ds); err != nil {
		return err
	}
	for _, fl := range slices.Sorted(maps.Keys(ds)) {
		p := ds[fl]
		cluster, err := p.clusterVars()
		if err != nil {
			return err
		}
		for _, r := range p.d.Consistency {
			if err := p.rule(orchestration.PlaceConsistency, "consistency", r, map[string]any{"cluster": cluster, "flags": p.flags}); err != nil {
				return err
			}
		}
		if len(p.d.Constraints) > 0 {
			after, err := p.afterCluster()
			if err != nil {
				return err
			}
			vars := map[string]any{"cluster": after, "change": p.noChange(), "flags": p.flags}
			for _, r := range p.d.Constraints {
				if err := p.rule(orchestration.PlaceConstraint, "constraint", r, vars); err != nil {
					return err
				}
			}
		}
	}
	if err := e.disruptions(ctx); err != nil {
		return err
	}
	return e.preflightHealth(ctx)
}

// unrebootableError refuses a run that would reboot a node of the container platform, which
// chalkd refuses to reboot, with chalkd's reason.
type unrebootableError struct{ Node string }

func (e *unrebootableError) Error() string {
	return e.Node + " runs on the container platform, which cannot reboot: restart its container instead"
}

func (e *unrebootableError) ReasonDetail() (reason.Reason, map[string]string) {
	return reason.UnsupportedOnPlatform, nil
}

// checkReboots refuses a run that reboots a node of the container platform.
func (e *Engine) checkReboots() error {
	if e.req.Kind == KindDeliver || e.req.Until != UntilReboot {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
		if e.nodes[name].platform == constants.ContainerPlatform {
			return &unrebootableError{Node: name}
		}
	}
	return nil
}

// checkSet refuses a --set value of a flavor no node of the run carries, of a flavor whose images
// carry no descriptor, of a flag its descriptor lacks, or that does not parse as the flag's type.
func (e *Engine) checkSet(ds map[string]*descriptorPolicy) error {
	carried := map[string]bool{}
	for _, n := range e.nodes {
		carried[n.flavor] = true
	}
	for _, fl := range slices.Sorted(maps.Keys(e.req.Set)) {
		for _, name := range slices.Sorted(maps.Keys(e.req.Set[fl])) {
			set := "--set " + fl + "." + name
			p := ds[fl]
			switch {
			case !carried[fl]:
				return fmt.Errorf("%s: no node of the run carries the %s flavor", set, fl)
			case p == nil:
				return fmt.Errorf("%s: the images of the %s flavor carry no orchestration descriptor, so it has no flags", set, fl)
			}
			f, ok := p.d.Flags[name]
			if !ok {
				return fmt.Errorf("%s: the %s flavor has no flag %s (it has: %s)", set, fl, name, strings.Join(slices.Sorted(maps.Keys(p.d.Flags)), ", "))
			}
			if _, err := parseFlag(f.Type, e.req.Set[fl][name]); err != nil {
				return fmt.Errorf("%s: %q is no %s", set, e.req.Set[fl][name], f.Type)
			}
		}
	}
	return nil
}

// rule refuses the run when the rule r of place does not hold with vars, with its message.
func (p *descriptorPolicy) rule(place orchestration.Place, what string, r orchestration.Rule, vars map[string]any) error {
	ok, err := p.c.Bool(place, r.Rule, vars)
	if err != nil {
		return fmt.Errorf("%s %s: %w", what, r.Name, err)
	}
	if ok {
		return nil
	}
	msg, err := p.c.Eval(place, r.Message, vars)
	if err != nil {
		return fmt.Errorf("%s %s does not hold, and its message: %w", what, r.Name, err)
	}
	return fmt.Errorf("%s %s: %v", what, r.Name, msg)
}

// afterCluster is the cluster as the run leaves it: each node with its after, the image and
// config it runs once the run ends and what changes for it. A run's node runs its desired image
// once the run rebooted it into it, and its desired config once the run gives it, as delivers
// says. The others run what they run, and
// their changes are those of their running state as desired.
func (p *descriptorPolicy) afterCluster() (map[string]any, error) {
	cluster, err := p.clusterCopy()
	if err != nil {
		return nil, err
	}
	reboots := p.e.req.Until == UntilReboot
	for _, v := range cluster["nodes"].([]any) {
		n := v.(map[string]any)
		name := n["name"].(string)
		after := map[string]any{"image": n["image"], "config": n["config"]}
		var change map[string]any
		if p.e.nodes[name] != nil {
			desired := n["desired"].(map[string]any)
			if reboots {
				after["image"] = desired["image"]
			}
			if p.delivers(name) {
				after["config"] = desired["config"]
			}
			change, err = p.change(name)
		} else {
			change, err = p.unchanged(name)
		}
		if err != nil {
			return nil, err
		}
		after["change"] = change
		n["after"] = after
	}
	return cluster, nil
}

// noChange is the change of a node the run leaves as it is: no image, no documents, and the
// descriptor's changes unset.
func (p *descriptorPolicy) noChange() map[string]any {
	return map[string]any{"image": false, "documents": []any{}, p.flavor: map[string]any{}}
}

// DisruptionError refuses a run without Request.AllowDisruption that passes a disruptive gate
// whose condition holds. Reasons are the gates' reasons. Its message names no remedy: each caller
// says how to allow the disruption, as chalkctl's --allow-disruption.
type DisruptionError struct{ Reasons []string }

func (e *DisruptionError) Error() string {
	return cmp.Or(strings.Join(e.Reasons, "\n"), "a disruptive gate's condition holds")
}

// disruptions refuses a run that passes a disruptive gate whose condition holds, naming each
// reason, unless it allows disruption, when it says each reason before the run. A node passes the
// beforeReboot gates when the run reboots it with its hold, and every node a delivery gives its
// config the beforeDelivery ones, as an upgrade does a node that runs its image already; a node
// that runs the config already gets none.
func (e *Engine) disruptions(ctx context.Context) error {
	var reasons, lines []string
	for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
		n := e.nodes[name]
		p, ok := n.policy.(*descriptorPolicy)
		if !ok {
			continue
		}
		// A node the resumed run finished passes no gate again.
		if old := e.req.Resume; old != nil {
			if nr := resumedNode(old, name); nr != nil && nr.State == Done {
				continue
			}
		}
		var ph Phase
		switch {
		// A node that runs the config already gets none, unless a refresh gives it all the same.
		case e.req.Kind == KindDeliver && n.runs != "" && n.runs == n.version && !n.refresh:
			continue
		case e.req.Kind == KindDeliver:
			ph = BeforeDelivery
		// An upgrade's node that runs the image already gets its config live, unless it runs that
		// config: an upgrade's front end chooses its config after the plan, so preflight checks a
		// node whose config is not known yet.
		case e.req.Kind == KindUpgrade && p.delivers(name) && !p.targetsOther(name):
			if d := e.Delivery(name); d != nil && n.status.GetConfigVersion() == d.Version {
				continue
			}
			ph = BeforeDelivery
		case e.req.Kind != KindDeliver && e.req.Until == UntilReboot && !e.req.NoHold:
			ph = BeforeReboot
		default:
			continue
		}
		for _, s := range p.d.Phases[string(ph)].Gates {
			if s.Disruptive == nil {
				continue
			}
			if s.When != "" {
				ok, err := e.applies(ctx, n, ph, p.hook(ph, s, true))
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			holds, reason, err := p.disruption(s, name)
			if err != nil {
				return err
			}
			if holds {
				reasons = append(reasons, reason)
				lines = append(lines, fmt.Sprintf("%s: %s gate %s: disruptive, allowed: %q", name, ph, s.Hook, reason))
			}
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	if !e.req.AllowDisruption {
		return &DisruptionError{Reasons: reasons}
	}
	for _, line := range lines {
		e.say("%s", line)
	}
	return nil
}
