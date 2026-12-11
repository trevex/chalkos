package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// deliverNode delivers the config to the node and reports whether it did. A node that runs it
// already, as the plan read and the run reads again, gets nothing, but in an ordered delivery a
// coordinator, and a node of a flavor with a descriptor, is then checked as if delivered, so a
// rerun continues once it serves its cluster. An ordered delivery's coordinator is held before
// each delivery and gets a new config on trial. A node of a flavor with a descriptor passes its
// beforeDelivery phase before each delivery, and its delivered gates after one: retried until the
// trial's deadline when on trial, else until the phase's timeout, whose failure stops the run
// before its next wave. The run settles before the first node it changes, not before one that
// runs the config already.
func (e *Engine) deliverNode(ctx context.Context, n *node) (bool, error) {
	coordinator := e.goesFirst(n)
	_, described := n.policy.(*descriptorPolicy)
	held := coordinator || described
	resume := false
	if n.runs != "" {
		var st *nodev1.StatusResponse
		if err := e.call(ctx, n.name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
			return conn.Status(ctx, &nodev1.StatusRequest{})
		})); err != nil {
			return false, err
		}
		n.runs = st.GetConfigVersion()
		resume = n.runs == n.version && unfinished(st.GetConfigActivation(), n.version)
	}
	// A refresh gives a node that runs the config a delivery all the same.
	refresh := !resume && n.runs != "" && n.runs == n.version && n.refresh
	if resume || refresh {
		// The node takes a config it runs again only for good: a trial needs one that changes it.
		// The activation it resumes, or what the refresh brings, may restart its services all the
		// same, so a coordinator is held first.
		if err := e.change(ctx); err != nil {
			return false, err
		}
		if resume {
			e.say("%s runs config %s, but its activation did not finish; delivering it again", n.name, n.version)
		} else {
			e.say("%s runs config %s, but gets a delivery all the same; delivering it for good", n.name, n.version)
		}
		if held {
			if err := e.holdAt(ctx, n, BeforeDelivery); err != nil {
				return false, err
			}
		}
		if err := e.deliver(ctx, n, 0, true); err != nil {
			return true, err
		}
		return true, e.waitRunning(ctx, n, coordinator, described)
	}
	if n.runs != "" && n.runs == n.version {
		e.say("%s runs config %s already", n.name, n.version)
		// A run stopped after the delivery, as by its delivered gates, passes them before it goes
		// on.
		return false, e.waitRunning(ctx, n, coordinator, described)
	}
	// The run settles before the first node it changes.
	if err := e.change(ctx); err != nil {
		return false, err
	}
	if held {
		if err := e.holdAt(ctx, n, BeforeDelivery); err != nil {
			return false, err
		}
	}
	try := e.req.Try
	if (coordinator || e.req.Until == UntilDeliver) && try == 0 {
		try = RolloutTrial
	}
	if err := e.deliver(ctx, n, try, e.req.NoConfirm || e.req.Until == UntilDeliver); err != nil || try > 0 || !described {
		return true, err
	}
	// A trial's confirmation waits for the delivered gates; a delivery for good runs them now.
	return true, e.waitDelivered(ctx, n.name, e.deliveredUntil(n))
}

// waitRunning waits for the delivered gates of a node that runs the config for good: until the
// descriptor's phase timeout for a node of a flavor with one, else RolloutTrial for a coordinator;
// a node of neither is not waited for.
func (e *Engine) waitRunning(ctx context.Context, n *node, coordinator, described bool) error {
	switch {
	case described:
		return e.waitDelivered(ctx, n.name, e.deliveredUntil(n))
	case coordinator:
		return e.waitDelivered(ctx, n.name, time.Now().Add(RolloutTrial))
	}
	return nil
}

// deliveredUntil is how long the delivered gates of a node without a trial are retried: their
// phase's timeout, else the run's GateWait.
func (e *Engine) deliveredUntil(n *node) time.Time {
	return time.Now().Add(cmp.Or(n.policy.Phase(Delivered).Timeout, e.gateWait()))
}

// unfinished reports whether the activation a, of the node's running config, stopped part way
// through for the config version, which a delivery of it for good resumes.
func unfinished(a *nodev1.ConfigActivation, version string) bool {
	switch a.GetState() {
	case nodev1.ActivationState_ACTIVATION_STATE_FAILED, nodev1.ActivationState_ACTIVATION_STATE_INTERRUPTED:
		return a.GetTargetVersion() == version
	}
	return false
}

// deliver delivers the front end's config to the node, on trial for try when it is not zero, and
// confirms the trial over a new connection once the node serves with it, unless noConfirm.
func (e *Engine) deliver(ctx context.Context, n *node, try time.Duration, noConfirm bool) (err error) {
	conn, err := e.Dial(ctx, n.name)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer func() { err = e.FrontEnd.Finish(ctx, n.name, err) }()
	req, d, err := e.FrontEnd.Delivery(ctx, conn, n.name, try)
	if err != nil {
		return err
	}
	// The run's deadline starts before the node's, so it falls before it. An answer that comes
	// after it is of no use: the node may have rolled the config back by then.
	deadline := time.Now().Add(try)
	applyCtx := client.Unbounded(ctx)
	if try > 0 {
		req.Try = durationpb.New(try)
		var cancel context.CancelFunc
		applyCtx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
		e.say("%s: delivering config %s on trial until %s", n.name, d.Version, deadline.UTC().Format(time.RFC3339))
	}
	// The record keeps the version, so a resume refuses another, also for a run of one node, whose
	// plan did not read it; a stage's intermediate config is the plan's, not the run's.
	patched := len(e.Patches(n.name)) > 0
	e.mu.Lock()
	if e.rec != nil && !patched {
		if e.rec.Inputs.Documents == nil {
			e.rec.Inputs.Documents = map[string]string{}
		}
		if _, ok := e.rec.Inputs.Documents[n.name]; !ok {
			e.rec.Inputs.Documents[n.name] = d.Version
		}
	}
	e.mu.Unlock()
	if err := e.dispatch(ctx, n, Delivering, "ensure-delivered", &Expect{Version: d.Version}); err != nil {
		return err
	}
	// A node whose delivery check finds it busy is asked again, as it says, for a while.
	resp, err := client.ApplyConfigWaiting(applyCtx, conn, req, func(why string, _ time.Duration) {
		e.say("%s: waiting: %s", n.name, why)
	})
	if _, fenced := Fenced(err); fenced {
		// The node refused the config: nothing is on trial.
		e.noteFenced(err)
		return flavor.Named(n.name, err)
	}
	if err != nil {
		if try > 0 {
			return e.failedTrial(ctx, conn, n.name, d.Version, d.Running, deadline, err)
		}
		return flavor.Named(n.name, err)
	}
	e.FrontEnd.Applied(n.name, resp)
	if try == 0 {
		e.say("%s runs config %s", n.name, d.Version)
		e.writeSecond(n.name, resp, "")
		return nil
	}
	e.mu.Lock()
	if r := e.nodeRecord(n.name); r != nil {
		r.State, r.Step, r.Trial = Trial, "delivered", &TrialRecord{Version: d.Version, Previous: d.Running, Deadline: deadline.UTC()}
	}
	e.mu.Unlock()
	if err := e.save(ctx); err != nil {
		e.warn("%s: %v", n.name, err)
	}
	e.say("%s runs config %s on trial; it rolls back to config %s by itself unless confirmed within %v", n.name, d.Version, d.Running, try)
	e.writeSecond(n.name, resp, " once the trial is confirmed")
	if noConfirm {
		e.say("%s", EndTrialHint(n.name))
		return nil
	}
	// The delivery's connection survives what the config changes, as established connections do
	// through a firewall; only a new one proves the node reachable.
	conn.Close()
	return e.ConfirmTrial(ctx, n.name, d.Version, d.Running, deadline, false)
}

// failedTrial explains a failed delivery of config version on trial, which replaces previous until
// deadline. The engine never confirms such a config: if the node still holds the trial, the error
// names the commands that end it; if no answer came, it waits for the node to roll back, since the
// node may have applied it. The status is read on conn, or on a new connection when conn fails.
func (e *Engine) failedTrial(ctx context.Context, conn *client.Conn, name, version, previous string, deadline time.Time, err error) error {
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("%w; %s may run config %s on trial until %s; %s", err, name, version, deadline.UTC().Format(time.RFC3339), EndTrialHint(name))
	case !client.FromNode(err):
		conn.Close()
		return e.trialRolledBack(ctx, name, version, previous, deadline, fmt.Errorf("%s: config %s was not confirmed within its trial: the answer to its delivery did not come: %w", name, version, err))
	}
	err = flavor.Named(name, err)
	st, serr := conn.Status(ctx, &nodev1.StatusRequest{})
	if serr != nil {
		if c, derr := e.Dial(ctx, name); derr == nil {
			st, serr = c.Status(ctx, &nodev1.StatusRequest{})
			c.Close()
		}
	}
	if serr == nil && st.Trial.GetVersion() == version {
		return fmt.Errorf("%w; %s", err, EndTrialHint(name))
	}
	return err
}

// writeSecond prints the staged or pending config a delivery to name's running image also wrote,
// or with when, such as " once the trial is confirmed", will write.
func (e *Engine) writeSecond(name string, resp *nodev1.ApplyConfigResponse, when string) {
	if s := resp.GetStaged(); s != nil {
		e.say("%s boots config %s with its staged image too%s", name, s.GetVersion(), when)
	}
	if p := resp.GetPending(); p != nil {
		e.say("%s holds config %s pending%s, unchecked, in place of its pending config; the next upgrade checks it against its image", name, p.GetVersion(), when)
	}
}

// EndTrialHint names the commands that end the node's open trial.
func EndTrialHint(name string) string {
	return fmt.Sprintf("chalkctl config confirm %s keeps it; chalkctl config rollback %s rolls it back now", name, name)
}

// ConfirmTrial confirms the trial of config version on the node called name, which otherwise rolls
// back to previous, over a new connection per attempt, so a confirmation proves a client still
// reaches the node; the node confirms only once healthy. Each attempt is dispatched first. Attempts end at deadline, the run's
// reckoning of the node's own, which falls after it; then the node rolls back by itself and is
// waited for. With late, the deadline has passed and the node still lets a confirmation end the
// trial: attempts end after TrialEnd, and nothing rolls back when they fail. An answer that asking
// again does not change ends the attempts at once.
func (e *Engine) ConfirmTrial(ctx context.Context, name, version, previous string, deadline time.Time, late bool) error {
	until := deadline
	if late {
		until = time.Now().Add(e.trialEnd())
	}
	// The flavors find first that the node serves their clusters with the config, as a control
	// plane's components run the images it names. A config they do not find so is rolled back now,
	// as the node would roll it back at the deadline.
	if err := e.waitDelivered(ctx, name, until); err != nil {
		failure := &flavor.NodeError{Node: name, Err: fmt.Errorf("config %s was not confirmed within its trial: %w", version, flavor.Unnamed(name, err))}
		switch {
		case ctx.Err() != nil:
			return &flavor.NodeError{Node: name, Err: fmt.Errorf("%w; %s runs config %s on trial; %s", err, name, version, EndTrialHint(name)), Named: true}
		case late:
			return failure
		}
		return e.rollbackTrial(ctx, name, version, previous, deadline, failure)
	}
	e.say("%s: waiting for a new connection and the node's health to confirm config %s", name, version)
	var (
		last     error
		warnings []string
	)
	permanent := false
	err := poll.Until(ctx, "", time.Until(until), e.poll(), func(ctx context.Context) error {
		if err := e.dispatch(ctx, e.runNode(name), Confirming, "ensure-confirmed", &Expect{Version: version}); err != nil {
			if ctx.Err() != nil {
				return err
			}
			permanent = true
			return poll.Permanent{Err: err}
		}
		var err error
		warnings, err = e.confirmOnce(ctx, name, version, time.Until(until))
		if err != nil && (last == nil || !cutShort(err)) {
			last = err
		}
		switch connect.CodeOf(err) {
		// UNAVAILABLE is an unhealthy node, a trial that changed while the node checked its
		// health or a node not reached, which may all pass. FAILED_PRECONDITION includes a trial
		// record the node cannot read, which only a rollback removes, and INTERNAL a failure
		// asking again does not mend.
		case connect.CodeFailedPrecondition, connect.CodeInvalidArgument, connect.CodePermissionDenied, connect.CodeUnauthenticated, connect.CodeInternal:
			permanent = true
			return poll.Permanent{Err: err}
		}
		return err
	})
	switch {
	case err == nil:
		e.say("%s keeps config %s: the trial is confirmed", name, version)
		for _, w := range warnings {
			e.warn("%s: %s", name, w)
		}
		return nil
	// Interrupted, the run leaves the trial open.
	case ctx.Err() != nil && late:
		return &flavor.NodeError{Node: name, Err: fmt.Errorf("%w; %s runs config %s on trial; %s", err, name, version, EndTrialHint(name)), Named: true}
	case ctx.Err() != nil:
		return &flavor.NodeError{Node: name, Err: fmt.Errorf("%w; %s runs config %s on trial until %s; %s", err, name, version, deadline.UTC().Format(time.RFC3339), EndTrialHint(name)), Named: true}
	}
	failure := &flavor.NodeError{Node: name, Err: fmt.Errorf("config %s was not confirmed within its trial: %w", version, cmp.Or(last, err))}
	switch {
	// A record the node cannot read names its remedy, which neither the deadline nor a
	// confirmation changes.
	case late, unreadableTrial(cmp.Or(last, err)):
		return failure
	case permanent:
		return fmt.Errorf("%w; it rolls back at %s unless confirmed; %s", failure, deadline.UTC().Format(time.RFC3339), EndTrialHint(name))
	}
	return e.trialRolledBack(ctx, name, version, previous, deadline, failure)
}

// unreadableTrial reports whether err is the node's refusal of a trial whose record it cannot
// read.
func unreadableTrial(err error) bool {
	return client.IsReason(err, reason.TrialRecordUnreadable)
}

// confirmOnce asks the node to confirm the trial over a new connection, for at most timeout, and
// returns the warnings of a confirmation that went through: what the node could not write of what
// the trial held back, its staged image's slot or its pending config.
func (e *Engine) confirmOnce(ctx context.Context, name, version string, timeout time.Duration) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := e.Dial(ctx, name)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	resp, err := conn.ConfirmConfig(ctx, &nodev1.ConfirmConfigRequest{Version: version})
	if err != nil {
		e.noteFenced(err)
		return nil, err
	}
	return resp.Warnings, nil
}

// trialRolledBack waits over new connections, until TrialEnd after the deadline, for the node to
// end the trial the run could not confirm, says how it ended and returns failure. A node that kept
// the config, as when a confirmation's answer came too late, ends it confirmed and returns nil.
// For an unreadable trial record it names the rollback that removes it.
func (e *Engine) trialRolledBack(ctx context.Context, name, version, previous string, deadline time.Time, failure error) error {
	until := deadline.Add(e.trialEnd())
	var st *nodev1.StatusResponse
	unreadable := ""
	err := poll.Until(ctx, "", time.Until(until), e.poll(), func(ctx context.Context) error {
		ctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		conn, err := e.Dial(ctx, name)
		if err != nil {
			return err
		}
		defer conn.Close()
		resp, err := conn.Status(ctx, &nodev1.StatusRequest{})
		if err != nil {
			return err
		}
		// A record the node cannot read tells neither a confirmation nor a rollback, and holds
		// back every change until a rollback removes it.
		if e := resp.TrialError; e != "" {
			unreadable = e
			return nil
		}
		if tr := resp.Trial; tr != nil {
			if tr.Error != "" {
				return fmt.Errorf("its trial of config %s is still open: an attempt to roll the config back failed: %s", tr.Version, tr.Error)
			}
			return fmt.Errorf("its trial of config %s is still open", tr.Version)
		}
		st = resp
		return nil
	})
	switch {
	// Interrupted, the run leaves the trial open.
	case ctx.Err() != nil:
		return fmt.Errorf("%w; %s may run config %s on trial until %s; %s", failure, name, version, deadline.UTC().Format(time.RFC3339), EndTrialHint(name))
	case err != nil:
		return fmt.Errorf("%w; the node did not answer after the deadline either: %v; chalkctl status %s shows where it stands", failure, err, name)
	case unreadable != "":
		return fmt.Errorf("%w; the record of its trial cannot be read: %s; chalkctl config rollback %s restores the previous config", failure, unreadable, name)
	case st.ConfigVersion == version:
		e.say("%s keeps config %s: the trial is confirmed", name, version)
		return nil
	case st.ConfigVersion == previous && time.Now().Before(deadline):
		e.say("%s runs config %s from before the trial", name, previous)
		return &TrialRolledBackError{Err: failure}
	case st.ConfigVersion == previous:
		e.say("%s rolled back to config %s at the trial's deadline", name, previous)
		return &TrialRolledBackError{Err: failure}
	default:
		e.say("%s runs config %s", name, cmp.Or(st.ConfigVersion, "none"))
	}
	return failure
}

// rollbackTrial rolls the node's config on trial back to config previous at once, after failure,
// rather than at the trial's deadline, once it is dispatched. When the rollback fails, it waits for
// the node to roll the config back by itself, as trialRolledBack does.
func (e *Engine) rollbackTrial(ctx context.Context, name, version, previous string, deadline time.Time, failure error) error {
	err := e.dispatch(ctx, e.runNode(name), Trial, "rollback-trial", &Expect{Version: previous})
	if err == nil {
		// The rollback is of no use after the wait for the node's own: it ends with it.
		rctx, cancel := context.WithDeadline(ctx, deadline.Add(e.trialEnd()))
		defer cancel()
		err = e.call(rctx, name, func(conn *client.Conn) error {
			_, err := conn.RollbackConfig(client.Unbounded(rctx), &nodev1.RollbackConfigRequest{Version: previous})
			return err
		})
	}
	if _, fenced := Fenced(err); fenced {
		// The newer executor owns the node and its trial.
		return err
	}
	if err != nil {
		// The node refuses the rollback once it ended the trial itself, as at its deadline, which
		// comes as the run's own reckoning of it does: trialRolledBack finds the trial ended and
		// says how.
		if !e.trialEnded(ctx, name, version, deadline) {
			e.warn("rolling config %s back failed: %v; waiting for the trial's deadline", version, err)
		}
		return e.trialRolledBack(ctx, name, version, previous, deadline, failure)
	}
	e.say("%s runs config %s again: config %s was rolled back", name, previous, version)
	return &TrialRolledBackError{Err: failure}
}

// trialEnded reports whether the node no longer holds the trial of config version, asked once
// over a new connection until TrialEnd after the deadline.
func (e *Engine) trialEnded(ctx context.Context, name, version string, deadline time.Time) bool {
	ctx, cancel := context.WithDeadline(ctx, deadline.Add(e.trialEnd()))
	defer cancel()
	var st *nodev1.StatusResponse
	err := e.call(ctx, name, func(conn *client.Conn) error {
		var err error
		st, err = conn.Status(ctx, &nodev1.StatusRequest{})
		return err
	})
	return err == nil && st.TrialError == "" && st.Trial.GetVersion() != version
}

// TrialRolledBackError is the error of a delivery whose trial nothing confirmed, and which the node
// or the run rolled back: the node runs the config from before the trial again. A run that ends
// with it alone is RolledBack, which leaves nothing to resume.
type TrialRolledBackError struct{ Err error }

func (e *TrialRolledBackError) Error() string { return e.Err.Error() }
func (e *TrialRolledBackError) Unwrap() error { return e.Err }

// waitDelivered waits until until for the delivered gates of the node's flavor to find it serving
// its cluster with its config, reading the node's flavor again over a new connection on each
// attempt, so a node whose config restarts its network is asked again.
func (e *Engine) waitDelivered(ctx context.Context, name string, until time.Time) error {
	if e.policies == nil {
		e.buildPolicies()
	}
	if n := e.nodes[name]; n != nil {
		e.expectFrom(n, Delivered)
	}
	said := false
	var last error
	err := poll.Until(ctx, "", time.Until(until), e.poll(), func(ctx context.Context) error {
		// An attempt ends with the wait, so a flavor whose service does not answer holds the trial
		// no longer than its deadline.
		ctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		var fl string
		err := e.call(ctx, name, func(conn *client.Conn) error {
			info, err := conn.Info(ctx, &nodev1.InfoRequest{})
			fl = info.GetFlavor()
			return err
		})
		var n *node
		if err == nil {
			n, err = e.deliveredNode(ctx, name, fl)
		}
		if err == nil {
			err = e.delivered(ctx, n, &said)
		}
		if err != nil && (last == nil || !cutShort(err)) {
			last = err
		}
		return err
	})
	if err != nil && ctx.Err() == nil {
		return cmp.Or(last, err)
	}
	return err
}

// cutShort reports whether err is an attempt the deadline cut short, a node's answer or the
// client's own context error, which says less than the attempt before it.
func cutShort(err error) bool {
	return connect.CodeOf(err) == connect.CodeDeadlineExceeded || errors.Is(err, context.DeadlineExceeded)
}

// deliveredNode is the node called name, of the flavor fl, as its delivered gates see it: with
// the role the plan read, or, when it read none and a gate runs only for some roles, the role its
// flavor reads of it, or a descriptor names over the node read again.
func (e *Engine) deliveredNode(ctx context.Context, name, fl string) (*node, error) {
	// A confirmation without a plan follows the descriptor the node runs.
	if e.policies[fl] == nil && e.req.Kind == "" && fl != "" {
		if err := e.followRunning(ctx, name, fl); err != nil {
			return nil, err
		}
	}
	n := &node{name: name, flavor: fl, policy: e.policies[fl]}
	if n.policy == nil {
		return n, nil
	}
	// A descriptor's role and gates read the node as it runs the config: it is read again first,
	// on each attempt.
	d, described := n.policy.(*descriptorPolicy)
	if described {
		if _, err := e.Observe(ctx, name, true); err != nil {
			return nil, err
		}
	}
	if planned := e.nodes[name]; planned != nil && planned.flavor == fl && planned.policy != nil {
		n.role = planned.role
		return n, nil
	}
	if described {
		role, err := d.role(name)
		n.role = role
		return n, err
	}
	if !slices.ContainsFunc(n.policy.Phase(Delivered).Gates, func(h Hook) bool { return h.When != nil || h.Applies != nil }) {
		return n, nil
	}
	err := e.call(ctx, name, func(conn *client.Conn) error {
		var err error
		n.role, _, err = e.readRole(ctx, conn, fl)
		return err
	})
	return n, err
}

// followRunning has a confirmation without a plan follow the descriptor the node called name, of
// the flavor fl, runs, over every node of the cluster, as the run that delivered its config did;
// nothing for a node whose image carries none.
func (e *Engine) followRunning(ctx context.Context, name, fl string) error {
	o, err := e.Observe(ctx, name, true)
	if err != nil || o.Bundle == nil || o.Bundle.Descriptor == nil {
		return err
	}
	c, err := e.compiled(o.Bundle)
	if err != nil {
		return err
	}
	if len(c.Bundle.Descriptor.Flags) > 0 && e.flagsOf == "" {
		e.say("%s: no run record names its trial; the %s descriptor's flags take their defaults", name, fl)
	}
	e.policies[fl] = newDescriptorPolicy(e, fl, c)
	e.req.All = e.Nodes.Cluster().NodeNames()
	return e.observeAll(ctx)
}

// ConfirmFlags has a confirmation without a plan evaluate the gates of the descriptor the node
// runs with set, the descriptor flags that the run called run set when it delivered the trial, as
// TrialFlags reads them from its record. Without it, the flags take their defaults.
func (e *Engine) ConfirmFlags(run string, set Options) {
	e.flagsOf, e.req.Set = run, set
}

// TrialFlags are the descriptor flags the run of rec set when it delivered the node called name
// the config of the trial tr; false when rec is no record of the run that left that trial.
func TrialFlags(rec *Record, name string, tr *nodev1.ConfigTrial) (Options, bool) {
	if trialNode(rec, name, tr) == nil {
		return nil, false
	}
	return rec.Inputs.Set, true
}

// trialNode is the record in rec of the node called name when rec's run left it the trial tr: of
// tr's config, from the config before tr when the record has it; nil otherwise.
func trialNode(rec *Record, name string, tr *nodev1.ConfigTrial) *NodeRecord {
	if rec == nil {
		return nil
	}
	nr := resumedNode(rec, name)
	if nr == nil || runTrial(nr) != tr.GetVersion() || nr.Trial != nil && nr.Trial.Previous != tr.GetPreviousVersion() {
		return nil
	}
	return nr
}

// EndTrial records in rec how the trial tr on the node called name ended after its run left it
// open, as config confirm and config rollback end it: confirmed, the node is Done; rolled back, it
// is Pending, as before the delivery, and a run that succeeded with the trial open is RolledBack.
// It reports whether rec is the record of the run that left that trial, and so changed.
func EndTrial(rec *Record, name string, tr *nodev1.ConfigTrial, confirmed bool) bool {
	nr := trialNode(rec, name, tr)
	if nr == nil || nr.State == Done {
		return false
	}
	nr.Step = ""
	if confirmed {
		nr.State, nr.Error = Done, ""
	} else {
		nr.State, nr.Trial, nr.Expect = Pending, nil, nil
		if rec.State == Succeeded {
			rec.State = RolledBack
		}
	}
	rec.Updated = time.Now().UTC()
	return true
}

// delivered runs the delivered gates of the node's policy that apply to its role; none without
// them. It says once, through said, that the run waits for them.
func (e *Engine) delivered(ctx context.Context, n *node, said *bool) error {
	if n.policy == nil || len(n.policy.Phase(Delivered).Gates) == 0 {
		return nil
	}
	if !*said {
		e.say("%s: waiting for %s to serve with the config", n.name, n.flavor)
		*said = true
	}
	for _, h := range n.policy.Phase(Delivered).Gates {
		if ok, err := e.applies(ctx, n, Delivered, h); err != nil || !ok {
			if err != nil {
				return err
			}
			continue
		}
		if err := h.Run(ctx, e.execFor(n, Delivered, h), n.name); err != nil {
			return err
		}
	}
	return nil
}
