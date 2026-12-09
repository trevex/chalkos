package chalkctl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/operation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// The record keeps one entry per operation and set of files, replaces it when a run writes the
// same files again, forgets an entry by any of its files, drops entries whose files are gone,
// and gives the command that refreshes an entry.
func TestOutputsRecord(t *testing.T) {
	dir := t.TempDir()
	admin, ci := filepath.Join(dir, "admin.kubeconfig"), filepath.Join(dir, "ci.kubeconfig")
	for _, p := range []string{admin, ci} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	v := []operation.MaterialVersion{{Name: "ca", Issuer: "sha256:5b1d0e2a9c41", Trust: []string{"sha256:5b1d0e2a9c41"}}}
	rec, err := readOutputs(dir, "lab")
	if err != nil {
		t.Fatal(err)
	}
	ran := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	rec.put(outputEntry{Operation: "k8s/kubeconfig", Args: map[string]any{"user": "admin", "validity": "720h"}, Files: map[string]string{"kubeconfig": admin}, Materials: v, Ran: ran})
	rec.put(outputEntry{Operation: "k8s/kubeconfig", Args: map[string]any{"user": "ci", "groups": []any{"ci", "ops"}, "admin": true, "replicas": int64(3)}, Files: map[string]string{"kubeconfig": ci}, Materials: v, Ran: ran})
	rec.put(outputEntry{Operation: "k8s/kubeconfig", Args: map[string]any{"user": "admin", "validity": "24h"}, Files: map[string]string{"kubeconfig": admin}, Materials: v, Ran: ran.Add(time.Hour)})
	if err := rec.save(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "lab.outputs.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the record file: %v, %v", fi, err)
	}
	rec, err = readOutputs(dir, "lab")
	if err != nil || len(rec.Outputs) != 2 || rec.Outputs[1].Args["validity"] != "24h" {
		t.Fatalf("record %+v, %v", rec, err)
	}
	want := "chalkctl run k8s kubeconfig --cluster lab --admin --groups ci --groups ops --replicas=3 --user ci --kubeconfig " + ci + " --overwrite --secrets 'my secrets.age'"
	if got := rec.Outputs[0].refresh("lab", "my secrets.age"); got != want {
		t.Errorf("refresh %q", got)
	}
	if forgotten := rec.forget(ci); len(forgotten) != 1 || len(rec.Outputs) != 1 {
		t.Fatalf("forget: %v, left %d", forgotten, len(rec.Outputs))
	}
	os.Remove(admin)
	var said []string
	if !rec.dropGone(func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }) {
		t.Error("dropGone dropped none")
	}
	if len(rec.Outputs) != 0 || !slices.Equal(said, []string{"forgot k8s/kubeconfig " + admin + ": the file is gone"}) {
		t.Errorf("dropGone: %d left, said %q", len(rec.Outputs), said)
	}
}

// As a rotation.Outputs the record lists the entries of the materials named, each with its
// refresh command.
func TestOutputsRecordDerived(t *testing.T) {
	rec := &outputsRecord{Cluster: "lab", Outputs: []outputEntry{
		{Operation: "k8s/kubeconfig", Files: map[string]string{"kubeconfig": "/a"}, Materials: []operation.MaterialVersion{{Name: "ca"}}},
		{Operation: "k8s/token", Files: map[string]string{"token": "/b"}, Materials: []operation.MaterialVersion{{Name: "tokenKey"}}},
	}}
	got, err := recordOutputs{rec: rec, secrets: "s.age"}.Derived(context.Background(), []string{"ca", "proxyCA"})
	if err != nil || len(got) != 1 || got[0].ID != "/a" || got[0].Refresh != "chalkctl run k8s kubeconfig --cluster lab --kubeconfig /a --overwrite --secrets s.age" {
		t.Fatalf("derived %+v, %v", got, err)
	}
}

// certDescriptor gives the chalktest flavor the operation cert, which issues a client
// certificate from ca and so derives from it.
const certDescriptor = `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest", "commands": {"names": ["chalktest"]},
  "operations": {"cert": {"help": "Issue a client certificate", "derivesFrom": ["ca"],
    "args": {"type": "object", "properties": {"user": {"type": "string", "default": "admin"}}},
    "steps": [{"name": "leaf", "engine": "issue", "issue": {"from": "ca", "usages": ["client"], "subject": {"commonName": "args.user"}, "validity": "'1h'"},
      "output": {"name": "cert", "type": "credential", "file": {"default": "cert.pem"}}}]}}}`

// withCertOperation writes certDescriptor into the lab's images.
func withCertOperation(t *testing.T, l *rotationLab) {
	t.Helper()
	table := simnode.Table(t, secretstest.Flavor)
	for _, image := range []string{"cp-metal", "w-metal", "n-metal"} {
		writeFile(t, filepath.Join(l.ta.dir, "images", image, orchestration.File), certDescriptor)
		writeFile(t, filepath.Join(l.ta.dir, "images", image, hook.TableFile), string(table))
	}
}

// A run of an operation with derivesFrom that wrote a file records it beside the run record,
// with the versions it read; one written to standard output is not recorded, and chalkctl says
// so. runs outputs lists the record, runs forget drops an entry.
func TestRunRecordsItsOutputs(t *testing.T) {
	l := newRotationLab(t)
	withCertOperation(t, l)
	path := filepath.Join(t.TempDir(), "cert.pem")
	if err := l.run("run", "chalktest", "cert", "--user", "ci", "--cert", path); err != nil {
		t.Fatalf("cert: %v\n%s\n%s", err, l.ta.stderr, l.ta.stdout)
	}
	record := filepath.Join(l.ta.dir, "runs", "lab.outputs.json")
	if !strings.Contains(l.ta.stderr.String(), "recorded in "+record+": derives from ca, issued by sha256:") {
		t.Errorf("stderr lacks the record line:\n%s", l.ta.stderr)
	}
	l.ta.stderr.Reset()
	if err := l.run("run", "chalktest", "cert", "--cert", "-"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.ta.stderr.String(), "the cert went to standard output; chalkctl tracks outputs written to files alone") {
		t.Errorf("stderr:\n%s", l.ta.stderr)
	}
	l.ta.stdout.Reset()
	if err := l.ta.run(t.Context(), []string{"runs", "outputs", "--file", l.ta.fleetFile}); err != nil {
		t.Fatal(err)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "OUTPUT") || !strings.Contains(out, path+"  chalktest/cert  ca") || !strings.Contains(out, "current") {
		t.Errorf("runs outputs:\n%s", out)
	}
	// Once the accept phase is applied, ca issues from its new value and the output is stale.
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: "cas"}, secretstest.Declarations(), time.Now()); err != nil {
			return err
		}
		return s.RecordApplied(time.Now())
	})
	l.ta.stdout.Reset()
	if err := l.ta.run(t.Context(), []string{"runs", "outputs", "--file", l.ta.fleetFile}); err != nil {
		t.Fatal(err)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "stale: ca issues from sha256:") {
		t.Errorf("runs outputs after the accept phase:\n%s", out)
	}
	l.ta.stdout.Reset()
	if err := l.ta.run(t.Context(), []string{"runs", "forget", "--file", l.ta.fleetFile, path}); err != nil || !strings.Contains(l.ta.stdout.String(), "forgot chalktest/cert "+path) {
		t.Errorf("runs forget: %v\n%s", err, l.ta.stdout)
	}
	if err := l.ta.run(t.Context(), []string{"runs", "forget", "--file", l.ta.fleetFile, path}); err == nil || !strings.Contains(err.Error(), "tracks no output written to "+path) {
		t.Errorf("runs forget of a file forgotten: %v", err)
	}
}

// A rotation of the cas group says, once the accept phase is applied, which recorded outputs
// derive from ca, waits at its finish for them with their refresh commands, finishes once they
// were run again, and then advises refreshing them once more to drop the old CA.
func TestRotateWaitsForRecordedOutputs(t *testing.T) {
	l := newRotationLab(t)
	withCertOperation(t, l)
	path := filepath.Join(t.TempDir(), "admin.cert")
	run := func() {
		t.Helper()
		if err := l.run("run", "chalktest", "cert", "--cert", path, "--overwrite"); err != nil {
			t.Fatalf("cert: %v\n%s", err, l.ta.stderr)
		}
	}
	run()
	if err := l.rotate("lab/cas"); err != nil {
		t.Fatalf("rotate: %v\n%s", err, l.ta.stdout)
	}
	// The test app passes --secrets, which the commands repeat.
	refresh := "chalkctl run chalktest cert --cluster lab --cert " + path + " --overwrite --secrets " + filepath.Join(l.ta.dir, "secrets.json")
	out := l.ta.stdout.String()
	for _, want := range []string{
		"lab/cas: 1 output derives from ca, which issues from its new value now; refresh it before the finish:\n  " + refresh + "\n",
		"rotation lab/cas: the finish waits for 1 guard:\n  outputs: 1 output derived from ca was issued by the old value, which the finish stops trusting; refresh it:\n    " + refresh + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if l.phase() != "refresh applied" {
		t.Fatalf("phase %q, want the refresh applied", l.phase())
	}
	run()
	l.ta.stdout.Reset()
	if err := l.rotate("lab/cas", "--resume"); err != nil || l.phase() != "" {
		t.Fatalf("resume: %v, phase %q\n%s", err, l.phase(), l.ta.stdout)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "1 output still trusts the old value of ca besides the new one; refresh it to drop it:\n  "+refresh+"\n") {
		t.Errorf("no advice after the end:\n%s", out)
	}
}

// --finish-now passes the Outputs guard and names the outputs that stop working at the finish.
func TestRotateFinishNowPassesRecordedOutputs(t *testing.T) {
	l := newRotationLab(t)
	withCertOperation(t, l)
	path := filepath.Join(t.TempDir(), "admin.cert")
	if err := l.run("run", "chalktest", "cert", "--cert", path); err != nil {
		t.Fatalf("cert: %v\n%s", err, l.ta.stderr)
	}
	if err := l.rotate("lab/cas", "--finish-now"); err != nil || l.phase() != "" {
		t.Fatalf("rotate: %v, phase %q\n%s", err, l.phase(), l.ta.stdout)
	}
	want := "rotation lab/cas: --finish-now passes 1 guard without waiting for it:\n" +
		"  outputs: 1 output derived from ca stops working at the finish; refresh it afterwards:\n" +
		"    chalkctl run chalktest cert --cluster lab --cert " + path + " --overwrite --secrets " + filepath.Join(l.ta.dir, "secrets.json") + "\n"
	if out := l.ta.stdout.String(); !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}
