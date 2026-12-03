package chalkctl

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/poll"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/statusview"
)

// minTrial and maxTrial bound --try. A shorter trial ends before the restarts and the health
// check a confirmation waits for, and the node refuses a longer one. Tests lower minTrial.
var minTrial = 10 * time.Second

const maxTrial = 24 * time.Hour

// trialEnd is how long chalkctl waits after a trial's deadline for the node to answer with the
// trial ended, and how long it tries to confirm a trial past its deadline whose rollback failed.
var trialEnd = 2 * time.Minute

// confirmTrial confirms the trial of config version, which otherwise rolls back to previous, over a
// new connection per attempt, so a confirmation proves a client still reaches the node; the node
// confirms only once healthy. Attempts end at deadline, chalkctl's reckoning of the node's own,
// which falls after it; then the node rolls back by itself and is waited for. With late, the
// deadline has passed and the node still lets a confirmation end the trial: attempts end after
// trialEnd, and nothing rolls back when they fail. An answer that asking again does not change ends
// the attempts at once.
func (a *app) confirmTrial(ctx context.Context, t *target, version, previous string, deadline time.Time, late bool) error {
	until := deadline
	if late {
		until = time.Now().Add(trialEnd)
	}
	// The flavors find first that the node serves their clusters with the config, as a control
	// plane's components run the images it names. A config they do not find so is rolled back now,
	// as the node would roll it back at the deadline.
	if err := a.waitDelivered(ctx, t, until); err != nil {
		failure := &flavor.NodeError{Node: t.name, Err: fmt.Errorf("config %s was not confirmed within its trial: %w", version, flavor.Unnamed(t.name, err))}
		switch {
		case ctx.Err() != nil:
			return &flavor.NodeError{Node: t.name, Err: fmt.Errorf("%w; %s runs config %s on trial; %s", err, t.name, version, endTrialHint(t.name)), Named: true}
		case late:
			return failure
		}
		return a.rollbackTrial(ctx, t, version, previous, deadline, failure)
	}
	fmt.Fprintf(a.stdout, "%s: waiting for a new connection and the node's health to confirm config %s\n", t.name, version)
	var (
		last     error
		warnings []string
	)
	permanent := false
	err := poll.Until(ctx, "", time.Until(until), a.poll(), func(ctx context.Context) error {
		var err error
		warnings, err = confirmOnce(ctx, t, version, time.Until(until))
		// An attempt the deadline cut short says less than the one before it.
		if err != nil && (last == nil || connect.CodeOf(err) != connect.CodeDeadlineExceeded) {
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
		fmt.Fprintf(a.stdout, "%s keeps config %s: the trial is confirmed\n", t.name, version)
		a.warnDelivery(t.name, &nodev1.ApplyConfigResponse{Warnings: warnings})
		return nil
	// Interrupted, chalkctl leaves the trial open.
	case ctx.Err() != nil && late:
		return &flavor.NodeError{Node: t.name, Err: fmt.Errorf("%w; %s runs config %s on trial; %s", err, t.name, version, endTrialHint(t.name)), Named: true}
	case ctx.Err() != nil:
		return &flavor.NodeError{Node: t.name, Err: fmt.Errorf("%w; %s runs config %s on trial until %s; %s", err, t.name, version, deadline.UTC().Format(time.RFC3339), endTrialHint(t.name)), Named: true}
	}
	failure := &flavor.NodeError{Node: t.name, Err: fmt.Errorf("config %s was not confirmed within its trial: %w", version, cmp.Or(last, err))}
	switch {
	// A record the node cannot read names its remedy, which neither the deadline nor a
	// confirmation changes.
	case late, unreadableTrial(cmp.Or(last, err)):
		return failure
	case permanent:
		return fmt.Errorf("%w; it rolls back at %s unless confirmed; %s", failure, deadline.UTC().Format(time.RFC3339), endTrialHint(t.name))
	}
	return a.trialRolledBack(ctx, t, version, previous, deadline, failure)
}

// unreadableTrial reports whether err is the node's refusal of a trial whose record it cannot
// read.
func unreadableTrial(err error) bool {
	return client.IsReason(err, reason.TrialRecordUnreadable)
}

// confirmOnce asks the node to confirm the trial over a new connection, for at most timeout, and
// returns the warnings of a confirmation that went through: what the node could not write of what
// the trial held back, its staged image's slot or its pending config.
func confirmOnce(ctx context.Context, t *target, version string, timeout time.Duration) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := dialInstalled(t)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	resp, err := conn.ConfirmConfig(ctx, &nodev1.ConfirmConfigRequest{Version: version})
	if err != nil {
		return nil, err
	}
	return resp.Warnings, nil
}

// trialRolledBack waits over new connections, until trialEnd after the deadline, for the node to
// end the trial chalkctl could not confirm, says how it ended and returns failure. A node that kept
// the config, as when a confirmation's answer came too late, ends it confirmed and returns nil. For
// an unreadable trial record chalkctl names the rollback that removes it.
func (a *app) trialRolledBack(ctx context.Context, t *target, version, previous string, deadline time.Time, failure error) error {
	until := deadline.Add(trialEnd)
	var st *nodev1.StatusResponse
	unreadable := ""
	err := poll.Until(ctx, "", time.Until(until), a.poll(), func(ctx context.Context) error {
		ctx, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		conn, err := dialInstalled(t)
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
	// Interrupted, chalkctl leaves the trial open.
	case ctx.Err() != nil:
		return fmt.Errorf("%w; %s may run config %s on trial until %s; %s", failure, t.name, version, deadline.UTC().Format(time.RFC3339), endTrialHint(t.name))
	case err != nil:
		return fmt.Errorf("%w; the node did not answer after the deadline either: %v; chalkctl status %s shows where it stands", failure, err, t.name)
	case unreadable != "":
		return fmt.Errorf("%w; the record of its trial cannot be read: %s; chalkctl config rollback %s restores the previous config", failure, unreadable, t.name)
	case st.ConfigVersion == version:
		fmt.Fprintf(a.stdout, "%s keeps config %s: the trial is confirmed\n", t.name, version)
		return nil
	case st.ConfigVersion == previous && time.Now().Before(deadline):
		fmt.Fprintf(a.stdout, "%s runs config %s from before the trial\n", t.name, previous)
	case st.ConfigVersion == previous:
		fmt.Fprintf(a.stdout, "%s rolled back to config %s at the trial's deadline\n", t.name, previous)
	default:
		fmt.Fprintf(a.stdout, "%s runs config %s\n", t.name, cmp.Or(st.ConfigVersion, "none"))
	}
	return failure
}

func (a *app) confirmConfigCommand() *cobra.Command {
	// The node keeps the config on trial, so no inventory needs to give it.
	var n nodeFlags
	cmd := a.command(&cobra.Command{
		Use:         "confirm <node>",
		Short:       "Confirm a node's config on trial",
		Long:        confirmConfigLong,
		Example:     confirmConfigExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.confirmConfig(ctx, n, pos[0]) })
	n.Register(cmd.Flags())
	n.RegisterRuns(cmd.Flags())
	return cmd
}

// confirmConfig confirms the node's open trial, as config apply --try does without --no-confirm.
func (a *app) confirmConfig(ctx context.Context, n nodeFlags, name string) error {
	t, err := a.target(ctx, n, name)
	if err != nil {
		return err
	}
	st, err := nodeStatus(ctx, t)
	if err != nil {
		return err
	}
	if st.TrialError != "" {
		return trialOpen(t.name, st)
	}
	tr := st.Trial
	if tr == nil {
		return fmt.Errorf("%s has no open trial to confirm; it runs config %s", t.name, cmp.Or(st.ConfigVersion, "none"))
	}
	ctx, fz, err := a.oneOff(ctx, t.nodes, n.NodeFlags, "config confirm", t.name)
	if err != nil {
		return err
	}
	defer fz.Close()
	deadline := tr.Deadline.AsTime()
	return a.confirmTrial(ctx, t, tr.Version, tr.PreviousVersion, deadline, !time.Now().Before(deadline))
}

// trialHold says what of the status st holds back changes to a node, as the node refuses them: an
// unreadable trial record, which holds back every change but a rollback, or else tr, an open
// trial. A trial whose node runs the config from before it again, after a failed rollback at the
// deadline, holds nothing back: the node finishes that rollback first.
func trialHold(st *nodev1.StatusResponse) (tr *nodev1.ConfigTrial, unreadable bool) {
	if st.GetTrialError() != "" {
		return nil, true
	}
	if tr = st.GetTrial(); tr == nil || st.GetConfigVersion() == tr.PreviousVersion {
		return nil, false
	}
	return tr, false
}

// trialOpen refuses a change to a node that trialHold holds back, which the node refuses too.
func trialOpen(name string, st *nodev1.StatusResponse) error {
	tr, unreadable := trialHold(st)
	if unreadable {
		return &flavor.NodeError{Node: name, Err: fmt.Errorf("%s: the record of a config's trial cannot be read: %s; other changes are refused until chalkctl config rollback %s restores the previous config", name, st.GetTrialError(), name), Named: true}
	}
	if tr == nil {
		return nil
	}
	return &flavor.NodeError{Node: name, Err: fmt.Errorf("%s runs config %s on trial until %s; confirm it with chalkctl config confirm %s, or roll it back with chalkctl config rollback %s, first",
		name, tr.Version, statusview.DeadlineOf(tr), name, name), Named: true}
}

// failedUnitsWarning names the node's failed units that the trial does not leave out, which keep
// its health check from passing; "" without any. Status lists units the boot's check leaves out
// too, so this warns rather than refuses.
func failedUnitsWarning(failed, ignore []string) string {
	var left []string
	for _, u := range failed {
		if !slices.Contains(ignore, u) {
			left = append(left, u)
		}
	}
	if len(left) == 0 {
		return ""
	}
	return "units failed already: " + strings.Join(left, ", ") + "; the trial rolls back at its deadline unless they recover, the image ignores them or --ignore-unit leaves them out"
}
