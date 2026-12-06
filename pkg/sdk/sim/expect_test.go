package sim

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/sdk/engine"
)

// Each expectation that does not hold says what the simulation had instead.
func TestExpectationsThatFail(t *testing.T) {
	r := Simulate(t, lab(t))
	for _, c := range []struct {
		x    Expectation
		want string
	}{
		{Called("leader-transfer").On("db-1"), "no call matched; calls of leader-transfer: [\"hook leader-transfer on db-2 for db-2 with {\\\"away\\\":\\\"db-2\\\"}: RETRY\""},
		{Called("leader-transfer").Times(3), "it was called 2 times"},
		{Called("leader-transfer").Args(map[string]any{"away": "db-1"}), "no call matched"},
		{Called("leader-transfer").Result("DENIED"), "no call matched"},
		{Called("leader-transfer").After("reboot db-2"), "leader-transfer was never called there"},
		{Called("leader-transfer").Before("reboot db-9"), `"reboot db-9" never happened`},
		{NotCalled("drain").On("db-3"), "it was called 1 times"},
		{Order("reboot db-2", "reboot db-1"), `"reboot db-1" happened, but not after "reboot db-2"`},
		{Order("hang db-1"), `"hang db-1" never happened`},
		{Waves("upgrade", [][]string{{"db-2"}}), "stage upgrade planned [[db-1] [db-3] [db-2]]"},
		{Waves("upgrade", nil).Stage("other"), "run upgrade has no stage other"},
		{Rebooted("db-1"), "[db-1 db-2 db-3] rebooted"},
		{NotRebooted("db-3"), "db-3 rebooted"},
		{Released("db-1"), "[db-1 db-2 db-3] were released"},
		{RunEnds("upgrade", engine.Failed), "it ended Succeeded"},
		{RunEnds("upgrade", engine.Succeeded).Resumed(true), "it was resumed 0 times"},
		{Record("upgrade", "plan[0].nodes.db-2.state", "Failed"), "it is Done"},
		{Record("upgrade", "plan[3]", 1), "the record has no plan[3]"},
		{Trail("upgrade", "run: resumed", "run: paused"), `no line "run: paused" after line`},
		{Within("upgrade", time.Minute), "it took 4m30s"},
		{Called("drain").Reason("x"), "only RunEnds takes a reason"},
	} {
		err := r.check(c.x)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %s", c.x, err, c.want)
		}
	}
}

// failures is a testing.TB that keeps the errors it is given.
type failures struct {
	testing.TB
	errs []string
}

func (f *failures) Helper() {}
func (f *failures) Errorf(format string, args ...any) {
	f.errs = append(f.errs, fmt.Sprintf(format, args...))
}

// Expect reports each expectation that fails by its place and its description; Golden reports a
// golden that differs with a line diff and writes one with -update.
func TestExpectAndGolden(t *testing.T) {
	r := Simulate(t, lab(t))
	f := &failures{TB: t}
	r.Expect(f, Rebooted("db-1", "db-2", "db-3"), NotRebooted("db-2"))
	if len(f.errs) != 1 || !strings.HasPrefix(f.errs[0], "expectation 1, not rebooted [db-2]: db-2 rebooted") {
		t.Errorf("errors %q", f.errs)
	}

	path := filepath.Join(t.TempDir(), "upgrade.trail")
	want, err := os.ReadFile(filepath.Join("..", "engine", "orchestrationtest", "testdata", "acmedb", "expect.golden"))
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(want), "db-1: rebooting into acmedb-2", "db-1: rebooting into acmedb-9", 1)
	if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	f = &failures{TB: t}
	r.Golden(f, path)
	if len(f.errs) != 1 || !strings.Contains(f.errs[0], "-db-1: rebooting into acmedb-9\n+db-1: rebooting into acmedb-2\n") {
		t.Errorf("errors %q", f.errs)
	}
	if r.Trails() != string(want) {
		t.Errorf("one run's trails are not its trail:\n%s", r.Trails())
	}
}
