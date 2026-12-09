package chalkctl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/sdk/operation"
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
