package runsetup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/phase"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// RunPending runs the cluster's pending revocations under the fence ctx carries, as a command of
// the cluster does first, and has ClearPending drop those that succeed from the secrets store. One
// that fails again stays pending, with a warning: it does not stop the run.
func (s *Setup) RunPending(ctx context.Context) {
	if s.Secrets == nil || s.Cluster.Partial() {
		return
	}
	pending := s.Secrets.PendingOf(s.Cluster.Name())
	if len(pending) == 0 {
		return
	}
	var done []string
	for _, p := range pending {
		if err := s.RevokeEntry(ctx, *s.Secrets, p.Name, p.Retired); err != nil {
			s.Output.warn("the pending revocation of %s on cluster %s failed again: %v", p.Name, s.Cluster.Name(), err)
			continue
		}
		done = append(done, p.Name)
	}
	if len(done) == 0 {
		return
	}
	err := errors.New("nothing writes the secrets store back")
	if s.ClearPending != nil {
		err = s.ClearPending(ctx, done)
	}
	if err != nil {
		s.Output.warn("the pending revocations of %s succeeded, but the secrets file still records them: %v", strs.And(done), err)
	}
}

// RevokeEntry runs the revoke phase of the descriptor of the cluster's images for the revocation
// of name, on the cluster's nodes, under the fence ctx carries, and says what each action
// answered. A cluster whose descriptor has no revoke phase does nothing.
func (s *Setup) RevokeEntry(ctx context.Context, secrets clustersecrets.Secrets, name string, retired bool) error {
	if s.Cluster.Partial() {
		return nil
	}
	b, err := s.Cluster.Bundle()
	if err != nil || b == nil || b.Descriptor == nil || len(b.Descriptor.Phases["revoke"].Actions) == 0 {
		return err
	}
	entry := map[string]any{"name": name, "issuedBefore": time.Time{}, "retired": retired}
	if cutoff, ok := secrets.CutoffOf(name); ok {
		entry["issuedBefore"] = cutoff
	}
	return s.RunActions(ctx, b, "revoke", fmt.Sprintf("revoke-%s-%d", name, time.Now().UnixNano()), orchestration.PlaceRevoke, "", map[string]any{"entry": entry})
}

// RunActions runs the actions of the descriptor's phase on the cluster's nodes, under the fence
// ctx carries, as the run of the ID, and says each answer as "<flavor> (<cluster>): <phase>
// <answer>".
func (s *Setup) RunActions(ctx context.Context, b *orchestration.Bundle, ph, run string, place orchestration.Place, target string, extra map[string]any) error {
	comp, err := orchestration.Compile(b)
	if err != nil {
		return err
	}
	r := &phase.Runner{Compiled: comp, Cluster: s.Cluster.Name(), Run: run, Call: s.Nodes.Call, Say: func(format string, args ...any) {
		s.Output.say("%s (%s): %s %s", b.Descriptor.Flavor, s.Cluster.Name(), ph, fmt.Sprintf(format, args...))
	}}
	for _, name := range s.Cluster.NodeNames() {
		docs, err := s.Cluster.Documents(name)
		if err != nil {
			return err
		}
		r.Nodes = append(r.Nodes, phase.Node{Name: name, Documents: docs})
	}
	return r.Actions(ctx, ph, place, b.Descriptor.Phases[ph].Actions, target, extra)
}
