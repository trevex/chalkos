package sim

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// A cluster from the record of a run whose executor crashed starts as the run left it: db-1,
// which it finished, runs the new image, and db-3, which took its activation, boots it next. A
// run that resumes the cluster continues the record and finishes the upgrade without rebooting
// db-1 again.
func TestFromRecord(t *testing.T) {
	crashed, err := Load(filepath.Join("testdata", "crash.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	crashed.Expect, crashed.Runs = nil, crashed.Runs[:1]
	rec := Simulate(t, crashed).Record("first")
	if rec == nil || rec.State != engine.Running {
		t.Fatalf("the crashed run's record: %+v", rec)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "record.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	sc := lab(t)
	sc.Hooks, sc.Health, sc.Images = nil, nil, nil
	sc.Clusters[0].From = path
	sc.Runs = []Run{{Name: "again", Resume: "lab"}}
	r := Simulate(t, sc)
	r.Expect(t,
		RunEnds("again", engine.Succeeded).Resumed(true),
		Rebooted("db-2", "db-3"),
		Order("resume lab", "reboot db-3"),
	)
	if !strings.Contains(r.Trail("again"), "db-1: runs acmedb-2") {
		t.Errorf("db-1 did not run the new image already:\n%s", r.Trail("again"))
	}

	sc.Images = []Image{{Name: "acmedb-2", Root: strings.Repeat("ab", 32)}}
	if err := sc.Validate(); err == nil || !strings.Contains(err.Error(), "the root of acmedb-2 that run "+rec.ID+" staged") {
		t.Errorf("an image of another root than the record's: %v", err)
	}
}
