package sim

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/sdk/engine"
	"github.com/trevex/chalkos/pkg/sdk/simnode"
)

// epoch is where a bubble's clock starts.
var epoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// at is the virtual time since the start of the nth event of events that sel selects, and the
// event; it fails t when there is none.
func at(t *testing.T, events []simnode.Event, sel string) (time.Duration, simnode.Event) {
	t.Helper()
	tr, err := ParseTrigger(sel)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, e := range events {
		if tr.Event.Matches(e) {
			if seen++; seen >= max(tr.Event.Nth, 1) {
				return e.At.Sub(epoch), e
			}
		}
	}
	t.Fatalf("no event %q", sel)
	return 0, simnode.Event{}
}

// Each trigger fires at its event or time: a run starts at a time and another after a run's
// event, answers hold in their windows, a fault ends after its time, and health is degraded for a
// while after a boot, which pauses the run.
func TestTriggers(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "triggers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	r := Simulate(t, sc)
	events := r.Events("lab")
	for _, c := range []struct {
		sel  string
		want time.Duration
	}{
		{"run upgrade started", 90 * time.Second},
		{"up db-2", mustAt(t, events, "down db-2") + 20*time.Second},
		{"down db-2", mustAt(t, events, "stage db-3")},
		{"hook quorum on db-1 for db-3: OK", mustAt(t, events, "stage db-3") + 21*time.Second},
		{"hook drain on db-3#2", mustAt(t, events, "hook drain on db-3: RETRY") + 5*time.Second},
		{"run again started", mustAt(t, events, "run upgrade succeeded") + 5*time.Minute},
	} {
		if got, _ := at(t, events, c.sel); got != c.want {
			t.Errorf("%q at %v, want %v", c.sel, got, c.want)
		}
	}
	if _, e := at(t, events, "hook drain on db-3#2"); e.Result != "OK" {
		t.Errorf("db-3's second drain: %s", e)
	}
	if boot, paused := mustAt(t, events, "boot db-3"), mustAt(t, events, "run upgrade paused"); paused < boot || paused > boot+50*time.Second {
		t.Errorf("paused at %v, db-3 booted at %v", paused, boot)
	}
	if _, e := at(t, events, "run again started"); e.Executor != "bob" {
		t.Errorf("the second run's executor %q", e.Executor)
	}
	for _, run := range []string{"upgrade", "again"} {
		if rec := r.Record(run); rec == nil || rec.State != engine.Succeeded {
			t.Errorf("%s: %+v\n%s", run, rec, r.Trail(run))
		}
	}
}

func mustAt(t *testing.T, events []simnode.Event, sel string) time.Duration {
	t.Helper()
	d, _ := at(t, events, sel)
	return d
}

// A trigger that never fires is a problem of the simulation, and its run never starts; the
// simulation ends once nothing else is due.
func TestTriggerNeverFires(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "triggers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sc.Runs[1].At = mustTrigger(t, "reboot db-2#2")
	r, problems := simulate(t, sc)
	if want := []string{`runs[1].at: the trigger "reboot db-2#2" never fired`}; !slices.Equal(problems, want) {
		t.Errorf("problems %q, want %q", problems, want)
	}
	if r.Record("again") != nil || r.Record("upgrade").State != engine.Succeeded {
		t.Errorf("records %+v, %+v", r.Record("again"), r.Record("upgrade"))
	}
}

// A trigger of one cluster's event acts on another cluster at the same instant, and a cluster
// runs one run after another.
func TestTriggersAcrossClusters(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "upgrade.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sc.Hooks, sc.Health = nil, nil
	sc.Clusters = append(sc.Clusters, Cluster{Name: "lab2", Config: sc.Clusters[0].Config, Nodes: []Node{
		{Name: "solo", Facts: map[string]any{"member": true, "leader": false}},
		{Name: "solo-2", Facts: map[string]any{"member": true, "leader": true}},
	}})
	sc.Runs = append(sc.Runs,
		Run{Name: "solo-reboot", Cluster: "lab2", Kind: engine.KindReboot, Nodes: []string{"solo"}, At: mustTrigger(t, "boot db-3")},
		Run{Name: "later", Cluster: "lab2", Kind: engine.KindDeliver, At: mustTrigger(t, "run solo-reboot succeeded")})
	sc.Faults = []Fault{{Node: "solo", Do: Down, At: mustTrigger(t, "reboot db-1"), Lasting: 10 * time.Second}}
	r, problems := simulate(t, sc)
	if len(problems) > 0 {
		t.Errorf("problems %q", problems)
	}
	lab, lab2 := r.Events("lab"), r.Events("lab2")
	if down, reboot := mustAt(t, lab2, "down solo"), mustAt(t, lab, "reboot db-1"); down != reboot {
		t.Errorf("solo down at %v, db-1 rebooted at %v", down, reboot)
	}
	if up, down := mustAt(t, lab2, "up solo"), mustAt(t, lab2, "down solo"); up != down+10*time.Second {
		t.Errorf("solo up at %v, down at %v", up, down)
	}
	if started, boot := mustAt(t, lab2, "run solo-reboot started"), mustAt(t, lab, "boot db-3"); started != boot {
		t.Errorf("solo's reboot started at %v, db-3 booted at %v", started, boot)
	}
	for _, run := range []string{"upgrade", "solo-reboot", "later"} {
		if rec := r.Record(run); rec == nil || rec.State != engine.Succeeded {
			t.Errorf("%s: %+v\n%s", run, rec, r.Trail(run))
		}
	}
	if !strings.Contains(r.Trail("later"), "solo") {
		t.Errorf("later's trail:\n%s", r.Trail("later"))
	}
}
