package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	ctlflavor "github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
)

// TestStatusWithABrokenConfig reports the rest of the status when chalkctl cannot read the node's
// config from the cluster files.
func TestStatusWithABrokenConfig(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	ta.writeNode(t, n1SystemDisk, n1SystemDisk, n1Network)
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	out := ta.stdout.String()
	if !strings.Contains(out, "config none (cannot read the config the cluster files give it: ") || !strings.Contains(out, "platform metal") || !strings.Contains(out, "var") {
		t.Errorf("status = %q", out)
	}
}

// adviceStatus is the status of a node that runs config, with an image active in the inactive
// slot, known-good or not, and a trial of trial from previous when trial is set.
func adviceStatus(config string, knownGood bool, trial, previous string) *nodev1.StatusResponse {
	s := &nodev1.StatusResponse{ConfigVersion: config, Boot: &nodev1.BootStatus{
		Entry: "chalkos_4+1-2.efi", Staged: &nodev1.BootImage{RootHash: []byte{3}}, StagedState: nodev1.SlotState_SLOT_STATE_ACTIVE, StagedKnownGood: knownGood,
	}}
	if trial != "" {
		s.Trial = &nodev1.ConfigTrial{Version: trial, PreviousVersion: previous}
	}
	return s
}

// trialUnreadable is the status of a node whose trial record cannot be read.
func trialUnreadable(config string) *nodev1.StatusResponse {
	s := adviceStatus(config, false, "", "")
	s.TrialError = "parse chalkd/trial: unexpected end of JSON input"
	return s
}

const (
	unreadableAdvice = "the node takes no delivery until chalkctl config rollback w1 removes the record of a config's trial that cannot be read"
	upgradeAdvice    = "chalkctl upgrade w1 delivers it with the image new"
)

// TestStagedAdvice names the delivery that gives the staged slot the cluster files' config, and
// no delivery the running image or another staged image may refuse unsaid.
func TestStagedAdvice(t *testing.T) {
	runs := imageMatch{name: "new", runs: true}
	runsOther := imageMatch{name: "new", runs: true, other: "030303030303"}
	stages := imageMatch{name: "new", stages: true}
	elsewhere := imageMatch{name: "new"}
	knownGood := "the rollback image keeps the config it last ran while the boot of chalkos_4+1-2.efi is not found healthy"
	other := " if the image 030303030303 in the inactive slot, which is not the cluster files', accepts it too"
	for name, tc := range map[string]struct {
		s    *nodev1.StatusResponse
		img  imageMatch
		want string
	}{
		"running differs":              {adviceStatus("old", false, "", ""), runs, "chalkctl config apply w1 delivers it"},
		"running is the same":          {adviceStatus("want", false, "", ""), runs, "chalkctl config apply --staged w1 delivers it"},
		"known-good":                   {adviceStatus("want", true, "", ""), runs, knownGood},
		"known-good, running differs":  {adviceStatus("old", true, "", ""), runs, knownGood},
		"on trial":                     {adviceStatus("want", false, "want", "old"), runs, "the confirmation of its trial writes it: chalkctl config confirm w1"},
		"another on trial":             {adviceStatus("other", false, "other", "old"), runs, "the node takes no delivery until the trial of config other ends"},
		"trial rolled back":            {adviceStatus("old", false, "other", "old"), runs, "chalkctl config apply w1 delivers it"},
		"unreadable trial":             {trialUnreadable("old"), runs, unreadableAdvice},
		"the pool's image staged":      {adviceStatus("old", false, "", ""), stages, "chalkctl config apply --staged w1 delivers it"},
		"the pool's image in neither":  {adviceStatus("old", false, "", ""), elsewhere, upgradeAdvice},
		"neither, running is the same": {adviceStatus("want", false, "", ""), elsewhere, upgradeAdvice},
		"neither, known-good":          {adviceStatus("old", true, "", ""), elsewhere, knownGood},
		"neither, another on trial":    {adviceStatus("other", false, "other", "old"), elsewhere, "the node takes no delivery until the trial of config other ends"},
		"another image staged":         {adviceStatus("old", false, "", ""), runsOther, "chalkctl config apply w1 delivers it" + other},
		"another image staged, same":   {adviceStatus("want", false, "", ""), runsOther, "chalkctl config apply --staged w1 delivers it" + other},
	} {
		if got := stagedAdvice("w1", "want", tc.img, tc.s); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// TestRunningAdvice names config apply for the running slot only when the node runs the
// cluster files' image, which config apply checks the config against; otherwise the config comes
// with that image. A trial that holds deliveries back is named first.
func TestRunningAdvice(t *testing.T) {
	for name, tc := range map[string]struct {
		img  imageMatch
		s    *nodev1.StatusResponse
		want string
	}{
		"the pool's image runs":       {imageMatch{name: "new", runs: true}, adviceStatus("old", false, "", ""), "chalkctl config apply w1 delivers it"},
		"another image staged":        {imageMatch{name: "new", runs: true, other: "030303030303"}, adviceStatus("old", false, "", ""), "chalkctl config apply w1 delivers it if the image 030303030303 in the inactive slot, which is not the cluster files', accepts it too"},
		"the pool's image staged":     {imageMatch{name: "new", stages: true}, adviceStatus("old", false, "", ""), "it comes with the image new in the inactive slot"},
		"the pool's image known-good": {imageMatch{name: "new", knownGood: true}, adviceStatus("old", true, "", ""), "the node boots the image new next with the config it last ran; once it runs it, chalkctl config apply w1 delivers it"},
		"another image":               {imageMatch{name: "new"}, adviceStatus("old", false, "", ""), upgradeAdvice},
		"on trial":                    {imageMatch{name: "new", runs: true}, adviceStatus("old", false, "old", "older"), "the node takes no delivery until the trial of config old ends"},
		"on trial, another image":     {imageMatch{name: "new"}, adviceStatus("old", false, "old", "older"), "the node takes no delivery until the trial of config old ends"},
		"trial rolled back":           {imageMatch{name: "new", runs: true}, adviceStatus("old", false, "other", "old"), "chalkctl config apply w1 delivers it"},
		"trial rolled back, another":  {imageMatch{name: "new"}, adviceStatus("old", false, "other", "old"), upgradeAdvice},
		"unreadable trial":            {imageMatch{name: "new", runs: true}, trialUnreadable("old"), unreadableAdvice},
	} {
		if got := runningAdvice("w1", "want", tc.img, tc.s); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// TestStatusDecryptsNoSecretSource: status runs neither sops nor age for the Secret sources of
// the node's config, and says which command compares that config in place of comparing it.
func TestStatusDecryptsNoSecretSource(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	calls := noSOPS(t, ta)
	writeFile(t, filepath.Join(ta.dir, "nodes", "vault.yaml.age"), "not age at all")
	ta.writeNode(t, n1SystemDisk, n1Network, encryptedSecret)
	if err := ta.run(t.Context(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if out := ta.stdout.String(); !strings.Contains(out, "not compared with the cluster files', which take Secret values from sops or age sources that status does not decrypt; chalkctl config apply --diff n1 compares them") {
		t.Errorf("status = %q", out)
	}
	ctx := context.WithValue(t.Context(), secretSourcesKey{}, &secretSources{ctx: t.Context(), app: ta.app})
	c, err := ta.loadAt(ctx, ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	staged := nodeFleet{c: c, name: "n1"}.StagedConfigState(&nodev1.StatusResponse{StagedConfigVersion: "v1", Boot: &nodev1.BootStatus{}})
	if !strings.HasSuffix(staged, "; chalkctl config apply --staged --diff n1 compares them") {
		t.Errorf("staged config = %q", staged)
	}
	r := &statusRead{status: &nodev1.StatusResponse{ConfigVersion: "v1"}, compared: true, options: statusview.Options{Fleet: nodeFleet{c: c, name: "n1"}}}
	if got := r.configState(); got != notComparedEncrypted {
		t.Errorf("CONFIG column = %q, want %q", got, notComparedEncrypted)
	}
	r.status.Errors = []*nodev1.SectionError{{Section: "config"}}
	if got := r.configState(); got != statusview.Unknown {
		t.Errorf("CONFIG column of a node that could not read its config = %q, want %q", got, statusview.Unknown)
	}
	if _, err := os.Stat(calls); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("status ran sops: %v", err)
	}
}

// encryptedSecret is a Secret whose keys come from a sops and an age source next to n1's file.
const encryptedSecret = `apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: bgp}
spec: {sources: {password: 'sops://./fabric.enc.yaml#/bgp/password', other: 'age://./vault.yaml.age#/bgp/other'}}
`

// noSOPS puts a sops on PATH that records each run in the file it returns, and the sops file
// encryptedSecret names next to n1's file.
func noSOPS(t *testing.T, ta *testApp) string {
	t.Helper()
	calls := filepath.Join(ta.dir, "sops-calls")
	writeFile(t, filepath.Join(ta.dir, "sops"), "#!/bin/sh\necho run >> "+calls+"\nexit 1\n")
	if err := os.Chmod(filepath.Join(ta.dir, "sops"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", ta.dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeFile(t, filepath.Join(ta.dir, "nodes", "fabric.enc.yaml"), "sops: {}\n")
	return calls
}

// A section the node could not read counts as a problem in the summary line and in -o json, which
// carries the node's section error, and the rest of the status prints as before.
func TestStatusWithASectionError(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	writeFile(t, s.Paths.StorageStatus, "{")
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	out := ta.stdout.String()
	if !strings.Contains(strings.SplitN(out, "\n", 2)[0], "disks unknown") || !strings.Contains(out, "\ndisks unknown: parse ") || !strings.Contains(out, "platform metal") {
		t.Errorf("status = %q", out)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1", "-o", "json"}, addr)); err != nil {
		t.Fatal(err)
	}
	if out := ta.stdout.String(); !strings.Contains(out, `"disks unknown"`) || !strings.Contains(out, `"section":"disks"`) && !strings.Contains(out, `"section": "disks"`) {
		t.Errorf("status -o json = %s", out)
	}
}

// A flavor whose status hook could not be read keeps its error in -o json, with the blocks read
// before it.
func TestStatusJSONKeepsAFlavorError(t *testing.T) {
	r := &statusRead{name: "n1", status: &nodev1.StatusResponse{}, info: &nodev1.InfoResponse{}, options: statusview.Options{
		Flavor: &statusview.Flavor{Name: "chalktest", Blocks: []display.Block{{Line: "fixture: answering"}}, Err: errors.New("the node is unreachable")},
	}}
	s, err := r.json()
	if err != nil {
		t.Fatal(err)
	}
	if s.FlavorError != "the node is unreachable" || len(s.FlavorStatus.Blocks) != 1 {
		t.Errorf("flavorError = %q, flavorStatus = %+v", s.FlavorError, s.FlavorStatus)
	}
}

// A config the node could not read compares as unknown with the cluster files', not as differing.
func TestCompareUnreadConfig(t *testing.T) {
	c, err := (&app{}).loadAt(t.Context(), writeFleet(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	i := nodeFleet{c: c, name: "n1"}
	s := &nodev1.StatusResponse{Boot: &nodev1.BootStatus{Staged: &nodev1.BootImage{}}}
	if got := i.Compare(s); got.Config != statusview.Differs || got.StagedConfig != statusview.Differs {
		t.Fatalf("Compare of empty versions = %+v, want both differing", got)
	}
	s.Errors = []*nodev1.SectionError{{Section: "config", Message: "boom"}, {Section: "staged config", Message: "boom"}}
	if got := i.Compare(s); got.Config != statusview.Unknown || got.StagedConfig != statusview.Unknown {
		t.Errorf("Compare = %+v, want both unknown", got)
	}
	if p := statusview.Problems(s, statusview.Options{Fleet: i}); slices.Contains(p, "config not the cluster files'") || slices.Contains(p, "staged config not the cluster files'") {
		t.Errorf("Problems = %q", p)
	}
}

// TestClusterStatusOfOneOfTwoClusters prints the nodes of the cluster --cluster names, then its
// unfinished run with the --cluster that resumes it; without --cluster it is refused.
func TestClusterStatusOfOneOfTwoClusters(t *testing.T) {
	ta := newTestApp(t)
	addr := cannedNodeAt(t, ta)
	docs := testFleetYAML + otherCluster(t, testFleetYAML, "edge", "  flavor: router\n") +
		"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: edge}\nspec:\n  clusterRef: {name: edge}\n  imageName: test-metal\n  machines:\n    router: {address: 10.0.0.1}\n"
	writeFile(t, ta.fleetFile, docs)
	store, err := engine.OpenFileStore(filepath.Join(ta.dir, "runs"), "lab", "test")
	if err != nil {
		t.Fatal(err)
	}
	rec := &engine.Record{APIVersion: engine.APIVersion, ID: "lab-20261204-3", Cluster: "lab", Kind: engine.KindUpgrade, Executor: "chalkctl/alice@x1#3f9a",
		Fence: engine.RecordFence{Cluster: "lab", Generation: 3}, State: engine.Stopped}
	if _, err := store.Save(context.Background(), rec, ""); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if err := ta.run(context.Background(), []string{"status", "--file", ta.fleetFile, "--address", "n1=" + addr}); err == nil ||
		!strings.Contains(err.Error(), "the documents hold the clusters edge and lab; name one with --cluster") {
		t.Errorf("status without --cluster = %v", err)
	}
	if err := ta.run(context.Background(), []string{"status", "--file", ta.fleetFile, "--cluster", "lab", "--address", "n1=" + addr}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(ta.stdout.String()), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "CLUSTER  FLAVOR  NODE") ||
		!strings.HasPrefix(lines[1], "lab      -       n1") ||
		!strings.HasPrefix(lines[2], "run lab-20261204-3 (chalkctl/alice@x1#3f9a, fence lab/3): ") || !strings.HasSuffix(lines[2], "; resume with --resume --cluster lab") {
		t.Errorf("stdout =\n%s", ta.stdout)
	}
}

// TestClusterConfigsConcurrently reads the configs and images of a cluster's nodes at the same
// time, as status does for each node; go test -race reports the caches racing.
func TestClusterConfigsConcurrently(t *testing.T) {
	dir := t.TempDir()
	path := writeFleet(t, dir)
	nodes := testFleetYAML
	for _, n := range []string{"n2", "n3", "n4"} {
		nodes += "    " + n + ": {address: 10.0.0.11, files: [nodes/n1.yaml]}\n"
	}
	writeFile(t, path, nodes)
	// clusterOf leaves the configs unread, as a flavor's check of the cluster may not read them.
	a := &app{}
	docs, err := a.loadDocuments(context.Background(), ctlflavor.ClusterFlags{File: path})
	if err != nil {
		t.Fatal(err)
	}
	fc, err := docs.Cluster("lab")
	if err != nil {
		t.Fatal(err)
	}
	c := a.clusterOf(context.Background(), docs, fc)
	var wg sync.WaitGroup
	for _, name := range c.NodeNames() {
		wg.Go(func() {
			if _, _, err := c.image(name); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

// status reports, from the secrets file, the rotations that run and those due from their renewal
// window on, each with the command that rotates it, and the cluster's rotationPolicy.
func TestStatusReportsDueRotations(t *testing.T) {
	ta := newTestApp(t)
	c, err := (&app{}).loadAt(context.Background(), ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	if lines := rotationLines(ta.secrets, c, time.Now()); len(lines) != 0 {
		t.Errorf("fresh secrets: %q, want no line", lines)
	}
	later := time.Now().AddDate(30, 0, 0)
	lines := rotationLines(ta.secrets, c, later)
	nodeIssuer, err := sdk.Expiries(ta.secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Without a rotationPolicy the cluster rotates under the controller.
	want := fmt.Sprintf("rotation due: %s/node-issuer expires %s (renewal window since %s); rotationPolicy auto applies under the controller; run chalkctl rotate %s/node-issuer",
		c.name, nodeIssuer[1].NotAfter.UTC().Format(time.DateOnly), nodeIssuer[1].RenewAt.UTC().Format(time.DateOnly), c.name)
	if !slices.Contains(lines, want) || !strings.HasPrefix(lines[0], "rotation due: lab/ca expires ") {
		t.Errorf("lines %q, want the cluster CA's first and %q", lines, want)
	}
	s := ta.secrets
	if err := s.BeginRotation(clustersecrets.Target{Cluster: c.name, Name: "node-issuer"}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if lines := rotationLines(s, c, time.Now()); !slices.Equal(lines, []string{"rotation running: " + c.name + "/node-issuer, phase accept"}) {
		t.Errorf("lines %q, want the node issuer's rotation running", lines)
	}
	// A due target that rotates already is said to run, not to be due.
	if lines := rotationLines(s, c, later); len(lines) != 2 || !strings.HasPrefix(lines[1], "rotation due: lab/ca") {
		t.Errorf("lines %q, want the node issuer's rotation running and the cluster CA's due", lines)
	}
}
