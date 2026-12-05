package rotation_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// newLab serves plain nodes of fresh secrets, with a store of the secrets and a driver that dials
// the nodes itself.
func newLab(t *testing.T, names ...string) (*rotationtest.Cluster, *rotationtest.Store, *rotation.Driver) {
	t.Helper()
	s := secretstest.Kubernetes(t, "lab", time.Now())
	var specs []rotationtest.Spec
	for _, name := range names {
		specs = append(specs, rotationtest.Spec{Name: name})
	}
	return rotationtest.New(t, s, specs), rotationtest.NewStore(t, s), &rotation.Driver{Client: "rotation-test"}
}

var beginOSCA = rotation.Request{Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Begin: true}

// osCAs counts the OS CAs a node trusts.
func osCAs(n *rotationtest.Node) int {
	n.Mu.Lock()
	defer n.Mu.Unlock()
	fps, _ := pki.Fingerprints(n.Cert.OSCA())
	return len(fps)
}

// setDown makes a node refuse every call, or answer again.
func setDown(n *rotationtest.Node, down bool) {
	n.Mu.Lock()
	defer n.Mu.Unlock()
	n.Down = down
}

// sayInto collects the driver's lines into said.
func sayInto(d *rotation.Driver, said *[]string) {
	d.Say = func(format string, args ...any) { *said = append(*said, fmt.Sprintf(format, args...)) }
}

// stepUntil steps until done holds for the Progress, failing after a few steps.
func stepUntil(t *testing.T, d *rotation.Driver, store rotation.Store, nodes []rotation.Node, req rotation.Request, done func(rotation.Progress) bool) rotation.Progress {
	t.Helper()
	for range 20 {
		p, err := d.Step(t.Context(), store, nodes, req)
		if err != nil {
			t.Fatal(err)
		}
		if done(p) {
			return p
		}
	}
	t.Fatal("the rotation did not get there in 20 steps")
	return rotation.Progress{}
}

// Each Step saves at most one transition, and Progress says which; a rotation the request lets
// past every pause runs through all of them, one per call.
func TestStepSavesOneTransitionPerCall(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	req := beginOSCA
	req.Proceed = rotation.ProceedFinish
	var saved []rotation.Transition
	stepUntil(t, d, store, c.RotationNodes("a", "b"), req, func(p rotation.Progress) bool {
		if p.Saved != rotation.TransitionNone {
			saved = append(saved, p.Saved)
		}
		if got := store.Transitions(); !slices.Equal(got, saved) {
			t.Fatalf("the store saved %v, the Steps said %v", got, saved)
		}
		return p.Finished != nil
	})
	want := []rotation.Transition{rotation.TransitionBegin, rotation.TransitionApplied, rotation.TransitionSwitch, rotation.TransitionApplied,
		rotation.TransitionRefresh, rotation.TransitionApplied, rotation.TransitionFinish, rotation.TransitionApplied, rotation.TransitionEnd}
	if !slices.Equal(saved, want) {
		t.Errorf("saved %v, want %v", saved, want)
	}
	if s := store.Secrets(); s.Rotation != nil || len(s.Accepted.OSCA) != 0 {
		t.Errorf("the store still records the rotation: %v", s.Rotation)
	}
	for name, n := range c.Nodes {
		if osCAs(n) != 1 {
			t.Errorf("%s trusts %d OS CAs, want the new one alone", name, osCAs(n))
		}
	}
}

// A Step at a pause the request does not pass saves nothing and sends the nodes nothing; a
// request that passes it moves on.
func TestStepWaitsAtAPause(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	ctx, nodes := t.Context(), c.RotationNodes("a", "b")
	p := stepUntil(t, d, store, nodes, beginOSCA, func(p rotation.Progress) bool { return p.WaitingFor.Proceed != nil })
	want := rotation.Gate{Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Phase: clustersecrets.PhaseAccept, Next: rotation.ProceedSwitch}
	if g := p.WaitingFor.Proceed; g.Target != want.Target || g.Phase != want.Phase || g.Next != want.Next || len(g.Notes) != 0 {
		t.Fatalf("gate %+v, want %+v", g, want)
	}
	c.TakeEvents()
	p, err := d.Step(ctx, store, nodes, beginOSCA)
	if err != nil || p.Saved != rotation.TransitionNone || p.WaitingFor.Proceed == nil || p.RequeueAfter != 0 {
		t.Fatalf("a second step at the pause: %+v, %v", p, err)
	}
	if events := c.TakeEvents(); len(events) != 0 {
		t.Errorf("a step at the pause sent the nodes %v", events)
	}
	req := beginOSCA
	req.Proceed = rotation.ProceedSwitch
	if p, err = d.Step(ctx, store, nodes, req); err != nil || p.Saved != rotation.TransitionSwitch {
		t.Errorf("a step past the pause: %+v, %v; want the switch saved", p, err)
	}
}

// A save that conflicts with another writer's saves nothing and fails with ErrConflict; the next
// Step loads again and saves.
func TestStepConflict(t *testing.T) {
	c, store, d := newLab(t, "a")
	store.Conflict = true
	if _, err := d.Step(t.Context(), store, c.RotationNodes("a"), beginOSCA); !errors.Is(err, rotation.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if store.Secrets().Rotation != nil || len(store.Transitions()) != 0 {
		t.Fatal("the conflicting step saved")
	}
	if p, err := d.Step(t.Context(), store, c.RotationNodes("a"), beginOSCA); err != nil || p.Saved != rotation.TransitionBegin {
		t.Errorf("the step after the conflict: %+v, %v", p, err)
	}
}

// A save that is lost after the nodes took the phase is made by the next Step, also of a new
// driver, as after a restart, without sending the nodes the phase again.
func TestStepResumesAfterALostSave(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	ctx, nodes := t.Context(), c.RotationNodes("a", "b")
	if _, err := d.Step(ctx, store, nodes, beginOSCA); err != nil {
		t.Fatal(err)
	}
	store.Fail = errors.New("the API server did not answer")
	p, err := d.Step(ctx, store, nodes, beginOSCA)
	if err == nil {
		t.Fatal("the lost save was not an error")
	}
	if store.Secrets().Rotation.Applied || p.Rotation == nil || p.Rotation.Applied {
		t.Fatalf("the lost save recorded the phase applied: %+v", p.Rotation)
	}
	if osCAs(c.Nodes["a"]) != 2 || osCAs(c.Nodes["b"]) != 2 {
		t.Fatal("the nodes did not take the accept phase")
	}
	c.TakeEvents()
	restarted := &rotation.Driver{Client: "rotation-test"}
	p, err = restarted.Step(ctx, store, nodes, beginOSCA)
	if err != nil || p.Saved != rotation.TransitionApplied {
		t.Fatalf("the step after the lost save: %+v, %v; want the accept recorded applied", p, err)
	}
	if events := c.TakeEvents(); len(events) != 0 {
		t.Errorf("the nodes were sent the phase again: %v", events)
	}
}

// A failed delivery to one node leaves the others converged; a node added mid-phase is sent the
// phase before it is recorded applied, and a node that did not confirm it keeps it from being
// applied.
func TestStepConvergesANodeAddedMidPhase(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c")
	ctx := t.Context()
	setDown(c.Nodes["a"], true)
	if _, err := d.Step(ctx, store, c.RotationNodes("a", "b"), beginOSCA); err != nil {
		t.Fatal(err)
	}
	p, err := d.Step(ctx, store, c.RotationNodes("a", "b"), beginOSCA)
	if err != nil {
		t.Fatal(err)
	}
	if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "a" || !w[0].Failed || w[0].Err == nil || p.Rotation.Applied || p.RequeueAfter != rotation.NodeRequeue {
		t.Fatalf("waiting for %+v, applied %v; want a alone, its delivery failed", w, p.Rotation.Applied)
	}
	if osCAs(c.Nodes["b"]) != 2 {
		t.Fatal("the failed delivery to a kept b from taking the phase")
	}
	setDown(c.Nodes["a"], false)
	p, err = d.Step(ctx, store, c.RotationNodes("a", "b", "c"), beginOSCA)
	if err != nil || p.Saved != rotation.TransitionApplied {
		t.Fatalf("%+v, %v; want the accept applied", p, err)
	}
	for _, name := range []string{"a", "c"} {
		if osCAs(c.Nodes[name]) != 2 {
			t.Errorf("%s does not trust both OS CAs", name)
		}
	}
}

// A node whose chalkd does not answer is waited for by name, and the Step asks to be run again
// after NodeRequeue.
func TestStepWaitsForAnUnreachableNode(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nodes := c.RotationNodes("a", "b")
	nodes[1].Address = ln.Addr().String()
	ln.Close()
	ctx := t.Context()
	if _, err := d.Step(ctx, store, nodes, beginOSCA); err != nil {
		t.Fatal(err)
	}
	p, err := d.Step(ctx, store, nodes, beginOSCA)
	if err != nil {
		t.Fatal(err)
	}
	w := p.WaitingFor.Nodes
	if len(w) != 1 || w[0].Node != "b" || w[0].Err == nil || w[0].What != "b to trust the OS CAs and node CAs" {
		t.Fatalf("waiting for %+v, want b", w)
	}
	if p.RequeueAfter != rotation.NodeRequeue || p.Rotation.Applied || !slices.Equal(store.Transitions(), []rotation.Transition{rotation.TransitionBegin}) {
		t.Errorf("requeue %v, applied %v, saved %v", p.RequeueAfter, p.Rotation.Applied, store.Transitions())
	}
}

// A Step refuses a target nothing rotates, a node CA's rotation beside the OS CA's and another
// rotation of a cluster than the one it records, and continues none unless asked to begin one.
func TestStepRefuses(t *testing.T) {
	c, store, d := newLab(t, "a")
	ctx, nodes := t.Context(), c.RotationNodes("a")
	if _, err := d.Step(ctx, store, nodes, rotation.Request{Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}}); !errors.Is(err, rotation.ErrNoRotation) {
		t.Errorf("err = %v, want ErrNoRotation", err)
	}
	_, err := d.Step(ctx, store, nodes, rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: "nope"}, Declarations: secretstest.KubernetesDeclarations(), Begin: true})
	if _, ok := errors.AsType[*clustersecrets.ErrRotationRuns](err); ok || err == nil || !strings.Contains(err.Error(), "cluster lab declares no material or group nope") || store.Secrets().Rotating() {
		t.Errorf("err = %v, want a target nothing rotates refused and no rotation begun", err)
	}
	if _, err := d.Step(ctx, store, nodes, beginOSCA); err != nil {
		t.Fatal(err)
	}
	_, err = d.Step(ctx, store, nodes, rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true})
	if err == nil || !strings.Contains(err.Error(), "the OS CA rotates") || store.Secrets().RotationOf("lab") != nil {
		t.Errorf("err = %v, want the node CA's rotation refused beside the OS CA's", err)
	}
	if _, err := d.Step(ctx, store, nodes, rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: "cas"}, Declarations: secretstest.KubernetesDeclarations(), Begin: true}); err != nil {
		t.Fatal(err)
	}
	_, err = d.Step(ctx, store, nodes, rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Declarations: secretstest.KubernetesDeclarations(), Begin: true})
	if _, ok := errors.AsType[*clustersecrets.ErrRotationRuns](err); !ok {
		t.Errorf("err = %v, want ErrRotationRuns", err)
	}
}

// revokedB is when a revokingFlavor lists b as revoked.
var revokedB = time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)

// revokingFlavor lists revoked nodes, or fails to with err, and holds no node CA.
type revokingFlavor struct {
	revoked map[string]time.Time
	err     *error
}

func (revokingFlavor) Name() string { return "revoking" }
func (f revokingFlavor) Revoked(_ context.Context, _ flavor.Nodes, names []string, _ bool) ([]flavor.Revoked, error) {
	if f.err != nil && *f.err != nil {
		return nil, *f.err
	}
	var rs []flavor.Revoked
	for _, name := range names {
		if since, ok := f.revoked[name]; ok {
			rs = append(rs, flavor.Revoked{Node: name, Listed: true, Since: since})
		}
	}
	return rs, nil
}
func (revokingFlavor) Refresh(context.Context, flavor.Nodes, []flavor.Revoked) ([]flavor.Refreshed, []flavor.Revoked, error) {
	return nil, nil, nil
}
func (revokingFlavor) Admit(context.Context, flavor.Nodes, string, string, bool) error { return nil }
func (revokingFlavor) NodeCAHolders(flavor.Cluster) []string                           { return nil }
func (revokingFlavor) Prune(context.Context, flavor.Nodes, clustersecrets.Target) (string, error) {
	return "", nil
}

// A node a flavor lists as revoked takes no part and is named once.
func TestStepSkipsRevokedNodes(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	var said []string
	d.Flavors = flavor.Set{revokingFlavor{revoked: map[string]time.Time{"b": revokedB, "gone": {}}}}
	sayInto(d, &said)
	for range 3 {
		if _, err := d.Step(t.Context(), store, c.RotationNodes("a", "b"), beginOSCA); err != nil {
			t.Fatal(err)
		}
	}
	if osCAs(c.Nodes["b"]) != 1 {
		t.Error("the revoked node took the accept phase")
	}
	if n := slices.Index(said, "skipping b: revoked since 2026-10-23T12:00:00Z"); n < 0 || slices.Contains(said[n+1:], said[n]) || slices.ContainsFunc(said, func(l string) bool { return strings.Contains(l, "gone") }) {
		t.Errorf("said %q, want b skipped once and nothing of gone", said)
	}
}

// A revoked node passed only from a later Step of the phase, which reads no revocations again, is
// skipped all the same, and named once it is passed.
func TestStepSkipsARevokedNodeAddedMidPhase(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	var said []string
	d.Flavors = flavor.Set{revokingFlavor{revoked: map[string]time.Time{"b": revokedB}}}
	sayInto(d, &said)
	if _, err := d.Step(t.Context(), store, c.RotationNodes("a"), beginOSCA); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(said, func(l string) bool { return strings.HasPrefix(l, "skipping") }) {
		t.Fatalf("said %q before b was passed", said)
	}
	stepUntil(t, d, store, c.RotationNodes("a", "b"), beginOSCA, func(p rotation.Progress) bool { return p.WaitingFor.Proceed != nil })
	if osCAs(c.Nodes["b"]) != 1 {
		t.Error("the revoked node added mid-phase took the accept phase")
	}
	if !slices.Contains(said, "skipping b: revoked since 2026-10-23T12:00:00Z") {
		t.Errorf("said %q, want b skipped", said)
	}
}

// A node revoked while a phase waits, between two of its Steps, is sent nothing more of it, and
// named once.
func TestStepSkipsANodeRevokedMidPhase(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	revoked := map[string]time.Time{}
	var said []string
	d.Flavors = flavor.Set{revokingFlavor{revoked: revoked}}
	sayInto(d, &said)
	nodes := c.RotationNodes("a", "b")
	if _, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil {
		t.Fatal(err)
	}
	// b's delivery fails, so the phase waits for it.
	setDown(c.Nodes["b"], true)
	if p, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil || len(p.WaitingFor.Nodes) != 1 {
		t.Fatalf("%+v, %v; want the phase waiting for b", p, err)
	}
	setDown(c.Nodes["b"], false)
	revoked["b"] = revokedB
	c.TakeEvents()
	for range 2 {
		if _, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil {
			t.Fatal(err)
		}
	}
	if events := c.TakeEvents(); slices.ContainsFunc(events, func(e string) bool { return strings.HasPrefix(e, "b ") }) || osCAs(c.Nodes["b"]) != 1 {
		t.Errorf("events %v: the node revoked mid-phase was sent the phase", events)
	}
	if !store.Secrets().Rotation.Applied {
		t.Error("the accept phase was not applied without the revoked node")
	}
	if n := slices.Index(said, "skipping b: revoked since 2026-10-23T12:00:00Z"); n < 0 || slices.Contains(said[n+1:], said[n]) {
		t.Errorf("said %q, want b skipped once", said)
	}
}

// Without a flavor's list of revoked nodes no phase runs: the first read's error is the Step's, and
// a Driver that has not read the list in the rotation yet, as after a restart, fails the Step as
// one that did not start, also in a phase applied. IgnoreRevoked runs without the list.
func TestStepNeedsTheRevokedNodes(t *testing.T) {
	c, store, d := newLab(t, "a")
	readErr := errors.New("no control plane answered")
	d.Flavors = flavor.Set{revokingFlavor{err: &readErr}}
	nodes := c.RotationNodes("a")
	_, err := d.Step(t.Context(), store, nodes, beginOSCA)
	if e, ok := errors.AsType[*rotation.RevokedError](err); !ok || e.Flavor != "revoking" || store.Secrets().Rotation != nil {
		t.Fatalf("err = %v, want a RevokedError and no rotation begun", err)
	}
	readErr = nil
	stepUntil(t, d, store, nodes, beginOSCA, func(p rotation.Progress) bool { return p.WaitingFor.Proceed != nil })
	readErr = errors.New("no control plane answered")
	req := beginOSCA
	req.Proceed = rotation.ProceedSwitch
	d = &rotation.Driver{Client: d.Client, Flavors: d.Flavors}
	_, err = d.Step(t.Context(), store, nodes, req)
	if e, ok := errors.AsType[*rotation.PhaseError](err); !ok || e.Started || e.Rotation.Phase != clustersecrets.PhaseAccept || !errors.As(err, new(*rotation.RevokedError)) {
		t.Fatalf("err = %v, want the Step in the accept phase not started", err)
	}
	req.IgnoreRevoked = true
	if p, err := d.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionSwitch {
		t.Fatalf("with IgnoreRevoked: %+v, %v; want the switch saved", p, err)
	}
	if p, err := d.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionApplied {
		t.Errorf("with IgnoreRevoked: %+v, %v; want the switch applied", p, err)
	}
}

// A save of the phase applied that conflicts with another writer's saves nothing; the next Step
// records the phase applied without sending the nodes anything.
func TestStepConflictAfterTheNodes(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	ctx, nodes := t.Context(), c.RotationNodes("a", "b")
	if _, err := d.Step(ctx, store, nodes, beginOSCA); err != nil {
		t.Fatal(err)
	}
	store.Conflict = true
	if _, err := d.Step(ctx, store, nodes, beginOSCA); !errors.Is(err, rotation.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if store.Secrets().Rotation.Applied {
		t.Fatal("the conflicting step recorded the phase applied")
	}
	c.TakeEvents()
	if p, err := d.Step(ctx, store, nodes, beginOSCA); err != nil || p.Saved != rotation.TransitionApplied {
		t.Fatalf("%+v, %v; want the accept applied", p, err)
	}
	if events := c.TakeEvents(); len(events) != 0 {
		t.Errorf("the nodes were sent %v", events)
	}
}

// A node added at a pause, its phase applied, is sent the phase, after BeforePhase, and the phase
// is recorded applied again before the rotation moves on; an applied phase that sends no node
// anything runs no BeforePhase.
func TestStepConvergesANodeAddedAtAPause(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c")
	var before [][]string
	d.BeforePhase = func(_ context.Context, s clustersecrets.Secrets, names []string) {
		before = append(before, append([]string{string(s.Rotation.Phase)}, names...))
	}
	stepUntil(t, d, store, c.RotationNodes("a", "b"), beginOSCA, func(p rotation.Progress) bool { return p.WaitingFor.Proceed != nil })
	c.TakeEvents()
	before = nil
	req := beginOSCA
	req.Proceed = rotation.ProceedSwitch
	nodes := c.RotationNodes("a", "b", "c")
	if p, err := d.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionApplied {
		t.Fatalf("%+v, %v; want the accept recorded applied again", p, err)
	}
	if events := c.TakeEvents(); !slices.Equal(events, []string{"c trust"}) || osCAs(c.Nodes["c"]) != 2 {
		t.Errorf("events %v, c trusts %d OS CAs; want c sent both", events, osCAs(c.Nodes["c"]))
	}
	if want := [][]string{{"accept", "a", "b", "c"}}; !slices.EqualFunc(before, want, slices.Equal) {
		t.Errorf("BeforePhase ran for %v, want %v", before, want)
	}
	before = nil
	if p, err := d.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionSwitch {
		t.Fatalf("%+v, %v; want the switch saved", p, err)
	}
	if events := c.TakeEvents(); len(events) != 0 || len(before) != 0 {
		t.Errorf("the switch's Step sent %v, ran BeforePhase for %v; want nothing", events, before)
	}
}

// With IgnoreRevoked, a node an earlier Step skipped as revoked takes part.
func TestStepIgnoreRevokedTakesInSkippedNodes(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	d.Flavors = flavor.Set{revokingFlavor{revoked: map[string]time.Time{"b": {}}}}
	nodes := c.RotationNodes("a", "b")
	stepUntil(t, d, store, nodes, beginOSCA, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionApplied })
	if osCAs(c.Nodes["b"]) != 1 {
		t.Fatal("the revoked node took the accept phase")
	}
	req := beginOSCA
	req.IgnoreRevoked = true
	if _, err := d.Step(t.Context(), store, nodes, req); err != nil {
		t.Fatal(err)
	}
	if osCAs(c.Nodes["b"]) != 2 {
		t.Error("with IgnoreRevoked, the node skipped before did not take the accept phase")
	}
}

// beginOutOfBand ends or drops the rotation the store records and begins one of kind directly
// through the store, as another client would, its accept phase applied with applied.
func beginOutOfBand(t *testing.T, store rotation.Store, kind clustersecrets.Target, applied bool) {
	t.Helper()
	s, version, err := store.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// A node CA's rotation in its accept phase is dropped rather than ended: the nodes serve
	// certificates of the old node CA, which ending it would stop accepting.
	if r := s.Clusters["lab"].Rotation; r != nil && r.Target == clustersecrets.TargetNodeCA && r.Phase == clustersecrets.PhaseAccept {
		s.Clusters["lab"].NodeCA.Next = nil
		s.Clusters["lab"].Rotation = nil
	}
	for _, cluster := range []string{"", "lab"} {
		for err == nil && s.RotationOf(cluster) != nil && (s.RotationOf(cluster).Phase != clustersecrets.PhaseFinish || !s.RotationOf(cluster).Applied) {
			r := s.RotationOf(cluster)
			switch {
			case !r.Applied:
				err = s.RecordApplied(cluster, now)
			case r.Phase == clustersecrets.PhaseAccept:
				err = s.SwitchRotation(cluster)
			case r.Phase == clustersecrets.PhaseSwitch:
				err = s.RefreshRotation(cluster)
			default:
				err = s.FinishRotation(cluster)
			}
		}
		if err == nil && s.RotationOf(cluster) != nil {
			err = s.EndRotation(cluster)
		}
	}
	if err == nil {
		err = s.BeginRotation(kind, nil, now)
	}
	if err == nil && applied {
		err = s.RecordApplied(kind.Cluster, now)
	}
	if err == nil {
		err = store.Save(t.Context(), s, version, rotation.TransitionBegin)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// A Driver's memory is of one rotation: once the store records another, of another kind or begun
// anew in the same state, a node the old one skipped as revoked takes part again.
func TestStepForgetsAnotherRotation(t *testing.T) {
	beginNodeCA := rotation.Request{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true, Proceed: rotation.ProceedFinish}
	for _, tc := range []struct {
		name    string
		kind    clustersecrets.Target
		applied bool
		// event is what b is sent in the new rotation.
		event string
	}{
		{"another kind", clustersecrets.Target{Name: clustersecrets.TargetOSCA}, false, "b trust"},
		{"the same kind begun anew", clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, true, "b node certificate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, store, d := newLab(t, "a", "b")
			revoked := map[string]time.Time{"b": {}}
			d.Flavors = flavor.Set{revokingFlavor{revoked: revoked}}
			nodes := c.RotationNodes("a", "b")
			stepUntil(t, d, store, nodes, beginNodeCA, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionApplied })
			beginOutOfBand(t, store, tc.kind, tc.applied)
			delete(revoked, "b")
			c.TakeEvents()
			req := beginNodeCA
			req.Target = tc.kind
			stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
			if events := c.TakeEvents(); !slices.Contains(events, tc.event) {
				t.Errorf("events %v, want %q: the node skipped as revoked in the rotation before takes part", events, tc.event)
			}
		})
	}
}

// movingStore is a Store that another writer saves to right after the Step's Load, as a second
// Driver stepping the same Store would.
type movingStore struct {
	*rotationtest.Store
	t     *testing.T
	moved bool
}

func (m *movingStore) Load(ctx context.Context) (clustersecrets.Secrets, string, error) {
	s, version, err := m.Store.Load(ctx)
	if err == nil && !m.moved {
		m.moved = true
		if err := m.Store.Save(ctx, s, version, rotation.TransitionNone); err != nil {
			m.t.Fatal(err)
		}
	}
	return s, version, err
}

// A Step whose Store moved on between its Load and its deliveries delivers nothing and fails with
// ErrConflict; the next Step delivers.
func TestStepDeliversNothingOnceTheStoreMovedOn(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	nodes := c.RotationNodes("a", "b")
	if _, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil {
		t.Fatal(err)
	}
	c.TakeEvents()
	moving := &movingStore{Store: store, t: t}
	if _, err := d.Step(t.Context(), moving, nodes, beginOSCA); !errors.Is(err, rotation.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if events := c.TakeEvents(); len(events) != 0 {
		t.Errorf("the stale Step sent the nodes %v", events)
	}
	if osCAs(c.Nodes["a"]) != 1 || osCAs(c.Nodes["b"]) != 1 {
		t.Error("a node took the accept phase from the stale Step")
	}
	if _, err := d.Step(t.Context(), moving, nodes, beginOSCA); err != nil || osCAs(c.Nodes["a"]) != 2 {
		t.Errorf("the next Step: %v; a trusts %d OS CAs, want 2", err, osCAs(c.Nodes["a"]))
	}
}

// In an applied phase, BeforePhase runs again for a node passed after it ran, before that node is
// sent anything, with that node alone.
func TestStepBeforePhaseForANodeAddedLater(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c", "d")
	var before [][]string
	d.BeforePhase = func(_ context.Context, s clustersecrets.Secrets, names []string) {
		before = append(before, append([]string{string(s.Rotation.Phase)}, names...))
	}
	stepUntil(t, d, store, c.RotationNodes("a", "b"), beginOSCA, func(p rotation.Progress) bool { return p.WaitingFor.Proceed != nil })
	before = nil
	for _, nodes := range [][]rotation.Node{c.RotationNodes("a", "b", "c"), c.RotationNodes("a", "b", "c", "d")} {
		if p, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil || p.Saved != rotation.TransitionApplied {
			t.Fatalf("%+v, %v; want the accept recorded applied again", p, err)
		}
	}
	if want := [][]string{{"accept", "a", "b", "c"}, {"accept", "d"}}; !slices.EqualFunc(before, want, slices.Equal) {
		t.Errorf("BeforePhase ran for %v, want %v", before, want)
	}
	if osCAs(c.Nodes["d"]) != 2 {
		t.Error("d was not sent the accept phase")
	}
}

// Once the revoked nodes were read in the rotation, a read that fails, as while the control plane
// that answers it restarts, stops no Step: the nodes checked before take part with the list read
// then, the failure is said once, and the phase is applied and the rotation goes on.
func TestStepGoesOnWhileTheRevokedNodesCannotBeRead(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	readErr := error(nil)
	d.Flavors = flavor.Set{revokingFlavor{revoked: map[string]time.Time{"b": {}}, err: &readErr}}
	var said []string
	sayInto(d, &said)
	nodes := c.RotationNodes("a", "b")
	if _, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil {
		t.Fatal(err)
	}
	readErr = errors.New("connection refused")
	req := beginOSCA
	req.Proceed = rotation.ProceedFinish
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
	if osCAs(c.Nodes["a"]) != 1 || osCAs(c.Nodes["b"]) != 1 {
		t.Errorf("a trusts %d OS CAs, b %d; want a the new one alone and b, revoked, the old one", osCAs(c.Nodes["a"]), osCAs(c.Nodes["b"]))
	}
	line := "  the revoked nodes cannot be read: connection refused; the nodes checked before go on with the list read then, others wait for a read"
	if n := slices.Index(said, line); n < 0 || slices.Contains(said[n+1:], line) {
		t.Errorf("said %q, want the failed read said once", said)
	}
}

// A node first passed while the revoked nodes cannot be read waits, and takes part once a read
// passes and does not list it.
func TestStepHoldsANodeNoReadChecked(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	readErr := error(nil)
	d.Flavors = flavor.Set{revokingFlavor{revoked: map[string]time.Time{}, err: &readErr}}
	if _, err := d.Step(t.Context(), store, c.RotationNodes("a"), beginOSCA); err != nil {
		t.Fatal(err)
	}
	readErr = errors.New("connection refused")
	nodes := c.RotationNodes("a", "b")
	for range 2 {
		p, err := d.Step(t.Context(), store, nodes, beginOSCA)
		if err != nil {
			t.Fatal(err)
		}
		if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "b" || w[0].What != "the revoked nodes to be read, to check b" || p.Rotation.Applied {
			t.Fatalf("waiting for %+v, applied %v; want b held", w, p.Rotation.Applied)
		}
	}
	if osCAs(c.Nodes["b"]) != 1 || osCAs(c.Nodes["a"]) != 2 {
		t.Fatalf("a trusts %d OS CAs, b %d; want a sent the phase and b nothing", osCAs(c.Nodes["a"]), osCAs(c.Nodes["b"]))
	}
	readErr = nil
	if p, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil || p.Saved != rotation.TransitionApplied || osCAs(c.Nodes["b"]) != 2 {
		t.Errorf("%+v, %v; want b sent the phase and the accept applied once the read passes", p, err)
	}
}
