package runsetup_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// said records what run setup says, notes and warnings marked.
type said struct {
	mu    sync.Mutex
	lines []string
}

func (s *said) output() runsetup.Output {
	add := func(prefix string) func(string, ...any) {
		return func(format string, args ...any) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.lines = append(s.lines, prefix+fmt.Sprintf(format, args...))
		}
	}
	return runsetup.Output{Say: add(""), Note: add("note: "), Warn: add("warning: ")}
}

// lab is the cluster lab of the nodes named, each simulated.
func lab(t *testing.T, nodes ...string) (*deliver.Cluster, *simnode.Cluster) {
	t.Helper()
	var sims []*simnode.Node
	for _, n := range nodes {
		sims = append(sims, &simnode.Node{Name: n})
	}
	return delivertest.Cluster(t, nodes...), simnode.New("lab", nil, nil, sims...)
}

// TestReportSaysWhatTakeFound checks the lines of a token: fences it could not read, fences
// another executor raised, and the nodes it gave the trust bundle.
func TestReportSaysWhatTakeFound(t *testing.T) {
	var o said
	accepted := timestamppb.New(time.Date(2026, 12, 7, 10, 4, 31, 0, time.UTC))
	(&runsetup.Setup{Output: o.output()}).Report(engine.Taken{
		Fence:  client.Fence{Cluster: "lab", Generation: 8},
		Unread: map[string]error{"n3": errors.New("permission denied")},
		Newer: []engine.Observed{
			{Node: "n1", Fence: &nodev1.Fence{Cluster: "lab", Generation: 7, Executor: "controller", Accepted: accepted}},
			{Node: "n2", Fence: &nodev1.Fence{Cluster: "lab", Generation: 7, Executor: "controller", Accepted: accepted}},
		},
		TrustUpdated: []string{"n1"},
	}, 9)
	want := []string{
		"note: could not read the fence of n3, so the token may not exceed it: permission denied",
		"note: n1 and n2 accepted fence lab/7 from controller at 10:04:31; this run takes lab/8",
		"n1 gets trust generation 9, which it lacked",
	}
	if !slices.Equal(o.lines, want) {
		t.Errorf("lines =\n%q\nwant\n%q", o.lines, want)
	}
}

// TestTakeRequest carries the secrets' trust generation and name, none without secrets.
func TestTakeRequest(t *testing.T) {
	c, sim := lab(t, "n1")
	s := secretstest.Cluster(t, "lab", time.Now())
	r := (&runsetup.Setup{Nodes: sim, Cluster: c, Secrets: &s, SecretsName: "secrets.json", Executor: "test"}).TakeRequest([]string{"n1"}, nil)
	if r.Cluster != "lab" || r.Executor != "test" || r.TrustGeneration != s.TrustGeneration || r.Secrets != "secrets.json" || !slices.Equal(r.Read, []string{"n1"}) || r.Raise != nil {
		t.Errorf("TakeRequest = %+v", r)
	}
	if r := (&runsetup.Setup{Nodes: sim, Cluster: c, SecretsName: "x"}).TakeRequest(nil, nil); r.TrustGeneration != 0 || r.Secrets != "" {
		t.Errorf("TakeRequest without secrets = %+v", r)
	}
}

// TestFenceTakesTheNextToken takes a token over the cluster's nodes in a store and returns the
// context that carries it.
func TestFenceTakesTheNextToken(t *testing.T) {
	c, sim := lab(t, "n1")
	var o said
	setup := &runsetup.Setup{Nodes: sim, Cluster: c, Executor: "test", Output: o.output()}
	ctx, taken, err := setup.Fence(t.Context(), &engine.MemoryStore{}, []string{"n1"}, []string{"n1"})
	if err != nil {
		t.Fatal(err)
	}
	if taken.Fence.Cluster != "lab" || taken.Fence.Generation == 0 {
		t.Errorf("Fence took %v", taken.Fence)
	}
	if f, ok := client.FenceOf(ctx); !ok || f != taken.Fence {
		t.Errorf("the context carries %v, %v; want %v", f, ok, taken.Fence)
	}
	if len(o.lines) != 0 {
		t.Errorf("said %q", o.lines)
	}
}

// TestRunPendingClearsWhatSucceeds runs a pending revocation, which an image without a revoke
// phase completes at once, clears it, and warns when clearing fails.
func TestRunPendingClearsWhatSucceeds(t *testing.T) {
	c, sim := lab(t, "n1")
	s := secretstest.Cluster(t, "lab", time.Now())
	s.RecordPending("lab", []clustersecrets.PendingRevocation{{Name: "old"}}, time.Now())
	var o said
	var cleared []string
	setup := &runsetup.Setup{Nodes: sim, Cluster: c, Secrets: &s, Output: o.output(),
		ClearPending: func(_ context.Context, names []string) error { cleared = names; return nil }}
	setup.RunPending(t.Context())
	if !slices.Equal(cleared, []string{"old"}) || len(o.lines) != 0 {
		t.Errorf("cleared %q, said %q", cleared, o.lines)
	}
	setup.ClearPending = func(context.Context, []string) error { return errors.New("read-only") }
	setup.RunPending(t.Context())
	want := []string{"warning: the pending revocations of old succeeded, but the secrets file still records them: read-only"}
	if !slices.Equal(o.lines, want) {
		t.Errorf("said %q, want %q", o.lines, want)
	}
}

// TestOutputIsOptional runs setup that has something to say without any Output callback.
func TestOutputIsOptional(t *testing.T) {
	c, sim := lab(t, "n1")
	s := secretstest.Cluster(t, "lab", time.Now())
	s.RecordPending("lab", []clustersecrets.PendingRevocation{{Name: "old"}}, time.Now())
	setup := &runsetup.Setup{Nodes: sim, Cluster: c, Secrets: &s}
	setup.Report(engine.Taken{Unread: map[string]error{"n1": errors.New("denied")}, TrustUpdated: []string{"n1"}}, 2)
	setup.RunPending(t.Context()) // warns that nothing clears the revocation
}
