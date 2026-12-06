package sim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/golden"
)

// Trails are the trails of every run that started, in the scenario's order: a run's trail alone
// for a scenario of one run, else each preceded by "== run <name>".
func (r *Result) Trails() string {
	if len(r.runs) == 1 {
		return r.trails[r.runs[0]]
	}
	var b strings.Builder
	for _, run := range r.runs {
		if trail, ok := r.trails[run]; ok {
			b.WriteString("== run " + run + "\n" + trail)
		}
	}
	return b.String()
}

// Golden compares Trails with the file at path and reports a line diff as an error of t; with
// go test -update it writes the file instead.
func (r *Result) Golden(t testing.TB, path string) {
	t.Helper()
	got := r.Trails()
	if golden.Updating() {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden %s: %v; go test -update writes it", path, err)
	}
	if d := golden.Diff(string(want), got); d != "" {
		t.Errorf("golden %s differs (-golden +trail):\n%s  to accept the new trail: go test -run '%s' -update", path, d, t.Name())
	}
}
