package chalkctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/config/slot"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/sdk"
	"github.com/trevex/chalkos/pkg/sdk/engine"
)

// nodeFence reads the generation of the fence s keeps on STATE; 0 without one.
func nodeFence(t *testing.T, s *chalkd.Server) uint64 {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.Paths.StateDir, "chalkd", "fence.json"))
	if os.IsNotExist(err) {
		return 0
	}
	var f struct{ Generation uint64 }
	if err != nil || json.Unmarshal(data, &f) != nil {
		t.Fatalf("the node's fence: %s, %v", data, err)
	}
	return f.Generation
}

// Each config apply takes the next token, which the node and the record beside the secrets file
// keep, the record with the delivery's run; the run lock refuses a second command meanwhile.
func TestConfigApplyTakesAToken(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	run := ta.runner(ta.startNode(t, s))
	for want := uint64(1); want <= 2; want++ {
		if err := run("config", "apply", "n1"); err != nil {
			t.Fatal(err)
		}
		if got := nodeFence(t, s); got != want {
			t.Errorf("after apply %d the node holds %d", want, got)
		}
		rec, err := engine.ReadRecord(filepath.Join(ta.dir, "runs"), "lab")
		if err != nil || rec == nil || rec.Fence.Generation != want {
			t.Fatalf("the record after apply %d: %+v, %v", want, rec, err)
		}
		if id := fmt.Sprintf("lab-%s-%d", rec.Started.Format("20060102"), want); rec.ID != id || rec.Kind != engine.KindDeliver || rec.State != engine.Succeeded || len(rec.Plan) != 1 || rec.Plan[0].Nodes["n1"].State != engine.Done {
			t.Errorf("the run after apply %d: %+v", want, rec)
		}
	}
	held, err := engine.OpenFileStore(filepath.Join(ta.dir, "runs"), "lab", "chalkctl upgrade lab-1 (pid 1)")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	err = run("config", "apply", "n1")
	if err == nil || !strings.Contains(err.Error(), "another command holds "+filepath.Join(ta.dir, "runs", "lab.lock")+": chalkctl upgrade lab-1 (pid 1); wait for it to end") {
		t.Errorf("apply while the lock is held: %v", err)
	}
}

// A node that took a newer token from another executor ends the command with exit status 75 and a
// line saying so; a node whose fence the record does not know is named before the run starts.
func TestStaleFenceExits75(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	cert, err := sdk.AdminCertificate(ta.secrets, "other", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raise := func(gen uint64) {
		conn, err := client.Dial(addr, client.Options{Verify: client.AnyCertificate(), Certificate: cert})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		ctx := client.WithFence(context.Background(), client.Fence{Cluster: "lab", Generation: gen, Executor: "chalkctl/alice@x1"})
		if _, err := conn.Fence(ctx, &nodev1.FenceRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	raise(40)
	var once sync.Once
	ta.setWrap(func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/ApplyConfig") {
				once.Do(func() { raise(100) })
			}
			h.ServeHTTP(w, r)
		})
	})
	var stderr bytes.Buffer
	ta.app.stderr = &stderr
	root := newCommand(ta.app)
	root.SetArgs(ta.withSecrets(ta.args([]string{"config", "apply", "n1"}, addr)))
	root.SetOut(ta.stdout)
	root.SetErr(&stderr)
	if status := Execute(context.Background(), root); status != 75 {
		t.Errorf("status %d, want 75:\n%s", status, stderr.String())
	}
	if !strings.Contains(stderr.String(), "chalkctl: n1 accepted fence lab/40 from chalkctl/alice@x1 at ") || !strings.Contains(stderr.String(), "; this run takes lab/41\n") {
		t.Errorf("no takeover notice:\n%s", stderr.String())
	}
	if !strings.HasSuffix(stderr.String(), "chalkctl: another run took over this cluster (fence lab/100); this run sent nothing else.\n  chalkctl runs describe --cluster lab --secrets "+filepath.Join(ta.dir, "secrets.json")+" shows what it did\n") {
		t.Errorf("no fenced line:\n%s", stderr.String())
	}
}

// chalkctl names its executor after the user and the host, with a suffix of its own, so two
// commands of one user on one machine are told apart.
func TestExecutorName(t *testing.T) {
	if got := executorName(); !regexp.MustCompile(`^chalkctl(/[^@#]+@[^#]+)?#[0-9a-f]{4}$`).MatchString(got) {
		t.Errorf("executorName() = %q", got)
	}
}

// A dry run changes nothing, so it takes no run lock and no token, and passes on a fenced node.
func TestConfigApplyDryRunTakesNoToken(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	run := ta.runner(ta.startNode(t, s))
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	runs := filepath.Join(ta.dir, "runs")
	held, err := engine.OpenFileStore(runs, "lab", "chalkctl upgrade lab-1 (pid 1)")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := run("config", "apply", "--dry-run", "n1"); err != nil {
		t.Errorf("a dry run while the lock is held: %v", err)
	}
	if got := nodeFence(t, s); got != 1 {
		t.Errorf("the node holds %d after the dry run, want 1", got)
	}
	if rec, err := engine.ReadRecord(runs, "lab"); err != nil || rec.Fence.Generation != 1 {
		t.Errorf("the record after the dry run: %+v, %v", rec, err)
	}
	// --staged --diff shows the difference and sends nothing either.
	if err := run("config", "apply", "--staged", "--diff", "n1"); err != nil {
		t.Errorf("--staged --diff while the lock is held: %v", err)
	}
	if got := nodeFence(t, s); got != 1 {
		t.Errorf("the node holds %d after --staged --diff, want 1", got)
	}
	if rec, err := engine.ReadRecord(runs, "lab"); err != nil || rec.Fence.Generation != 1 {
		t.Errorf("the record after --staged --diff: %+v, %v", rec, err)
	}
}

// A node whose fence names another cluster than the fleet documents' is refused before any node
// is raised: its address may reach another cluster's node, or it moved without a reinstall.
func TestFenceRefusesANodeOfAnotherCluster(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	raiseAs(t, ta, addr, "staging", 40)
	err := ta.runner(addr)("config", "apply", "n1")
	if err == nil || !strings.Contains(err.Error(), "n1 holds fence staging/40 of another cluster than lab; a node that moves to another cluster is reinstalled first") {
		t.Errorf("config apply = %v, want the node of another cluster refused", err)
	}
}

// A node whose fence cannot be read for another reason than not answering is named on standard
// error, and the command goes on without it, as without a node that is down.
func TestFenceNamesNodesItCouldNotRead(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	// The plan reads the node's status first, for the refresh of its materials; the second Status
	// is the fence's read, and the command reads the node's status later too.
	var mu sync.Mutex
	statuses := 0
	ta.setWrap(func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			refuse := false
			if strings.HasSuffix(r.URL.Path, "NodeService/Status") {
				mu.Lock()
				statuses++
				refuse = statuses == 2
				mu.Unlock()
			}
			if refuse {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				w.Write([]byte(`{"code":"permission_denied","message":"Status needs the reader role"}`))
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	if err := ta.runner(addr)("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	if got := ta.stderr.String(); !strings.Contains(got, "chalkctl: could not read the fence of n1, so the token may not exceed it: ") || !strings.Contains(got, "Status needs the reader role") {
		t.Errorf("stderr = %q", got)
	}
}

// raiseAs raises the node at addr to cluster/generation as another executor would.
func raiseAs(t *testing.T, ta *testApp, addr, cluster string, generation uint64) {
	t.Helper()
	cert, err := sdk.AdminCertificate(ta.secrets, "other", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := client.Dial(addr, client.Options{Verify: client.AnyCertificate(), Certificate: cert})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := client.WithFence(context.Background(), client.Fence{Cluster: cluster, Generation: generation, Executor: "chalkctl/alice@x1#3f9a"})
	if _, err := conn.Fence(ctx, &nodev1.FenceRequest{}); err != nil {
		t.Fatal(err)
	}
}

// The run directory is --runs-dir, else $CHALKOSRUNSDIR, else runs/ beside a secrets file read
// from a path, then $XDG_STATE_HOME/chalkos/runs, else ~/.local/state/chalkos/runs.
func TestRunsDirOrder(t *testing.T) {
	a := &app{home: "/home/alice"}
	secrets := func(path string) flavor.NodeFlags {
		var f flavor.NodeFlags
		f.Secrets.Path = path
		return f
	}
	t.Setenv(flavor.RunsDirEnv, "")
	if got := a.runsDirs(secrets("-")); !slices.Equal(got, []string{"/home/alice/.local/state/chalkos/runs"}) {
		t.Errorf("secrets from stdin without $XDG_STATE_HOME: %v", got)
	}
	a.stateHome = "/state"
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"-", []string{"/state/chalkos/runs"}},
		{"sops://vault/lab", []string{"/state/chalkos/runs"}},
		{"", []string{"/state/chalkos/runs"}},
		{"/lab/secrets.age", []string{"/lab/runs", "/state/chalkos/runs"}},
	} {
		if got := a.runsDirs(secrets(tc.path)); !slices.Equal(got, tc.want) {
			t.Errorf("secrets %q: %v, want %v", tc.path, got, tc.want)
		}
	}
	t.Setenv(flavor.RunsDirEnv, "/env/runs")
	if got := a.runsDirs(secrets("/lab/secrets.age")); !slices.Equal(got, []string{"/env/runs"}) {
		t.Errorf("with $%s: %v", flavor.RunsDirEnv, got)
	}
	f := secrets("/lab/secrets.age")
	f.RunsDir = "/flag/runs"
	if got := a.runsDirs(f); !slices.Equal(got, []string{"/flag/runs"}) {
		t.Errorf("with --runs-dir: %v", got)
	}
}

// Where runs/ beside the secrets file cannot be written, the run files go to
// $XDG_STATE_HOME/chalkos/runs, which the lock's message names; where that fails too, the error
// names --runs-dir and $CHALKOSRUNSDIR.
func TestRunsDirFallsBackToTheStateDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	t.Setenv(flavor.RunsDirEnv, "")
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	run := ta.runner(ta.startNode(t, s))
	ta.stateHome = filepath.Join(t.TempDir(), "state")
	if err := os.Chmod(ta.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(ta.dir, 0o700) })
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	fallback := filepath.Join(ta.stateHome, "chalkos", "runs")
	if rec, err := engine.ReadRecord(fallback, "lab"); err != nil || rec == nil || rec.Fence.Generation != 1 {
		t.Errorf("the record in %s: %+v, %v", fallback, rec, err)
	}
	held, err := engine.OpenFileStore(fallback, "lab", "chalkctl upgrade lab-1 (pid 1)")
	if err != nil {
		t.Fatal(err)
	}
	err = run("config", "apply", "n1")
	held.Close()
	if err == nil || !strings.Contains(err.Error(), "another command holds "+filepath.Join(fallback, "lab.lock")) {
		t.Errorf("while the fallback's lock is held: %v", err)
	}
	if err := os.MkdirAll(ta.stateHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(ta.stateHome, "chalkos")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ta.stateHome, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(ta.stateHome, 0o700) })
	err = run("config", "apply", "n1")
	if err == nil || !strings.Contains(err.Error(), "--runs-dir") || !strings.Contains(err.Error(), "$"+flavor.RunsDirEnv) {
		t.Errorf("neither directory writable: %v", err)
	}
}

// An install seeds the node from the newest record of every run directory, as a command writes to
// the state directory's while runs/ beside the secrets file is read-only, and an older record
// there would otherwise shadow it.
func TestReadRecordTakesTheNewest(t *testing.T) {
	t.Setenv(flavor.RunsDirEnv, "")
	dir := t.TempDir()
	a := &app{home: dir, stateHome: filepath.Join(dir, "state")}
	var f flavor.NodeFlags
	f.Secrets.Path = filepath.Join(dir, "lab", "secrets.age")
	save := func(runs string, generation uint64) {
		t.Helper()
		store, err := engine.OpenFileStore(runs, "lab", "test")
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		_, version, err := store.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Save(context.Background(), &engine.Record{APIVersion: engine.APIVersion, Cluster: "lab", Fence: engine.RecordFence{Cluster: "lab", Generation: generation}}, version); err != nil {
			t.Fatal(err)
		}
	}
	beside, state := filepath.Join(dir, "lab", "runs"), filepath.Join(dir, "state", "chalkos", "runs")
	save(state, 7)
	if rec, _, err := a.readRecord(f, "lab"); err != nil || rec.Fence.Generation != 7 {
		t.Errorf("the state directory's record alone: %+v, %v", rec, err)
	}
	save(beside, 3)
	if rec, _, err := a.readRecord(f, "lab"); err != nil || rec.Fence.Generation != 7 {
		t.Errorf("an older record beside the secrets file: %+v, %v", rec, err)
	}
	save(beside, 9)
	if rec, _, err := a.readRecord(f, "lab"); err != nil || rec.Fence.Generation != 9 {
		t.Errorf("a newer record beside the secrets file: %+v, %v", rec, err)
	}
}

// A command reads the nodes it plans from under the run lock: while another command holds it, the
// command fails before it sends the node anything.
func TestCommandsReadUnderTheRunLock(t *testing.T) {
	for _, tc := range []struct {
		cmd []string
		// kubernetes runs n1 as a Kubernetes control plane, whose flavor reads its revocations;
		// n2 adds a second control plane that does not answer, which a bootstrap asks first.
		kubernetes, n2 bool
	}{
		{cmd: []string{"bootstrap", "n1"}, kubernetes: true, n2: true},
		{cmd: []string{"config", "apply", "n1"}},
		{cmd: []string{"node", "renew", "n1"}, kubernetes: true},
		{cmd: []string{"node", "renew", "n1", "--ignore-revoked"}, kubernetes: true},
		{cmd: []string{"node", "reboot", "n1"}},
		{cmd: []string{"storage", "reset", "n1", "var", "--yes"}},
	} {
		cmd := tc.cmd
		t.Run(strings.Join(cmd, " "), func(t *testing.T) {
			ta := newTestApp(t)
			var s *chalkd.Server
			if tc.kubernetes {
				withKind(t, ta, k8s.KindControlPlane)
				s, _ = kubernetesNode(t, ta)
			} else {
				s, _ = installedNode(t, ta, []byte(`{}`))
			}
			addr := ta.startNode(t, s)
			args := ta.args(cmd, addr)
			if tc.n2 {
				fleetPath, err := os.ReadFile(ta.fleetFile)
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, ta.fleetFile, string(fleetPath)+"    n2: {address: 10.0.0.12, files: [nodes/n2.yaml]}\n")
				node, err := os.ReadFile(filepath.Join(ta.dir, "nodes", "n1.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(ta.dir, "nodes", "n2.yaml"), string(node))
				// Nothing listens on port 1 of the loopback address.
				args = append(cmd, "--fleet", ta.fleetFile, "--address", "n1="+addr, "--address", "n2=127.0.0.1:1")
			}
			held, err := engine.OpenFileStore(filepath.Join(ta.dir, "runs"), "lab", "chalkctl upgrade lab-1 (pid 1)")
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			err = ta.run(context.Background(), args)
			if err == nil || !strings.Contains(err.Error(), "another command holds") {
				t.Errorf("err = %v, want the run lock's refusal", err)
			}
			if got := ta.stderr.String(); got != "" {
				t.Errorf("stderr before the run lock was taken: %q", got)
			}
			ta.mu.Lock()
			defer ta.mu.Unlock()
			if len(ta.requests) != 0 {
				t.Errorf("the node was sent %v before the run lock was taken", slices.Sorted(maps.Keys(ta.requests)))
			}
		})
	}
}

// A rotation the secrets file does not permit is refused before chalkctl takes a token, so it
// raises no node's fence.
func TestRotateRefusesBeforeItTakesAToken(t *testing.T) {
	l := newRotationLab(t)
	for _, args := range [][]string{{"os-ca", "--resume"}, {"os-ca", "--finish"}} {
		if err := l.rotate(args...); err == nil || !strings.Contains(err.Error(), "records no rotation") {
			t.Errorf("rotate %v = %v, want the secrets file's refusal", args, err)
		}
	}
	if rec, err := engine.ReadRecord(filepath.Join(l.ta.dir, "runs"), "lab"); err != nil || rec != nil {
		t.Errorf("the record after the refusals: %+v, %v", rec, err)
	}
}

// A command a newer fence stopped says another run took over; only an engine run's says that runs
// describe shows what it did, as a one-off command, such as config confirm, keeps no record.
func TestFencedOutNamesTheRecordOfARun(t *testing.T) {
	detail, err := client.NewReasonDetail(reason.StaleFence, map[string]string{"fence": "lab/2", "accepted": "lab/9"})
	if err != nil {
		t.Fatal(err)
	}
	refusal := connect.NewError(connect.CodeFailedPrecondition, "fence lab/2 is older than lab/9").WithDetail(detail)
	took := "another run took over this cluster (fence lab/9); this run sent nothing else"
	// A node may accept a newer fence of another cluster; the hint names the run's own record.
	prodDetail, err := client.NewReasonDetail(reason.StaleFence, map[string]string{"fence": "lab/2", "accepted": "prod/100"})
	if err != nil {
		t.Fatal(err)
	}
	prod := connect.NewError(connect.CodeFailedPrecondition, "fence lab/2 is older than prod/100").WithDetail(prodDetail)
	describe := "chalkctl runs describe --cluster lab --runs-dir /srv/runs"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{refusal, took},
		{fencedRun{err: refusal, describe: describe}, took + ".\n  " + describe + " shows what it did"},
		{fencedRun{err: prod, describe: describe}, "another run took over this cluster (fence prod/100); this run sent nothing else.\n  " + describe + " shows what it did"},
	} {
		exit, ok := errors.AsType[*cli.Exit](fencedOut(tc.err))
		if !ok || exit.Status != exitFenced || !strings.HasSuffix(exit.Err.Error(), "\n"+tc.want) {
			t.Errorf("fencedOut(%T) = %v, want it to end with %q", tc.err, exit, tc.want)
		}
	}
}

// newerTrust has the node of s hold a trust generation two above the test secrets file's, as after
// a rotation or revocation another copy of the file finished, and returns the file's and the
// node's.
func newerTrust(t *testing.T, ta *testApp, s *chalkd.Server) (uint64, uint64) {
	t.Helper()
	b, err := sdk.TrustBundleOf(ta.secrets, "lab")
	if err != nil {
		t.Fatal(err)
	}
	b.Generation = ta.secrets.TrustGeneration + 2
	if err := s.Certificate.ReplaceTrust(b); err != nil {
		t.Fatal(err)
	}
	return ta.secrets.TrustGeneration, b.Generation
}

// TestApplyRefusesAStaleSecretsFile delivers nothing from a secrets file older than the trust a
// node holds.
func TestApplyRefusesAStaleSecretsFile(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, nil)
	addr := ta.startNode(t, s)
	file, node := newerTrust(t, ta, s)
	r.calls = nil
	err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr))
	want := fmt.Sprintf("the secrets file is stale: trust generation %d is older than %d, which n1 holds. A rotation or revocation finished with a newer copy of secrets.json; use that copy. Nothing was delivered", file, node)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("config apply = %v, want %q", err, want)
	}
	if v, _ := slot.Version(slotOf(t, s)); v == ta.configVersion(t) {
		t.Error("the stale secrets file's config was delivered")
	}
}

// TestApplyDeliversTrustANodeMissed gives a node that holds an older trust generation than the
// secrets file, as one unreachable when a revocation was pushed, the file's lists with config
// apply, and a dry run gives it nothing.
func TestApplyDeliversTrustANodeMissed(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	addr := ta.startNode(t, s)
	held, err := sdk.TrustBundleOf(ta.secrets, "lab")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Certificate.ReplaceTrust(held); err != nil {
		t.Fatal(err)
	}
	ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("alice", "", time.Now().Add(-time.Minute))
		return err
	})
	want := ta.readSecrets(t).TrustGeneration
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--dry-run"}, addr)); err != nil {
		t.Fatal(err)
	}
	if g := s.Certificate.TrustState().GetGeneration(); g == want {
		t.Fatal("a dry run delivered the lists")
	}
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatalf("%v\n%s", err, ta.stderr)
	}
	if st := s.Certificate.TrustState(); st.GetGeneration() != want || st.GetRevocationsVersion() != 2 {
		t.Errorf("n1 holds %v, want generation %d and revocations v2", st, want)
	}
	if line := fmt.Sprintf("n1 gets trust generation %d, which it lacked\n", want); !strings.Contains(ta.stdout.String(), line) {
		t.Errorf("stdout = %q, want %q", ta.stdout, line)
	}
}

// TestApplyDeliversTrustFromAReadOnlySecretsFile gives a node behind the trust generation of a
// secrets file chalkctl can't write the file's lists: the catch-up only reads the file.
func TestApplyDeliversTrustFromAReadOnlySecretsFile(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	addr := ta.startNode(t, s)
	held, err := sdk.TrustBundleOf(ta.secrets, "lab")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Certificate.ReplaceTrust(held); err != nil {
		t.Fatal(err)
	}
	ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("alice", "", time.Now().Add(-time.Minute))
		return err
	})
	want := ta.readSecrets(t).TrustGeneration
	path := readOnlySecrets(t, ta)
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1", "--secrets", path}, addr)); err != nil {
		t.Fatalf("%v\n%s", err, ta.stderr)
	}
	if g := s.Certificate.TrustState().GetGeneration(); g != want {
		t.Errorf("n1 holds trust generation %d, want %d", g, want)
	}
}
