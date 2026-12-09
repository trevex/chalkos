package revocation_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/revocation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// change is a change of the lists of the cluster lab of simulated nodes n1 and n2, whose store
// is in memory: writes counts Update's writes.
func change(t *testing.T) (*revocation.Change, *int) {
	t.Helper()
	s := secretstest.Cluster(t, "lab", time.Now())
	sim := simnode.New("lab", nil, nil, &simnode.Node{Name: "n1"}, &simnode.Node{Name: "n2"})
	writes := 0
	ch := &revocation.Change{Secrets: &s, Store: &engine.MemoryStore{}}
	ch.Setup = &runsetup.Setup{Nodes: sim.View("test"), Cluster: delivertest.Cluster(t, "n1", "n2"), Secrets: ch.Secrets,
		SecretsName: "secrets.json", Executor: "test"}
	ch.Update = func(_ context.Context, change func(*clustersecrets.Secrets) error) (clustersecrets.Secrets, error) {
		next, err := ch.Secrets.Clone()
		if err != nil {
			return clustersecrets.Secrets{}, err
		}
		if err := change(&next); err != nil {
			return *ch.Secrets, err
		}
		writes++
		return next, nil
	}
	return ch, &writes
}

// A revoke takes a token on every node, writes the cutoff once, moves the trust generation on and
// pushes the new trust to every node, which the simulated nodes refuse.
func TestRevokeWritesTheListsAndPushes(t *testing.T) {
	ch, writes := change(t)
	if err := ch.Fence(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f, ok := ch.Token(); !ok || f.Cluster != "lab" || f.Generation != 1 {
		t.Fatalf("token = %+v, %t", f, ok)
	}
	ch.RunPending(t.Context())
	var cutoff time.Time
	from, err := ch.Lists(t.Context(), func(s *clustersecrets.Secrets) error {
		e, err := s.Revoke("n2", "disk replaced", time.Now())
		cutoff = e.IssuedBefore
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if *writes != 1 || ch.Secrets.TrustGeneration != from+1 {
		t.Fatalf("writes %d, trust generation %d from %d", *writes, ch.Secrets.TrustGeneration, from)
	}
	if got, ok := ch.Secrets.CutoffOf("n2"); !ok || !got.Equal(cutoff) {
		t.Fatalf("cutoff = %v, %t", got, ok)
	}
	if !ch.Listed("n2") || ch.Listed("n9") {
		t.Fatal("Listed")
	}
	if pending, err := ch.Entry(t.Context(), "n2", false); err != nil || pending {
		t.Fatalf("Entry on a cluster without a revoke phase: pending %t, %v", pending, err)
	}
	rep, err := ch.Push(t.Context(), from)
	if rep.Asked != 2 || err == nil {
		t.Fatalf("push: %+v, %v", rep, err)
	}
}

// A change that changes nothing writes nothing and pushes nothing; without cluster documents a
// change writes the lists alone.
func TestUnchangedListsWriteNothing(t *testing.T) {
	ch, writes := change(t)
	if err := ch.Fence(t.Context()); err != nil {
		t.Fatal(err)
	}
	from, err := ch.Lists(t.Context(), func(*clustersecrets.Secrets) error { return revocation.ErrUnchanged })
	if !errors.Is(err, revocation.ErrUnchanged) || *writes != 0 {
		t.Fatalf("err %v, writes %d", err, *writes)
	}
	if rep, err := ch.Push(t.Context(), from); err != nil || rep.Asked != 0 {
		t.Fatalf("push of an unchanged generation: %+v, %v", rep, err)
	}
	ch.Setup = nil
	if err := ch.Fence(t.Context()); err != nil {
		t.Fatal(err)
	}
	from, err = ch.Lists(t.Context(), func(s *clustersecrets.Secrets) error { _, err := s.Retire("w7"); return err })
	if err != nil || *writes != 1 {
		t.Fatalf("without documents: %v, %d writes", err, *writes)
	}
	if rep, err := ch.Push(t.Context(), from); err != nil || rep.Asked != 0 {
		t.Fatalf("push without documents: %+v, %v", rep, err)
	}
}
