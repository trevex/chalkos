package chalkctl

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// writeHandover writes a run record of the test cluster lab that says the controller at
// kubernetes://admin@lab/chalkos runs it, in runs/ beside the test's secrets file.
func writeHandover(t *testing.T, ta *testApp) {
	t.Helper()
	saveRecord(t, ta, &engine.Record{APIVersion: engine.APIVersion, Cluster: "lab",
		Fence:    engine.RecordFence{Cluster: "lab", Generation: 41, Executor: "chalkctl/nik@x1#3f9a"},
		Handover: &engine.Handover{To: "kubernetes://admin@lab/chalkos", At: time.Date(2026, 12, 10, 14, 2, 11, 0, time.UTC)}})
}

// saveRecord writes rec as the test cluster's run record in runs/ beside its secrets file.
func saveRecord(t *testing.T, ta *testApp, rec *engine.Record) {
	t.Helper()
	store, err := engine.OpenFileStore(filepath.Join(ta.dir, "runs"), "lab", "test")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Save(context.Background(), rec, ""); err != nil {
		t.Fatal(err)
	}
}

// A command that runs the cluster is refused once the controller runs it, and --take-over lets
// it through.
// install, which takes no run lock, is refused too.
func TestHandoverRefusesRuns(t *testing.T) {
	for _, cmd := range [][]string{{"node", "reboot", "n1", "-c", "lab"}, {"install", "n1", "-c", "lab", "--insecure"}} {
		t.Run(cmd[0], func(t *testing.T) {
			ta := newTestApp(t)
			writeHandover(t, ta)
			err := ta.run(t.Context(), ta.args(cmd, "127.0.0.1:1"))
			for _, want := range []string{"cluster lab is run by the chalkos controller at kubernetes://admin@lab/chalkos", "--take-over", "chalkctl cluster export"} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("%v, want an error naming %q", err, want)
				}
			}
			ta.stderr.Reset()
			err = ta.run(t.Context(), ta.args(append(cmd, "--take-over"), "127.0.0.1:1"))
			if err != nil && strings.Contains(err.Error(), "is run by the chalkos controller") {
				t.Fatalf("--take-over still refused: %v", err)
			}
			if !strings.Contains(ta.stderr.String(), "--take-over: running cluster lab although the chalkos controller at kubernetes://admin@lab/chalkos runs it") {
				t.Errorf("stderr:\n%s", ta.stderr)
			}
		})
	}
}

// A command that only reads warns and goes on. validate, which takes no secrets file, finds the
// run record through $CHALKOSRUNSDIR here.
func TestHandoverWarnsOnReads(t *testing.T) {
	for _, args := range [][]string{{"status", "-c", "lab", "--address", "127.0.0.1:1"}, {"validate", "-c", "lab"}} {
		t.Run(args[0], func(t *testing.T) {
			ta := newTestApp(t)
			writeHandover(t, ta)
			t.Setenv(flavor.RunsDirEnv, filepath.Join(ta.dir, "runs"))
			_ = ta.run(t.Context(), append(args, "--file", ta.fleetFile))
			if want := "warning: cluster lab is run by the chalkos controller at kubernetes://admin@lab/chalkos"; strings.Count(ta.stderr.String(), want) != 1 {
				t.Fatalf("stderr, want %q once:\n%s", want, ta.stderr)
			}
		})
	}
}

// runs describe names the handover.
func TestRunsDescribeShowsTheHandover(t *testing.T) {
	ta := newTestApp(t)
	writeHandover(t, ta)
	if err := ta.run(t.Context(), []string{"runs", "describe", "-c", "lab", "--file", ta.fleetFile}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 10, 14, 2, 11, 0, time.UTC).Local().Format("2006-01-02 15:04")
	if want := "handover: the chalkos controller at kubernetes://admin@lab/chalkos runs the cluster since " + at; !strings.Contains(ta.stdout.String(), want) {
		t.Fatalf("stdout, want %q:\n%s", want, ta.stdout)
	}
}
