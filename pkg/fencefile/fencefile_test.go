package fencefile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A record written reads back the same; a STATE without the file reads as no fence.
func TestWriteRead(t *testing.T) {
	dir := t.TempDir()
	if r, err := Read(dir); r != nil || err != nil {
		t.Fatalf("Read without a file = %+v, %v", r, err)
	}
	want := Record{Cluster: "lab", Generation: 43, Accepted: time.Date(2026, 12, 2, 10, 44, 31, 0, time.UTC), Executor: "chalkctl/alice@x1"}
	if err := Write(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Read(dir)
	if err != nil || got == nil || *got != want {
		t.Fatalf("Read = %+v, %v; want %+v", got, err, want)
	}
	if fi, err := os.Stat(filepath.Join(dir, Path)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v, %v", fi, err)
	}
	if got.Token() != "lab/43" {
		t.Errorf("Token = %q", got.Token())
	}
}

// A file that does not parse is an error that names it.
func TestReadCorrupt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, Path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"cluster\":"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := Read(dir); r != nil || err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("Read of a corrupt file = %+v, %v", r, err)
	}
}
