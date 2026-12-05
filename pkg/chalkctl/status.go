package chalkctl

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/spf13/cobra"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/fleet"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/sdk"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/statusview"
)

type statusFlags struct {
	node   nodeFlags
	output flavor.Output
	// endpoints checks the cluster's Endpoints in place of reading the nodes' status.
	endpoints bool
}

func (a *app) statusCommand() *cobra.Command {
	var f statusFlags
	cmd := a.command(&cobra.Command{
		Use:         "status [<node>]",
		Short:       "Show an installed node's status, or a line for each node of the cluster",
		Long:        statusLong,
		Example:     statusExample,
		Args:        cli.RangeArgs(0, 1),
		Annotations: flavor.Meta{Credentials: flavor.Reader}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.status(ctx, f, pos) })
	f.node.RegisterClient(cmd.Flags())
	f.node.RegisterRuns(cmd.Flags())
	f.output.Register(cmd.Flags())
	cmd.Flags().BoolVar(&f.endpoints, "endpoints", false, "check TCP and TLS on every port of every address of the cluster's Endpoints instead")
	return cmd
}

func (a *app) status(ctx context.Context, f statusFlags, pos []string) error {
	if f.endpoints {
		if len(pos) > 0 {
			return errors.New("--endpoints checks the cluster's Endpoints, not a node; name no node")
		}
		return a.statusEndpoints(ctx, f)
	}
	if len(pos) == 0 {
		return a.clusterStatus(ctx, f)
	}
	t, err := a.clientTarget(ctx, f.node, pos[0])
	if err != nil {
		return err
	}
	var r *statusRead
	if err := callNode(t, func(conn *client.Conn) error {
		r, err = a.readStatus(ctx, t, conn)
		return err
	}); err != nil {
		return err
	}
	if f.output.JSON() {
		s, err := r.json()
		if err != nil {
			return err
		}
		return flavor.WriteJSON(a.stdout, s)
	}
	fmt.Fprintln(a.stdout, statusview.SummaryLine(t.name, r.problems))
	return statusview.Write(a.stdout, r.status, r.options)
}

// statusRead is what status read of a node: its Status and Info, the section of its flavor, the
// options statusview writes the status with and the problems the status shows.
type statusRead struct {
	name   string
	status *nodev1.StatusResponse
	info   *nodev1.InfoResponse
	// flavor is the section of the node's flavor; nil when chalkctl reads no status of it.
	flavor   *flavorSection
	options  statusview.Options
	problems []string
	// compared is set when fleet documents compare the node.
	compared bool
}

// flavorSection is a flavor's section of a node's status, by the flavor's name.
type flavorSection struct {
	name string
	// err says why the flavor's status could not be read; nil when it was.
	err error
	sdkflavor.Section
	// write writes the section as chalkctl status prints it.
	write func(w io.Writer) error
}

// readStatus reads the status of the node t over conn, with the section of the flavor its Info
// names.
func (a *app) readStatus(ctx context.Context, t *target, conn *client.Conn) (*statusRead, error) {
	st, err := conn.Status(ctx, &nodev1.StatusRequest{})
	if err != nil {
		return nil, err
	}
	info, err := conn.Info(ctx, &nodev1.InfoRequest{})
	if err != nil {
		return nil, err
	}
	r := &statusRead{name: t.name, status: st, info: info, compared: !t.cluster.Partial()}
	if p, ok := pluginOf[flavor.Plugin](a.flavors, info.GetFlavor()); ok {
		if s, ok := p.Flavor().(sdkflavor.Status); ok {
			r.flavor = readFlavor(ctx, t, conn, p, s)
		}
	}
	r.options = statusview.Options{
		Node:         t.name,
		Fleet:        nodeFleet{c: t.cluster, name: t.name},
		ModulePolicy: info.ModulePolicy,
		Flavor: func(w io.Writer) error {
			if r.flavor == nil {
				return nil
			}
			return r.flavor.write(w)
		},
	}
	r.problems = statusview.Problems(st, r.options)
	if r.flavor != nil {
		r.problems = append(r.problems, r.flavor.Problems...)
	}
	// A retired name in the fleet documents is never issued again; the node has to go.
	if t.creds.secrets != nil && !t.cluster.Partial() && t.secrets.IsRetired(t.name) {
		r.problems = append(r.problems, "retired")
	}
	return r, nil
}

// readFlavor reads the section of the plugin p's flavor through its SDK flavor s, which the
// plugin writes when it is a flavor.StatusWriter.
func readFlavor(ctx context.Context, t *target, conn *client.Conn, p flavor.Plugin, s sdkflavor.Status) *flavorSection {
	name := p.Flavor().Name()
	section, err := s.ReadStatus(ctx, conn)
	if err != nil {
		// A flavor's section the node could not answer shows in its place, as chalkd's own do.
		return unreadFlavor(name, client.Describe(err, t.hints()))
	}
	write := func(io.Writer) error { return nil }
	if w, ok := p.(flavor.StatusWriter); ok {
		write = func(out io.Writer) error { return w.WriteStatus(out, section) }
	}
	return &flavorSection{name: name, Section: section, write: write}
}

// unreadFlavor is the section of the flavor called name, whose status could not be read for err.
func unreadFlavor(name string, err error) *flavorSection {
	return &flavorSection{
		name:    name,
		err:     err,
		Section: sdkflavor.Section{Problems: []string{name + " unknown"}},
		write: func(w io.Writer) error {
			_, werr := fmt.Fprintln(w, statusview.SectionErrorLine(name, err.Error()))
			return werr
		},
	}
}

// statusJSON is a node's status as status -o json prints it.
type statusJSON struct {
	// Cluster is the node's cluster, of status without a node.
	Cluster string `json:"cluster,omitempty"`
	// Node is the node's name in the fleet documents.
	Node string `json:"node"`
	// Error says why the node could not be read, as status without a node prints it; the fields
	// after Problems are then left out.
	Error string `json:"error,omitempty"`
	// Healthy is set when the node was read and shows no problem.
	Healthy bool `json:"healthy"`
	// Problems are what the node's status shows wrong, each in a few words, as the summary line
	// names them; their wording may change, their number does not without a cause.
	Problems []string `json:"problems"`
	// Fleet compares the node with the fleet documents; left out without one.
	Fleet *statusview.Comparison `json:"fleet,omitempty"`
	// Info and Status are the node's answers to the node API's Info and Status, in protojson.
	Info   json.RawMessage `json:"info,omitempty"`
	Status json.RawMessage `json:"status,omitempty"`
	// FlavorStatus is the status of the node's flavor, which Info names, in protojson.
	FlavorStatus json.RawMessage `json:"flavorStatus,omitempty"`
	// FlavorError says why the flavor's status could not be read; FlavorStatus is left out then.
	FlavorError string `json:"flavorError,omitempty"`
}

// json is the node's status as status -o json prints it.
func (r *statusRead) json() (statusJSON, error) {
	s := statusJSON{Node: r.name, Healthy: len(r.problems) == 0, Problems: r.problems}
	if s.Problems == nil {
		s.Problems = []string{}
	}
	if r.compared {
		c := r.options.Fleet.Compare(r.status)
		s.Fleet = &c
	}
	var err error
	if s.Info, err = flavor.ProtoJSON(r.info); err != nil {
		return statusJSON{}, err
	}
	if s.Status, err = flavor.ProtoJSON(r.status); err != nil {
		return statusJSON{}, err
	}
	if f := r.flavor; f != nil {
		switch {
		case f.err != nil:
			s.FlavorError = f.err.Error()
		case f.Message != nil:
			if s.FlavorStatus, err = flavor.ProtoJSON(f.Message); err != nil {
				return statusJSON{}, err
			}
		}
	}
	return s, nil
}

// clusterStatusTimeout bounds the read of each node's status by status without a node, so a node
// that does not answer is reported as unreachable while the others are.
const clusterStatusTimeout = 15 * time.Second

// clusterRead is the status of a cluster's nodes as status without a node reads them: each node's,
// or why it could not be read, and the line of the cluster's unfinished run, empty without one.
type clusterRead struct {
	name, flavor string
	names        []string
	reads        []*statusRead
	errs         []error
	run          string
	// rotations are the lines of the rotations due and running, read from the secrets file.
	rotations []string
}

// clusterStatus reads the status of every node of each cluster at once and prints one table with
// a line of each node, with the fencing token it holds, then each cluster's unfinished run, or
// with -o json each node's status. A node that cannot be read is unreachable and fails none of
// the others.
func (a *app) clusterStatus(ctx context.Context, f statusFlags) error {
	var clusters []clusterRead
	several := false
	err := a.perCluster(ctx, &f.node.ClusterFlags, nil, true, func([]string) error {
		cr, set, err := a.readCluster(ctx, f)
		if err == nil {
			several = set != nil && len(set.Clusters) > 1
			clusters = append(clusters, cr)
		}
		return err
	})
	if err != nil {
		return err
	}
	if f.output.JSON() {
		out := struct {
			Nodes []statusJSON `json:"nodes"`
		}{Nodes: []statusJSON{}}
		for _, c := range clusters {
			for i, name := range c.names {
				if c.errs[i] != nil {
					out.Nodes = append(out.Nodes, statusJSON{Cluster: c.name, Node: name, Error: flavor.Unnamed(name, c.errs[i]).Error(), Problems: []string{}})
					continue
				}
				s, err := c.reads[i].json()
				if err != nil {
					return err
				}
				s.Cluster = c.name
				out.Nodes = append(out.Nodes, s)
			}
		}
		return flavor.WriteJSON(a.stdout, out)
	}
	w := a.table()
	fmt.Fprintln(w, "CLUSTER\tFLAVOR\tNODE\tIMAGE\tBOOT\tCONFIG\tFENCE\tPROBLEMS")
	for _, c := range clusters {
		for i, name := range c.names {
			if c.errs[i] != nil {
				fmt.Fprintf(w, "%s\t%s\t%s\t-\tunreachable\t-\t-\t-\n", c.name, c.flavor, name)
				continue
			}
			r := c.reads[i]
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\n", c.name, c.flavor, name, statusview.BootImageName(r.status.GetBoot().GetRunning()), bootState(r.status.GetBoot()), r.configState(), fenceOf(r.status), len(r.problems))
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, c := range clusters {
		if c.run == "" {
			continue
		}
		resume := "--resume"
		if several {
			resume += " --cluster " + c.name
		}
		fmt.Fprintf(a.stdout, "%s; resume with %s\n", c.run, resume)
	}
	// The OS CA's lines, the same for every cluster, are printed once.
	said := map[string]bool{}
	for _, c := range clusters {
		for _, line := range c.rotations {
			if !said[line] {
				said[line] = true
				fmt.Fprintln(a.stdout, line)
			}
		}
	}
	for _, c := range clusters {
		for i, err := range c.errs {
			if err != nil {
				fmt.Fprintf(a.stderr, "chalkctl: %s is unreachable: %v\n", c.names[i], flavor.Unnamed(c.names[i], err))
			}
		}
	}
	return nil
}

// readCluster reads the status of every node of the cluster f names at once.
func (a *app) readCluster(ctx context.Context, f statusFlags) (clusterRead, *fleet.Set, error) {
	s, err := a.reach(ctx, f.node, "", true)
	if err != nil {
		return clusterRead{}, nil, err
	}
	if err := s.cluster.RequireNodes("status without a node"); err != nil {
		return clusterRead{}, nil, err
	}
	names := s.cluster.NodeNames()
	c := clusterRead{name: s.cluster.name, flavor: cmp.Or(s.cluster.fc.Spec.Flavor, "-"), names: names, reads: make([]*statusRead, len(names)), errs: make([]error, len(names))}
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, clusterStatusTimeout)
			defer cancel()
			t, err := s.target(name)
			if err != nil {
				c.errs[i] = err
				return
			}
			c.errs[i] = callNode(t, func(conn *client.Conn) error {
				c.reads[i], err = a.readStatus(ctx, t, conn)
				return err
			})
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return clusterRead{}, nil, err
	}
	if rec, _, err := a.readRecord(f.node.NodeFlags, runsName(s.cluster)); err == nil && rec != nil && unfinished(rec) {
		c.run = fmt.Sprintf("run %s (%s, fence %s): %s", rec.ID, rec.Executor, rec.Fence, standing(rec))
	}
	if secrets := s.creds.secrets; secrets != nil {
		c.rotations = rotationLines(*secrets, s.cluster, time.Now())
	}
	return c, s.cluster.set, nil
}

// rotationLines are the lines status prints of the cluster's rotations from the secrets file: each
// running, then each due, the OS CA's first. A rotation is due from its renewal window on, two
// thirds into the lifetime of the CA it replaces; the cluster's rotationPolicy says whether the
// controller rotates it by itself. A client file cannot see the secrets and prints none.
func rotationLines(s clustersecrets.Secrets, c *cluster, now time.Time) []string {
	var lines []string
	for _, cluster := range []string{"", c.name} {
		if r := s.RotationOf(cluster); r != nil {
			applied := ""
			if r.Applied {
				applied = " (applied)"
			}
			lines = append(lines, fmt.Sprintf("rotation running: %s, phase %s%s", clustersecrets.TargetOf(cluster, r), r.Phase, applied))
		}
	}
	var d *materials.Declarations
	if !c.Partial() {
		if cd, _, err := clusterDeclarations(c.set, c.fc, true); err == nil {
			d = cd.Declarations
		}
	}
	expiries, err := sdk.Expiries(s, c.name, d)
	if err != nil {
		return lines
	}
	for _, e := range expiries {
		// A target that rotates already is said to run, above.
		if r := s.RotationOf(e.Target.Cluster); !e.Due(now) || r != nil && r.Target == e.Target.Name {
			continue
		}
		line := fmt.Sprintf("rotation due: %s expires %s (renewal window since %s); ", e.Target, e.NotAfter.UTC().Format(time.DateOnly), e.RenewAt.UTC().Format(time.DateOnly))
		// The OS CA is the fleet's, whose rotationPolicy applies to it; a cluster's target takes
		// the cluster's, which narrows the fleet's.
		auto := false
		switch {
		case c.Partial():
		case e.Target.IsOSCA():
			auto = c.set.Fleet != nil && c.set.Fleet.Spec.RotationPolicy != nil && c.set.Fleet.Spec.RotationPolicy.Auto
		default:
			auto = c.fc.RotationPolicy().Auto
		}
		if auto {
			line += "rotationPolicy auto applies under the controller; "
		}
		lines = append(lines, line+"run chalkctl rotate "+e.Target.String())
	}
	return lines
}

// fenceOf is the FENCE column of a node whose status is st: the token it holds, - without one.
func fenceOf(st *nodev1.StatusResponse) string {
	if f := st.GetFence(); f != nil {
		return engine.RecordFence{Cluster: f.GetCluster(), Generation: f.GetGeneration()}.String()
	}
	return "-"
}

// bootState is the BOOT column of a node whose boot status is b.
func bootState(b *nodev1.BootStatus) string {
	switch {
	case b.GetError() != "":
		return "unknown"
	case b.GetBlessed():
		return "healthy"
	}
	return "not healthy"
}

// configState is the CONFIG column of the node: a trial and its deadline, else how its config
// compares with the fleet documents'.
func (r *statusRead) configState() string {
	if tr := r.status.GetTrial(); tr != nil {
		return "on trial until " + statusview.DeadlineOf(tr)
	}
	if !r.compared {
		return statusview.Unknown
	}
	switch c := r.options.Fleet.Compare(r.status).Config; c {
	case statusview.Same:
		return "fleet documents'"
	default:
		return c
	}
}

// nodeFleet compares the node name with the fleet documents of c, as statusview asks.
type nodeFleet struct {
	c    *cluster
	name string
}

// PlatformLine is the status line of the platform the node runs on, compared with its config's.
func (i nodeFleet) PlatformLine(reported string) string {
	c, name := i.c, i.name
	if c.Partial() {
		return "platform " + reported
	}
	nc, md, err := c.image(name)
	switch {
	case err != nil:
		return fmt.Sprintf("platform %s; the platform of its config's image is unknown: %v", reported, err)
	case reported != md.Platform:
		return fmt.Sprintf("platform %s, but its image %s is built for %s; changing a node's platform is a reinstall", reported, nc.ImageName, md.Platform)
	}
	return fmt.Sprintf("platform %s (the fleet documents')", reported)
}

// ConfigState says whether the running image's slot of the node the status s describes holds the
// config chalkctl delivers to it, as runningAdvice advises.
func (i nodeFleet) ConfigState(s *nodev1.StatusResponse) string {
	name, img := i.name, i.imageOf(s.Boot)
	return i.slotState(s.ConfigVersion, "chalkctl config apply --diff "+name, func(want string) string { return runningAdvice(name, want, img, s) })
}

// StagedConfigState says whether the slot of the image the status s names as staged holds the
// config chalkctl delivers to the node, as stagedAdvice advises.
func (i nodeFleet) StagedConfigState(s *nodev1.StatusResponse) string {
	name, img := i.name, i.imageOf(s.Boot)
	return i.slotState(s.StagedConfigVersion, "chalkctl config apply --staged --diff "+name, func(want string) string { return stagedAdvice(name, want, img, s) })
}

// slotState says whether a slot of the node holds version, the config chalkctl delivers to it, and
// when it does not, what advice says delivers it, given the fleet documents' version. diff is the
// command that compares the slot's config with the fleet documents' when status cannot.
func (i nodeFleet) slotState(version, diff string, advice func(want string) string) string {
	c, name := i.c, i.name
	if c.Partial() {
		return "no fleet documents to compare it with"
	}
	want, err := c.version(name)
	switch {
	case errors.Is(err, errEncryptedSources):
		// status decrypts nothing, so it does not know the config's version.
		return "not compared with the fleet documents', which take Secret values from sops or age sources that status does not decrypt; " + diff + " compares them"
	case err != nil:
		return "cannot read the config the fleet documents give it: " + err.Error()
	case want != version:
		return "not the fleet documents'; " + advice(want)
	}
	return "the fleet documents'"
}

// trialAdvice says what holds back every delivery to the node of the status s, as engine.TrialHold
// tells; "" when nothing does. want is the fleet documents' config, whose trial's confirmation
// writes the staged slot.
func trialAdvice(name, want string, s *nodev1.StatusResponse) string {
	tr, unreadable := engine.TrialHold(s)
	switch {
	case unreadable:
		return "the node takes no delivery until chalkctl config rollback " + name + " removes the record of a config's trial that cannot be read"
	case tr == nil:
		return ""
	case tr.Version == want:
		return "the confirmation of its trial writes it: chalkctl config confirm " + name
	}
	return "the node takes no delivery until the trial of config " + tr.Version + " ends"
}

// runningAdvice says what delivers want, the fleet documents' config, to the running image's slot.
// config apply checks the config against the image the node runs, which need not accept the config
// of another image, so a node that runs another image than the fleet documents' gets the config
// with the fleet documents' image. A known-good image boots with the config it last ran, so the
// config follows its boot.
func runningAdvice(name, want string, img imageMatch, s *nodev1.StatusResponse) string {
	if a := trialAdvice(name, want, s); a != "" {
		return a
	}
	switch {
	case img.runs:
		return "chalkctl config apply " + name + " delivers it" + img.otherChecks()
	case img.stages:
		return "it comes with the image " + img.name + " in the inactive slot"
	case img.knownGood:
		return "the node boots the image " + img.name + " next with the config it last ran; once it runs it, chalkctl config apply " + name + " delivers it"
	}
	return "chalkctl upgrade " + name + " delivers it with the image " + img.name
}

// stagedAdvice says what delivers want, the fleet documents' config, to the staged image's slot. A
// plain config apply writes both slots, except that of a rollback's known-good image, which keeps
// its config until the boot is found healthy, as the status names it. A trial holds back every
// delivery but its confirmation. config apply --staged writes the staged slot alone, checked
// against the fleet documents' image; it is the advice when the running image runs want already, or
// when the staged image is the fleet documents' and the running one is not and may refuse want.
// With neither image the fleet documents', the upgrade delivers want.
func stagedAdvice(name, want string, img imageMatch, s *nodev1.StatusResponse) string {
	b := s.Boot
	if b.GetStagedKnownGood() {
		return "the rollback image keeps the config it last ran while the boot of " + b.GetEntry() + " is not found healthy"
	}
	if a := trialAdvice(name, want, s); a != "" {
		return a
	}
	switch {
	case !img.runs && !img.stages:
		return "chalkctl upgrade " + name + " delivers it with the image " + img.name
	case s.ConfigVersion == want || !img.runs:
		return "chalkctl config apply --staged " + name + " delivers it" + img.otherChecks()
	}
	return "chalkctl config apply " + name + " delivers it" + img.otherChecks()
}

// imageMatch is what a node's boot status says of the image the fleet documents name for it.
type imageMatch struct {
	// name and rootHash are the image's name in the fleet documents and its root hash.
	name, rootHash string
	// runs says whether the node runs the image, and is true when status cannot compare the
	// images.
	runs bool
	// stages says whether the inactive slot holds the image to boot with the config deliveries
	// write there; knownGood whether it holds it as the known-good image, which keeps the config
	// it last ran.
	stages, knownGood bool
	// other names another image in the inactive slot that checks each delivery to the running
	// image the fleet documents name, as it takes the config too; "" without one.
	other string
	// err says why the fleet documents' image directory cannot be read.
	err error
}

// otherChecks is what the advice of a config delivery adds for another image in the inactive
// slot, which no command of chalkctl removes and which may refuse the fleet documents' config.
func (m imageMatch) otherChecks() string {
	if m.other == "" {
		return ""
	}
	return " if the image " + m.other + " in the inactive slot, which is not the fleet documents', accepts it too"
}

// imageOf compares the images boot reports with the image the fleet documents name for the node.
func (i nodeFleet) imageOf(boot *nodev1.BootStatus) imageMatch {
	running := boot.GetRunning().GetRootHash()
	if i.c.Partial() || len(running) == 0 {
		return imageMatch{runs: true}
	}
	nc, md, err := i.c.image(i.name)
	switch {
	case nc == nil:
		return imageMatch{runs: true}
	case err != nil:
		return imageMatch{name: nc.ImageName, runs: true, err: err}
	}
	m := imageMatch{name: nc.ImageName, rootHash: md.RootHash, runs: hex.EncodeToString(running) == md.RootHash}
	staged := boot.GetStaged()
	switch {
	case staged == nil:
	case hex.EncodeToString(staged.GetRootHash()) != md.RootHash:
		if m.runs && !boot.GetStagedKnownGood() {
			m.other = statusview.BootImageName(staged)
		}
	case boot.GetStagedKnownGood():
		m.knownGood = true
	default:
		m.stages = true
	}
	return m
}

// ImageLine is the status line of a node whose store has another root hash than the image the fleet
// documents name for it, or whose image directory cannot be read; empty when it has that image, or
// when the node or its config is unknown, which the config line reports.
func (i nodeFleet) ImageLine(boot *nodev1.BootStatus) string {
	img := i.imageOf(boot)
	switch {
	case img.err != nil:
		return fmt.Sprintf("its store is not compared with its image in the fleet documents: %v", img.err)
	case img.runs:
		return ""
	}
	line := fmt.Sprintf("its store's root hash is %x, not that of the image %s the fleet documents name, %s", boot.GetRunning().GetRootHash(), img.name, img.rootHash)
	staged := statusview.BootImageName(boot.GetStaged())
	// After an upgrade --until stage the image waits for its activation, after --until activate for
	// the node's next boot. A rollback from a boot not found healthy leaves the known-good image to
	// boot next.
	switch {
	case img.stages && boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_STAGED:
		return fmt.Sprintf("%s; it has %s staged: chalkctl node activate %s makes it boot next", line, staged, i.name)
	case img.stages:
		return fmt.Sprintf("%s; it has %s active, which it boots with its next reboot: chalkctl node reboot %s", line, staged, i.name)
	case img.knownGood:
		return fmt.Sprintf("%s; it has %s active as its known-good image, which it boots with the config it last ran at its next reboot: chalkctl node reboot %s", line, staged, i.name)
	}
	return fmt.Sprintf("%s; chalkctl upgrade %s installs that image", line, i.name)
}

// Compare compares the node the status s describes with the fleet documents, as status -o json
// prints it. A slot's config the node could not read is unknown.
func (i nodeFleet) Compare(s *nodev1.StatusResponse) statusview.Comparison {
	slotMatch := func(section, version string) string {
		if slices.ContainsFunc(s.GetErrors(), func(e *nodev1.SectionError) bool { return e.GetSection() == section }) {
			return statusview.Unknown
		}
		return i.configMatch(version)
	}
	c := statusview.Comparison{Config: slotMatch("config", s.ConfigVersion), Image: statusview.Unknown, Platform: statusview.Unknown}
	if s.GetBoot().GetStaged() != nil {
		c.StagedConfig = slotMatch("staged config", s.StagedConfigVersion)
	}
	if i.c.Partial() {
		return c
	}
	_, md, err := i.c.image(i.name)
	if err != nil {
		return c
	}
	c.Platform = match(s.Platform == md.Platform)
	if running := s.GetBoot().GetRunning().GetRootHash(); len(running) > 0 {
		c.Image = match(hex.EncodeToString(running) == md.RootHash)
	}
	return c
}

// configMatch compares version, the config of a slot of the node, with the fleet documents'.
func (i nodeFleet) configMatch(version string) string {
	if i.c.Partial() {
		return statusview.Unknown
	}
	want, err := i.c.version(i.name)
	if err != nil {
		return statusview.Unknown
	}
	return match(version == want)
}

// match is same when same is set, else differs.
func match(same bool) string {
	if same {
		return statusview.Same
	}
	return statusview.Differs
}
