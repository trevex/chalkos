package deliver

import (
	"cmp"
	"context"
	"fmt"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// Options are how a delivery goes, as chalkctl config apply's flags give them.
type Options struct {
	// Staged delivers the config to the image staged in the inactive slot, the cluster files'
	// image for the node, which checks it again; without one the node holds it pending for the
	// next upgrade.
	Staged bool
	// Diff says what the delivery changes and builds no request; DryRun has the node check the
	// config as a delivery and keep nothing, so it carries no materials.
	Diff, DryRun bool
	// Materials delivers the node's materials, fresh leaves included, even when it holds them.
	Materials bool
	// IgnoreRevoked delivers to a node whose certificate its name's cutoff revokes;
	// IgnoreReadiness makes the node's failed runtime readiness checks warnings.
	IgnoreRevoked, IgnoreReadiness bool
	// Try is how long the config is on trial, zero for good; IgnoreUnits are the units the
	// trial's health check leaves out.
	Try         time.Duration
	IgnoreUnits []string
	// Ordered is set on a run that changes versions the cluster orders its nodes by, and Patches
	// gives the merge patches of the stage of the run's plan a node is in: both as the engine
	// planned the run, Engine.Ordered and Engine.Patches.
	Ordered bool
	Patches func(node string) []orchestration.StagePatch
}

// stagePatches are the merge patches the run's stage gives the node; none without.
func (o Options) stagePatches(node string) []orchestration.StagePatch {
	if o.Patches == nil {
		return nil
	}
	return o.Patches(node)
}

// Output is where a front end says what it does: a command prints it, a controller records it.
// Each callback is optional: a nil one hears nothing.
type Output struct {
	// Say says a line of progress and Warn a warning, as engine.Engine's do.
	Say, Warn func(format string, args ...any)
	// WarnOnce gives a warning once however many nodes give it, as the materials preflight's.
	WarnOnce func(warning string)
	// Diff shows the whole diff of a node's config: for Options.Diff and Options.DryRun, and for
	// Upgrade.Diff.
	Diff func(node string, changes Changes)
	// Applied shows what a delivery to the node changed, as its answer says.
	Applied func(node string, resp *nodev1.ApplyConfigResponse)
}

func (o Output) say(format string, args ...any) {
	if o.Say != nil {
		o.Say(format, args...)
	}
}

func (o Output) warn(format string, args ...any) {
	if o.Warn != nil {
		o.Warn(format, args...)
	}
}

func (o Output) warnOnce(warning string) {
	if o.WarnOnce != nil {
		o.WarnOnce(warning)
	}
}

func (o Output) diff(node string, changes Changes) {
	if o.Diff != nil {
		o.Diff(node, changes)
	}
}

func (o Output) applied(node string, resp *nodev1.ApplyConfigResponse) {
	if o.Applied != nil {
		o.Applied(node, resp)
	}
}

// Fallback gives the secret a delivery enrolls as the fallback keyslot of a node's new encrypted
// volumes: fallback is the config's storage fallback, storage.FallbackRecoveryKey or
// storage.FallbackPassword.
type Fallback func(ctx context.Context, node, fallback string) (string, error)

// fallbackOf is the fallback secret a delivery enrolls on the node, whose status st reports its
// volumes, for the storage section of its config: "" when it enrolls none, else what give gives.
func fallbackOf(ctx context.Context, give Fallback, st *nodev1.StatusResponse, node string, section storage.Section) (string, error) {
	var existing []string
	for _, v := range st.Volumes {
		existing = append(existing, v.Name)
	}
	if !FallbackNeeded(section, existing, "") {
		return "", nil
	}
	if give == nil {
		return "", fmt.Errorf("%s enrolls the fallback secret of a new encrypted volume, and nothing gives it", node)
	}
	return give(ctx, node, section.Fallback)
}

// Front is the front end of an engine delivery of the cluster files' config, chalkctl config
// apply's: it checks each node's config against its image and its rules, says what it changes,
// cuts the node's materials when they changed, and builds its request. Set its fields before the
// run, and Options.Ordered and Options.Patches once the engine planned it.
type Front struct {
	Cluster *Cluster
	// Secrets is the cluster's secrets store, nil with credentials that hold none, as a client
	// file: then nothing is cut, and no cutoff or declared material is checked.
	Secrets  *clustersecrets.Secrets
	Options  Options
	Output   Output
	Fallback Fallback
	// One is set for a new delivery to one node, which Options.Try refuses when the node runs the
	// config already; a resumed run's node may run the config its own trial delivered.
	One bool
}

var (
	_ engine.FrontEnd  = (*Front)(nil)
	_ engine.Refresher = (*Front)(nil)
)

// Prepared is a delivery Front prepared for a node: its request, the config it delivers and the
// node's status before it.
type Prepared struct {
	Request  *nodev1.ApplyConfigRequest
	Delivery sdk.Delivery
	Status   *nodev1.StatusResponse
}

func (*Front) BeforeStage(context.Context, *client.Conn, string) error { return nil }
func (*Front) Progress(string, uint64) func(uint64)                    { return nil }

// Version is the version of the cluster files' config for the node, checked against its image.
func (f *Front) Version(ctx context.Context, conn *client.Conn, name string) (string, error) {
	ct, err := sdk.NodeContract(ctx, conn, f.Cluster.Flavors(), name)
	if err != nil {
		return "", err
	}
	d, _, err := f.Cluster.StageDelivery(ctx, conn, name, ct, f.Options.stagePatches(name))
	return d.Version, err
}

// check refuses a node the front end does not deliver to: one the cluster lacks, or one of a
// cluster the secrets are not of.
func (f *Front) check(name string) error {
	if err := f.Cluster.Node(name); err != nil {
		return err
	}
	if f.Secrets != nil {
		return RequireSecretsOf(f.Cluster, *f.Secrets)
	}
	return nil
}

// Refresh has a node that runs the config get its materials all the same, when Options.Materials
// asks for them or it does not hold those its cut gives.
func (f *Front) Refresh(ctx context.Context, conn *client.Conn, name string) (bool, error) {
	if err := f.check(name); err != nil || f.Options.Diff || f.Options.DryRun {
		return false, err
	}
	ct, err := sdk.NodeContract(ctx, conn, f.Cluster.Flavors(), name)
	if err != nil {
		return false, err
	}
	st, err := conn.Status(ctx, &nodev1.StatusRequest{})
	if err != nil {
		return false, err
	}
	// The engine asks only of a node that runs the config the delivery gives it; a trial of one
	// node needs a config that changes it.
	if f.Options.Try > 0 && f.One {
		return false, &flavor.NodeError{Node: name, Err: fmt.Errorf("%s runs config %s already; --try needs a config that changes it", name, st.ConfigVersion), Named: true}
	}
	docs, err := f.Cluster.Documents(name)
	if err != nil {
		return false, err
	}
	ms, err := f.materials(name, ct, st, docs)
	return ms != nil, err
}

// Delivery prepares the node's delivery, on trial for try.
func (f *Front) Delivery(ctx context.Context, conn *client.Conn, name string, try time.Duration) (*nodev1.ApplyConfigRequest, engine.DeliveredConfig, error) {
	if err := f.check(name); err != nil {
		return nil, engine.DeliveredConfig{}, err
	}
	g := *f
	g.Options.Try = try
	p, err := g.Prepare(ctx, conn, name)
	if err != nil {
		return nil, engine.DeliveredConfig{}, err
	}
	return p.Request, engine.DeliveredConfig{Version: p.Delivery.Version, Running: p.Status.ConfigVersion}, nil
}

// Applied shows what the delivery changed.
func (f *Front) Applied(name string, resp *nodev1.ApplyConfigResponse) { f.Output.applied(name, resp) }

// Finish ends the delivery with its error.
func (*Front) Finish(_ context.Context, _ string, err error) error { return err }

// Prepare prepares the delivery of the cluster files' config to the node over conn: it checks
// the config against the node's image and its rules, says what it changes, gets the fallback
// secret, cuts the node's materials when they changed or Options.Materials asks for them, and
// builds the request. A node whose certificate a cutoff revokes is refused unless
// Options.IgnoreRevoked. With Options.Diff it shows the diff and returns nil.
func (f *Front) Prepare(ctx context.Context, conn *client.Conn, name string) (*Prepared, error) {
	o := f.Options
	// The staged image is the cluster files' image for the node; the node checks the config
	// against it again, and without one holds the config pending for the next upgrade's image.
	var (
		c   sdk.Contract
		err error
	)
	if o.Staged {
		c, err = f.Cluster.ImageContract(name)
	} else {
		c, err = sdk.NodeContract(ctx, conn, f.Cluster.Flavors(), name)
	}
	if err != nil {
		return nil, err
	}
	d, _, err := f.Cluster.StageDelivery(ctx, conn, name, c, o.stagePatches(name))
	if err != nil {
		return nil, err
	}
	for _, w := range d.Unpinned {
		f.Output.warn("%s: %s", name, w)
	}
	st, err := conn.Status(ctx, &nodev1.StatusRequest{})
	if err != nil {
		return nil, err
	}
	// Nothing goes to a revoked node, a dry run's config and fallback secret neither; a diff sends
	// the node nothing.
	if !o.Diff {
		if _, err := CheckCutoff(ctx, conn, f.Secrets, name, o.IgnoreRevoked); err != nil {
			return nil, err
		}
	}
	// Nothing goes to a node whose image declares a material the secrets lack; a dry run and a
	// diff hand out no materials.
	if !o.Diff && !o.DryRun {
		// The staged image is the cluster files' image for the node, not the one it runs.
		image, rootHash := cmp.Or(c.Name, name+"'s image"), st.GetBoot().GetRunning().GetRootHash()
		if o.Staged {
			image, rootHash = name+"'s staged image", st.GetBoot().GetStaged().GetRootHash()
			if !f.Cluster.Partial() {
				if p := f.Cluster.Fleet().Pool(name); p != nil {
					image = p.Spec.ImageName
				}
			}
		}
		warnings, err := CheckDeclared(f.Cluster, f.Secrets, ImageLabel(image, rootHash), c)
		if err != nil {
			return nil, err
		}
		for _, w := range warnings {
			f.Output.warnOnce(w)
		}
	}
	// The node refuses every delivery while a config is on trial; a diff changes nothing.
	if !o.Diff {
		if err := engine.TrialOpen(name, st); err != nil {
			return nil, err
		}
	}
	if o.Try > 0 && st.ConfigVersion == d.Version {
		return nil, &flavor.NodeError{Node: name, Err: fmt.Errorf("%s runs config %s already; --try needs a config that changes it", name, d.Version), Named: true}
	}
	// A unit that failed before the trial keeps its confirmation from passing, also later with
	// a confirmation of its own, unless it recovers or is left out.
	if o.Try > 0 {
		if w := FailedUnitsWarning(st.FailedUnits, o.IgnoreUnits); w != "" {
			f.Output.warn("%s: %s", name, w)
		}
	}
	// Without a staged image, a staged delivery holds the config pending for the next upgrade, so
	// the diff compares with the pending config, or else the running one.
	pending := o.Staged && st.Boot.GetStaged() == nil
	nodeDocs, err := sdk.SlotConfig(ctx, conn, o.Staged)
	if err == nil && pending && nodeDocs.Len() == 0 {
		nodeDocs, err = sdk.SlotConfig(ctx, conn, false)
	}
	if err != nil {
		return nil, flavor.Named(name, err)
	}
	changes := Compare(nodeDocs, config.Redact(d.Documents))
	f.Output.say("%s: %s", name, changes.Summary())
	if o.Diff || o.DryRun {
		f.Output.diff(name, changes)
	}
	if o.Diff {
		return nil, nil
	}
	// The change rules are checked against the running slot's config before anything is sent, as
	// the node checks them on delivery, also for the staged image.
	baseline := nodeDocs
	if o.Staged {
		if baseline, err = sdk.SlotConfig(ctx, conn, false); err != nil {
			return nil, flavor.Named(name, err)
		}
	}
	if err := sdk.CheckRules(c, d.Redacted, baseline, name); err != nil {
		return nil, &flavor.NodeError{Node: name, Err: err, Refused: true}
	}
	// The node holds the fields that every node of a cluster holds alike, as its image or another
	// node's marks them, with the values the cluster files give every other node.
	warnings, err := f.Cluster.FixedAcross(c, name, f.Cluster.NodeNames())
	for _, w := range warnings {
		f.Output.warn("%s: %s", name, w)
	}
	if err != nil {
		return nil, &flavor.NodeError{Node: name, Err: err, Refused: true}
	}
	// A pending config carries no fallback secret; the upgrade that adds an encrypted volume brings
	// it. If the staged image is gone by now, the node holds the config pending and refuses the
	// secret; a rerun succeeds.
	var fallback string
	if !pending {
		if fallback, err = fallbackOf(ctx, f.Fallback, st, name, d.Identity.Storage); err != nil {
			return nil, err
		}
	}
	docs, err := f.Cluster.Documents(name)
	if err != nil {
		return nil, err
	}
	ms, err := f.materials(name, c, st, docs)
	if err != nil {
		return nil, err
	}
	// A dry run hands the node nothing, its materials neither: the checks above ran all the same.
	if o.DryRun {
		ms = nil
	}
	req := &nodev1.ApplyConfigRequest{
		Config: d.Text, FallbackSecret: fallback, Materials: ms,
		Staged: o.Staged, DryRun: o.DryRun, IgnoreReadiness: o.IgnoreReadiness,
	}
	if o.Try > 0 {
		req.IgnoreUnits = o.IgnoreUnits
	}
	return &Prepared{Request: req, Delivery: d, Status: st}, nil
}

// materials are the materials a delivery carries to the node name, which reports the contract c
// and the status st: its cut, when Options.Materials asks for it, the node does not hold what the
// cut gives, or it reports granted units pending, which the delivery restarts; nil otherwise. The
// cut follows the declarations of the image the cluster files give the node, which the front
// end reads itself: a node never chooses what it receives. Staged config carries none, and without
// secrets nothing is cut.
func (f *Front) materials(name string, c sdk.Contract, st *nodev1.StatusResponse, docs []config.Document) (*nodev1.Materials, error) {
	o := f.Options
	if o.Staged || f.Secrets == nil {
		if o.Materials {
			return nil, fmt.Errorf("%s: --materials needs the secrets file", name)
		}
		return nil, nil
	}
	d, err := NodeDeclarations(f.Cluster, name, c, "cluster files that name the node's image")
	if err != nil {
		return nil, err
	}
	var comp *orchestration.Compiled
	if d != nil {
		if comp, err = f.Cluster.Descriptor(name); err != nil {
			return nil, flavor.Named(name, err)
		}
	}
	s := *f.Secrets
	cut, err := sdkmaterials.For(f.Cluster.Flavors(), comp, s, d, name, docs, time.Now())
	switch {
	case err != nil:
		return nil, flavor.Named(name, err)
	case cut == nil && o.Materials:
		return nil, fmt.Errorf("%s: its image declares no materials", name)
	case cut == nil:
		return nil, nil
	}
	if held := st.GetMaterials(); held != nil && held.GetCluster() == cut.GetCluster() && held.GetStoreVersion() > cut.GetStoreVersion() {
		return nil, fmt.Errorf("%s holds materials of store version %d, newer than the secrets file's %d; use the current secrets file", name, held.GetStoreVersion(), cut.GetStoreVersion())
	}
	current := sdkmaterials.Current(st.GetMaterials(), cut)
	pending := len(st.GetMaterials().GetPendingUnits()) > 0
	switch {
	case o.Materials:
	case current && !pending:
		return nil, nil
	case current && (o.Try > 0 || o.IgnoreReadiness):
		// The node holds its materials and only its pending units wait for them: a trial
		// delivers config alone, and a later delivery restarts them.
		return nil, nil
	case current:
		// A delivery of materials restarts the granted units still on the files before.
		return cut, nil
	}
	// A trial's rollback would keep the materials, so a trial delivers config alone. A run that
	// changes ordered versions puts the coordinators on trial and refuses --materials, so their
	// materials go first with cluster files that change none of those versions.
	switch {
	case o.Try > 0 && o.Ordered:
		return nil, fmt.Errorf("%s does not hold its current materials, and the config changes versions the cluster orders its nodes by, which it gets on trial; deliver its materials first with chalkctl config apply %s --materials from cluster files that keep the versions the nodes run", name, name)
	case o.Try > 0:
		return nil, fmt.Errorf("%s does not hold its current materials; deliver them first with chalkctl config apply %s --materials", name, name)
	}
	if o.IgnoreReadiness {
		return nil, fmt.Errorf("%s does not hold its current materials, and --ignore-readiness delivers config alone; deliver them first with chalkctl config apply %s --materials", name, name)
	}
	return cut, nil
}
