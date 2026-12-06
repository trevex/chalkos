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

// revoke gives name in the store a cutoff at cutoff, or retires it with a zero cutoff, as node
// revoke does between Steps.
func revoke(t *testing.T, store rotation.Store, name string, cutoff time.Time) {
	t.Helper()
	s, version, err := store.Load(t.Context())
	if err == nil && cutoff.IsZero() {
		_, err = s.Retire(name)
	} else if err == nil {
		_, err = s.Revoke(name, "", cutoff)
	}
	if err == nil {
		err = store.Save(t.Context(), s, version, rotation.TransitionNone)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// A node whose certificate was issued before its name's cutoff, and a node whose name is
// retired, take no part and are named once; a node whose certificate was issued after its cutoff
// takes part.
func TestStepSkipsRevokedNodes(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c", "d")
	revokedAt := time.Now().Add(time.Hour)
	revoke(t, store, "b", revokedAt)
	cutoff := revokedAt.Truncate(time.Second).Add(time.Second)
	revoke(t, store, "c", time.Time{})
	revoke(t, store, "d", time.Now().Add(-time.Hour))
	var said []string
	sayInto(d, &said)
	nodes := c.RotationNodes("a", "b", "c", "d")
	for range 3 {
		if _, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil {
			t.Fatal(err)
		}
	}
	if osCAs(c.Nodes["b"]) != 1 || osCAs(c.Nodes["c"]) != 1 || osCAs(c.Nodes["d"]) != 2 {
		t.Errorf("b trusts %d OS CAs, c %d, d %d; want b and c skipped and d sent the accept phase", osCAs(c.Nodes["b"]), osCAs(c.Nodes["c"]), osCAs(c.Nodes["d"]))
	}
	b := fmt.Sprintf("skipping b: revoked: its certificate was issued %s, before the cutoff %s",
		pki.IssuedAt(c.Nodes["b"].Cert.Current().Leaf).UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339))
	for _, line := range []string{b, "skipping c: retired"} {
		if n := slices.Index(said, line); n < 0 || slices.Contains(said[n+1:], line) {
			t.Errorf("said %q, want %q once", said, line)
		}
	}
}

// A node whose name has a cutoff and whose certificate can't be read waits, sent nothing, and is
// skipped once its certificate is read as issued before the cutoff.
func TestStepHoldsARevokedNodeItCannotRead(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	revoke(t, store, "b", time.Now().Add(time.Hour))
	setDown(c.Nodes["b"], true)
	nodes := c.RotationNodes("a", "b")
	if _, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil {
		t.Fatal(err)
	}
	p, err := d.Step(t.Context(), store, nodes, beginOSCA)
	if err != nil {
		t.Fatal(err)
	}
	if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "b" || w[0].What != "b's certificate to be read, to check it against its cutoff" || p.Rotation.Applied {
		t.Fatalf("waiting for %+v, applied %v; want b held", w, p.Rotation.Applied)
	}
	setDown(c.Nodes["b"], false)
	if p, err := d.Step(t.Context(), store, nodes, beginOSCA); err != nil || p.Saved != rotation.TransitionApplied || osCAs(c.Nodes["b"]) != 1 {
		t.Errorf("%+v, %v; want the accept applied without b", p, err)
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

// A node added at a pause, its phase applied, is sent the phase, and the phase is recorded
// applied again before the rotation moves on.
func TestStepConvergesANodeAddedAtAPause(t *testing.T) {
	c, store, d := newLab(t, "a", "b", "c")
	stepUntil(t, d, store, c.RotationNodes("a", "b"), beginOSCA, func(p rotation.Progress) bool { return p.WaitingFor.Proceed != nil })
	c.TakeEvents()
	req := beginOSCA
	req.Proceed = rotation.ProceedSwitch
	nodes := c.RotationNodes("a", "b", "c")
	if p, err := d.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionApplied {
		t.Fatalf("%+v, %v; want the accept recorded applied again", p, err)
	}
	if events := c.TakeEvents(); !slices.Equal(events, []string{"c trust"}) || osCAs(c.Nodes["c"]) != 2 {
		t.Errorf("events %v, c trusts %d OS CAs; want c sent both", events, osCAs(c.Nodes["c"]))
	}
	if p, err := d.Step(t.Context(), store, nodes, req); err != nil || p.Saved != rotation.TransitionSwitch {
		t.Fatalf("%+v, %v; want the switch saved", p, err)
	}
	if events := c.TakeEvents(); len(events) != 0 {
		t.Errorf("the switch's Step sent %v; want nothing", events)
	}
}

// With IgnoreRevoked, a node an earlier Step skipped as revoked takes part.
func TestStepIgnoreRevokedTakesInSkippedNodes(t *testing.T) {
	c, store, d := newLab(t, "a", "b")
	revoke(t, store, "b", time.Time{})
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
// anew in the same state, a node the old one skipped as revoked takes part again once its cutoff
// is gone.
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
			revoke(t, store, "b", time.Now().Add(time.Hour))
			nodes := c.RotationNodes("a", "b")
			stepUntil(t, d, store, nodes, beginNodeCA, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionApplied })
			beginOutOfBand(t, store, tc.kind, tc.applied)
			unrevoke(t, store, "b")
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

// unrevoke drops name's cutoff in the store.
func unrevoke(t *testing.T, store rotation.Store, name string) {
	t.Helper()
	s, version, err := store.Load(t.Context())
	if err == nil {
		err = s.Unrevoke(name)
	}
	if err == nil {
		err = store.Save(t.Context(), s, version, rotation.TransitionNone)
	}
	if err != nil {
		t.Fatal(err)
	}
}
