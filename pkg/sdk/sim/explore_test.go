package sim

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The exploration of testdata/explore.yaml keeps every invariant over its seeds and schedules.
func TestExplore(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "explore.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	Explore(t, sc)
}

// A seed decides the same faults on every run, whatever the goroutines' order; another seed
// others.
func TestExploreIsKeyed(t *testing.T) {
	sc, err := Load(filepath.Join("testdata", "explore.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sc.Explore.Faults.HookRetry, sc.Explore.Faults.Crash.Rate = 0.3, 0.2
	faults := func(seed uint64) []string {
		r, _ := simulateWith(t, sc, simOptions{seed: seed, explore: sc.Explore})
		return r.faults
	}
	a, b, c := faults(3), faults(3), faults(4)
	if len(a) == 0 || !slices.Equal(a, b) {
		t.Errorf("seed 3 fired %q, then %q", a, b)
	}
	if slices.Equal(a, c) {
		t.Errorf("seeds 3 and 4 fired the same faults %q", a)
	}
}

// Seeds read as ranges and lists.
func TestParseSeeds(t *testing.T) {
	got, err := ParseSeeds("1-3, 7,9-10")
	if err != nil || !slices.Equal(got, []uint64{1, 2, 3, 7, 9, 10}) {
		t.Errorf("ParseSeeds: %v, %v", got, err)
	}
	for _, bad := range []string{"x", "3-1", "1-"} {
		if _, err := ParseSeeds(bad); err == nil {
			t.Errorf("ParseSeeds(%q) took it", bad)
		}
	}
	sc := lab(t)
	sc.Explore = &ExploreSpec{Seeds: "x", Faults: FaultRates{HookRetry: 2}}
	err = sc.Validate()
	for _, want := range []string{`explore.seeds: seeds "x"`, "explore.faults.hookRetry: the rate 2 is not from 0 to 1"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
}
