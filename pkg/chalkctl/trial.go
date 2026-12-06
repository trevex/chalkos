package chalkctl

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// minTrial and maxTrial bound --try. A shorter trial ends before the restarts and the health
// check a confirmation waits for, and the node refuses a longer one. Tests lower minTrial.
var minTrial = 10 * time.Second

const maxTrial = 24 * time.Hour

// trialEnd is how long chalkctl waits after a trial's deadline for the node to answer with the
// trial ended, and how long it tries to confirm a trial past its deadline whose rollback failed.
var trialEnd = 2 * time.Minute

func (a *app) confirmConfigCommand() *cobra.Command {
	// The node keeps the config on trial, so no fleet documents needs to give it.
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
		return engine.TrialOpen(t.name, st)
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
	e := a.engine(t.nodes, nil, &printer{w: a.stdout})
	// A descriptor's delivered gates take the flags the run that delivered the trial set.
	rec, _, err := a.readRecord(n.NodeFlags, runsName(t.nodes.cluster))
	if err != nil {
		return err
	}
	if set, ok := engine.TrialFlags(rec, t.name, tr); ok {
		e.ConfirmFlags(rec.ID, set)
	}
	return e.ConfirmTrial(ctx, t.name, tr.Version, tr.PreviousVersion, deadline, !time.Now().Before(deadline))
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
