package deliver_test

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// out records what a front end reports.
type out struct {
	mu            sync.Mutex
	said, warned  []string
	diffs         map[string]deliver.Changes
	appliedToNode []string
}

func (o *out) output() deliver.Output {
	record := func(to *[]string) func(string, ...any) {
		return func(format string, args ...any) {
			o.mu.Lock()
			defer o.mu.Unlock()
			*to = append(*to, fmt.Sprintf(format, args...))
		}
	}
	return deliver.Output{
		Say:      record(&o.said),
		Warn:     record(&o.warned),
		WarnOnce: func(w string) { record(&o.warned)("%s", w) },
		Diff: func(node string, c deliver.Changes) {
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.diffs == nil {
				o.diffs = map[string]deliver.Changes{}
			}
			o.diffs[node] = c
		},
		Applied: func(node string, _ *nodev1.ApplyConfigResponse) { record(&o.appliedToNode)("%s", node) },
	}
}

// labNode is the cluster lab with n1, and a simulated n1 that runs its system disk alone.
func labNode(t *testing.T) (*deliver.Cluster, *client.Conn) {
	t.Helper()
	c := delivertest.Cluster(t, "n1")
	sim := simnode.New("lab", nil, nil, &simnode.Node{Name: "n1", Config: delivertest.SystemDisk, Version: "old"})
	conn, err := sim.Dial(t.Context(), "n1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return c, conn
}

// TestPrepareDiffSaysWhatChanges checks that a diff says what the delivery changes, shows the
// whole diff and builds no request.
func TestPrepareDiffSaysWhatChanges(t *testing.T) {
	c, conn := labNode(t)
	var o out
	f := &deliver.Front{Cluster: c, Options: deliver.Options{Staged: true, Diff: true}, Output: o.output()}
	p, err := f.Prepare(t.Context(), conn, "n1")
	if err != nil || p != nil {
		t.Fatalf("Prepare = %v, %v", p, err)
	}
	if want := []string{"n1: config 2 added, 0 removed, 0 changed"}; !slices.Equal(o.said, want) {
		t.Errorf("said %q, want %q", o.said, want)
	}
	if got := o.diffs["n1"].Summary(); got != "config 2 added, 0 removed, 0 changed" {
		t.Errorf("diff = %q", got)
	}
	if refresh, err := f.Refresh(t.Context(), conn, "n1"); refresh || err != nil {
		t.Errorf("Refresh of a diff = %v, %v", refresh, err)
	}
}

// TestPrepareBuildsTheRequest checks a staged delivery to a node without a staged image: the
// node holds it pending, so it carries no fallback secret, and staged config carries no
// materials.
func TestPrepareBuildsTheRequest(t *testing.T) {
	c, conn := labNode(t)
	var o out
	f := &deliver.Front{Cluster: c, Options: deliver.Options{Staged: true}, Output: o.output()}
	p, err := f.Prepare(t.Context(), conn, "n1")
	if err != nil {
		t.Fatal(err)
	}
	r := p.Request
	if !r.Staged || r.DryRun || r.Config != p.Delivery.Text || r.Materials != nil || r.FallbackSecret != "" {
		t.Errorf("request = %+v", r)
	}
	if p.Status.ConfigVersion != "old" || o.diffs != nil || len(o.warned) != 0 {
		t.Errorf("status %q, diffs %v, warnings %q", p.Status.ConfigVersion, o.diffs, o.warned)
	}
}

// TestPrepareRefusesMaterialsWithoutSecrets keeps chalkctl's wording: --materials needs the
// secrets file.
func TestPrepareRefusesMaterialsWithoutSecrets(t *testing.T) {
	c, conn := labNode(t)
	var o out
	f := &deliver.Front{Cluster: c, Options: deliver.Options{Staged: true, Materials: true}, Output: o.output()}
	if _, err := f.Prepare(t.Context(), conn, "n1"); err == nil || err.Error() != "n1: --materials needs the secrets file" {
		t.Errorf("Prepare = %v", err)
	}
}

// TestFrontRefusesANodeTheClusterLacks checks that the engine's calls refuse a node the fleet
// documents do not list.
func TestFrontRefusesANodeTheClusterLacks(t *testing.T) {
	c, conn := labNode(t)
	var o out
	f := &deliver.Front{Cluster: c, Output: o.output()}
	if _, _, err := f.Delivery(t.Context(), conn, "n9", 0); err == nil || err.Error() != "the cluster lab has no node n9; its nodes are n1" {
		t.Errorf("Delivery = %v", err)
	}
	if _, err := f.Refresh(t.Context(), conn, "n9"); err == nil {
		t.Error("Refresh of a node the cluster lacks")
	}
	f.Applied("n1", &nodev1.ApplyConfigResponse{})
	if !slices.Equal(o.appliedToNode, []string{"n1"}) {
		t.Errorf("Applied reached %q", o.appliedToNode)
	}
}
