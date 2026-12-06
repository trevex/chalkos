package chalkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// standing says where a run stands: its state and, unless every node is done or untouched, the
// first node of its waves that is not, with its step, as "failed at w1: ensure-activated".
func standing(rec *engine.Record) string {
	state := strings.ToLower(string(rec.State))
	if rec.State == engine.FencedOut && rec.Reason != "" {
		state += " by " + rec.Reason
	}
	for _, st := range rec.Plan {
		for _, wave := range st.Waves {
			for _, name := range wave {
				if nr := st.Nodes[name]; nr != nil && nr.State != engine.Done && nr.State != engine.Pending {
					return fmt.Sprintf("%s at %s: %s", state, name, cmp.Or(nr.Step, strings.ToLower(string(nr.State))))
				}
			}
		}
	}
	return state
}

// where says what a run is and where it stands, as "upgrade, failed at w1: ensure-activated".
func where(rec *engine.Record) string { return string(rec.Kind) + ", " + standing(rec) }

// unfinished reports whether rec is a run that neither succeeded nor stopped where --until asked
// it to, which status names and a new run says it replaces.
func unfinished(rec *engine.Record) bool {
	return rec.Unfinished() && (rec.State != engine.Stopped || rec.Reason != "until")
}

// runEnded is the error a run of e ends with, err, with the line that names its record when the
// run failed or stopped: the command that resumes it, or, for a run that used a flag its record
// does not keep, its own command, which plans afresh from what the nodes report, and the runs
// describe that shows its trail. A run a stop request stopped at a safe point says how to resume
// it; one stopped at once also says what it left open. A run another one took over ends with err
// as a fencedRun, which fencedOut names the record of; one that never started with err alone.
func (a *app) runEnded(err error, e *engine.Engine, s nodeSet, f flavor.NodeFlags, what string) error {
	if err == nil {
		return nil
	}
	rec := e.Record()
	describe := describeCommand(runsName(s.cluster), f)
	if _, fenced := engine.Fenced(err); fenced && rec != nil {
		return fencedRun{err: err, describe: describe}
	}
	if rec == nil {
		return err
	}
	if stopped, ok := errors.AsType[*engine.StoppedError](err); ok {
		if len(rec.Inputs.Flags) > 0 {
			return &cli.Exit{Status: 1, Err: fmt.Errorf("%w; it used %s, which --resume does not keep; continue with: %s", stopped, strings.Join(rec.Inputs.Flags, " and "), rec.Inputs.Command)}
		}
		return &cli.Exit{Status: 1, Err: fmt.Errorf("%w; resume with: %s", stopped, resumeCommand(what, f))}
	}
	if paused, ok := errors.AsType[*engine.PausedError](err); ok {
		if len(rec.Inputs.Flags) > 0 {
			return &cli.Exit{Status: 1, Err: fmt.Errorf("%w; it used %s, which --resume does not keep; continue with: %s", paused, strings.Join(rec.Inputs.Flags, " and "), rec.Inputs.Command)}
		}
		return &cli.Exit{Status: 1, Err: fmt.Errorf("%w; resume with: %s", paused, resumeCommand(what, f))}
	}
	// A trial that was rolled back leaves the nodes on the config from before, and nothing to
	// resume.
	if rec.State == engine.RolledBack {
		return &cli.Exit{Status: 1, Err: err}
	}
	errs := []error{err}
	if rec.State == engine.Stopped && rec.Reason == "requested" && len(rec.Open) > 0 {
		errs = append(errs, fmt.Errorf("stopped now; open on %s", strings.Join(rec.Open, "; ")))
	}
	if len(rec.Inputs.Flags) > 0 {
		errs = append(errs, fmt.Errorf("run %s %s; it used %s, which --resume does not keep, so %s continues it; %s shows its trail", rec.ID, standing(rec), strings.Join(rec.Inputs.Flags, " and "), rec.Inputs.Command, describe))
	} else {
		errs = append(errs, fmt.Errorf("run %s %s; %s continues it, %s shows its trail", rec.ID, standing(rec), resumeCommand(what, f), describe))
	}
	return &cli.Exit{Status: 1, Err: errors.Join(errs...)}
}

// fencedRun is the error of an engine run another run took over; describe is the runs describe
// that shows its record.
type fencedRun struct {
	err      error
	describe string
}

func (f fencedRun) Error() string { return f.err.Error() }
func (f fencedRun) Unwrap() error { return f.err }

// resumeCommand is the command line that resumes the run chalkctl <what> ran with the flags f:
// with the fleet documents, cluster, credentials and run directory f names, so it finds the run's
// record, and the addresses given, so it reaches a node the fleet documents do not address.
func resumeCommand(what string, f flavor.NodeFlags) string {
	pairs := []string{"--fleet", f.Fleet, "--cluster", f.Cluster, "--secrets", f.Secrets.Path, "--config", f.Config, "--runs-dir", f.RunsDir}
	for _, v := range f.Address.Values() {
		pairs = append(pairs, "--address", v)
	}
	return withFlags("chalkctl "+what+" --resume", pairs)
}

// describeCommand is the runs describe that shows the record of the cluster's run a command ran
// with the flags f: with the secrets file and run directory f names, so it finds the record.
func describeCommand(cluster string, f flavor.NodeFlags) string {
	return withFlags("chalkctl runs describe --cluster "+shellWord(cluster), []string{"--secrets", f.Secrets.Path, "--runs-dir", f.RunsDir})
}

// withFlags is cmd with each flag of pairs, a name and its value, whose value is not empty.
func withFlags(cmd string, pairs []string) string {
	words := []string{cmd}
	for pair := range slices.Chunk(pairs, 2) {
		if pair[1] != "" {
			words = append(words, pair[0], shellWord(pair[1]))
		}
	}
	return strings.Join(words, " ")
}

// plainWord matches a word a shell takes as it is.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// shellWord is s quoted for a shell, unless it needs no quotes.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// kindCommands are the chalkctl commands that run each kind of run, as messages name them.
var kindCommands = map[engine.Kind]string{
	engine.KindUpgrade:  "upgrade",
	engine.KindRollback: "upgrade --rollback",
	engine.KindReboot:   "node reboot",
	engine.KindDeliver:  "config apply",
}

// resumable takes the run lock of the cluster s reaches for chalkctl <what> --resume and loads the
// unfinished run it continues, which must be of one of kinds. It refuses the flags of refused that
// changed says were given, as they would change the run's recorded inputs. The caller closes the
// store once the run ended.
func (a *app) resumable(s nodeSet, f flavor.NodeFlags, what string, kinds []engine.Kind, changed func(string) bool, refused ...string) (*engine.FileStore, *engine.Record, error) {
	store, err := a.openRun(s, f, what+" --resume")
	if err != nil {
		return nil, nil, err
	}
	rec, err := a.resumed(store, s, what, kinds, changed, refused)
	if err != nil {
		store.Close()
		return nil, nil, err
	}
	return store, rec, nil
}

// resumed is the run resumable continues, which store keeps.
func (a *app) resumed(store *engine.FileStore, s nodeSet, what string, kinds []engine.Kind, changed func(string) bool, refused []string) (*engine.Record, error) {
	name := runsName(s.cluster)
	path := filepath.Join(store.Dir(), name+".json")
	rec, _, err := store.Load(context.Background())
	switch {
	case err != nil:
		return nil, err
	case rec == nil || rec.ID == "":
		return nil, fmt.Errorf("no run of %s in %s", name, path)
	case !rec.Unfinished():
		return nil, fmt.Errorf("no unfinished run of %s in %s; the last one, %s, succeeded", name, path, rec.ID)
	case !slices.Contains(kinds, rec.Kind):
		return nil, fmt.Errorf("the unfinished run %s of %s is chalkctl %s's, which chalkctl %s --resume does not continue", rec.ID, name, kindCommands[rec.Kind], what)
	case !unfinished(rec):
		// The run went as far as it was asked to, as status and a new run see it.
		confirm := ""
		if rec.Kind == engine.KindDeliver {
			confirm = "chalkctl config confirm keeps a trial it left open, and "
		}
		return nil, fmt.Errorf("run %s stopped at its --until; %schalkctl %s without --resume takes the nodes on", rec.ID, confirm, kindCommands[rec.Kind])
	case len(rec.Inputs.Flags) > 0:
		return nil, fmt.Errorf("run %s used %s; rerun it without --resume", rec.ID, strings.Join(rec.Inputs.Flags, " and "))
	}
	for _, flag := range refused {
		if !changed(flag) {
			continue
		}
		if images := recordedImages(rec); flag == "image" && images != "" {
			return nil, fmt.Errorf("--resume continues %s with the image it recorded (%s); --image goes without it", rec.ID, images)
		}
		return nil, fmt.Errorf("--resume continues %s with the inputs it recorded; --%s goes without it", rec.ID, flag)
	}
	return rec, nil
}

// recordedImages names the images a run recorded.
func recordedImages(rec *engine.Record) string {
	return strings.Join(slices.Sorted(maps.Keys(rec.Inputs.Images)), ", ")
}

// recordedTimeout is the run's recorded --timeout, or timeout when the command gives --timeout or
// the record holds none.
func recordedTimeout(rec *engine.Record, changed func(string) bool, timeout time.Duration) time.Duration {
	if changed("timeout") {
		return timeout
	}
	if d, err := time.ParseDuration(rec.Inputs.Timeout); err == nil {
		return d
	}
	return timeout
}

// sameNodes refuses nodes a command names for --resume that are not those the run recorded, in
// their order.
func sameNodes(rec *engine.Record, what string, named []string) error {
	if slices.Equal(named, rec.Inputs.Nodes) {
		return nil
	}
	return cli.Usagef("--resume continues %s, which ran chalkctl %s %s; name the same nodes", rec.ID, what, strings.Join(rec.Inputs.Nodes, " "))
}

type runsDescribeFlags struct {
	node   nodeFlags
	output flavor.Output
}

func (a *app) runsCommand() *cobra.Command {
	runs := cli.Group(&cobra.Command{Use: "runs", Short: "Show the record of a cluster's last run", Long: runsLong, Example: runsExample})
	runs.AddCommand(a.runsDescribeCommand())
	return runs
}

func (a *app) runsDescribeCommand() *cobra.Command {
	var f runsDescribeFlags
	cmd := a.command(&cobra.Command{
		Use:         "describe",
		Short:       "Print a cluster's run record and its trail",
		Long:        runsDescribeLong,
		Example:     runsDescribeExample,
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: flavor.NoCredentials}.Annotations(),
	}, func(a *app, ctx context.Context, _ []string) error { return a.runsDescribe(ctx, f) })
	fs := cmd.Flags()
	f.node.ClusterFlags.Register(fs)
	fs.StringVar(&f.node.Secrets.Path, "secrets", "", "cluster secrets path, beside which the run directory runs/ is")
	f.node.RegisterRuns(fs)
	f.output.Register(fs)
	return cmd
}

// runsDescribe prints the cluster's run record and its trail; both as they are with -o json.
func (a *app) runsDescribe(ctx context.Context, f runsDescribeFlags) error {
	// A cluster --cluster names needs no fleet documents: its record names it.
	name := f.node.Cluster
	if name == "" {
		c, err := a.loadCluster(ctx, f.node.ClusterFlags)
		if err != nil {
			return err
		}
		name = runsName(c)
	}
	rec, dir, err := a.readRecord(f.node.NodeFlags, name)
	if err != nil {
		return err
	}
	if rec == nil {
		return fmt.Errorf("no run of %s in %s", name, strings.Join(a.runsDirs(f.node.NodeFlags), " or "))
	}
	trail, err := engine.ReadTrail(dir, name)
	if err != nil {
		return err
	}
	if f.output.JSON() {
		if trail == nil {
			trail = []engine.TrailEntry{}
		}
		return flavor.WriteJSON(a.stdout, struct {
			Record *engine.Record      `json:"record"`
			Trail  []engine.TrailEntry `json:"trail"`
		}{rec, trail})
	}
	if rec.ID == "" {
		fmt.Fprintf(a.stdout, "no run of %s; its last command took fence %s (%s)\n", name, rec.Fence, cmp.Or(rec.Fence.Executor, "an unnamed executor"))
		return nil
	}
	fmt.Fprintf(a.stdout, "run %s (%s by %s, fence %s): %s\n", rec.ID, rec.Kind, rec.Executor, rec.Fence, standing(rec))
	fmt.Fprintf(a.stdout, "started %s, updated %s\n", rec.Started.UTC().Format(time.RFC3339), rec.Updated.UTC().Format(time.RFC3339))
	if rec.Inputs.Command != "" {
		fmt.Fprintf(a.stdout, "command: %s\n", rec.Inputs.Command)
	}
	for _, r := range rec.Resumes {
		fmt.Fprintf(a.stdout, "resumed %s by %s, fence %s\n", r.At.UTC().Format(time.RFC3339), r.Executor, r.Fence)
	}
	if rec.Degraded != "" {
		fmt.Fprintf(a.stdout, "started degraded: %s\n", rec.Degraded)
	}
	if h := rec.Health; rec.State == engine.Paused && h != nil {
		fmt.Fprintf(a.stdout, "paused: %s since %s: %s\n", rec.Reason, h.Since.UTC().Format(time.RFC3339), h)
	}
	for _, open := range rec.Open {
		fmt.Fprintf(a.stdout, "open on %s\n", open)
	}
	if rec.Plans > 0 {
		fmt.Fprintf(a.stdout, "planned %s\n", strs.Count(rec.Plans, "time"))
		for i, st := range rec.Plan {
			state := cmp.Or(strings.ToLower(string(st.State)), "pending")
			if st.Skipped != "" {
				state = "skipped: " + st.Skipped
			}
			fmt.Fprintf(a.stdout, "stage %d %s (%s): %s\n", i+1, st.Stage, st.Delivery, state)
		}
	}
	if len(rec.Plan) > 0 {
		w := a.table()
		fmt.Fprintln(w, "NODE\tROLE\tSTATE\tSTEP")
		var failed []string
		for _, st := range rec.Plan {
			for _, wave := range st.Waves {
				for _, node := range wave {
					nr := st.Nodes[node]
					if nr == nil {
						continue
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", node, cmp.Or(nr.Role, "-"), nr.State, cmp.Or(nr.Step, "-"))
					if nr.Error != "" {
						// A node's error names the node, mostly.
						failed = append(failed, node+": "+strings.TrimPrefix(nr.Error, node+": "))
					}
				}
			}
		}
		if err := w.Flush(); err != nil {
			return err
		}
		for _, line := range failed {
			fmt.Fprintln(a.stdout, line)
		}
	}
	fmt.Fprintln(a.stdout, "trail:")
	for _, entry := range trail {
		fmt.Fprintf(a.stdout, "  %s  %s\n", entry.Time.UTC().Format(time.RFC3339), entry.Line)
	}
	return nil
}
