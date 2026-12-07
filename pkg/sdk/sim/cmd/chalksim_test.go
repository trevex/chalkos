// Package cmd is chalksim, the simulator's CLI, built as a test binary: a simulation runs in a
// synctest bubble, which needs a *testing.T. Its wrapper runs TestChalksim with the command's
// arguments after --:
//
//	chalksim run [--bundle DIR] [--model FILE] [--goldens DIR] [--update] SCENARIO|DIR...
//	chalksim explore [--bundle DIR] [--model FILE] [--seeds A-B] SCENARIO|DIR...
//	chalksim check [--bundle DIR] [--model FILE] SCENARIO|DIR...
//
// run simulates each scenario and checks its expectations and golden; explore runs each
// exploration over its seeds; check decodes and validates alone. A directory stands for every
// scenario file under it; model files there are skipped.
package cmd

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/sdk/sim"
)

// TestChalksim runs the command its arguments after -- give. Without one, as under go test, it
// passes: the go-unit check fails on a skipped test.
func TestChalksim(t *testing.T) {
	args := flag.Args()
	if len(args) == 0 {
		t.Log("chalksim: no command; run it as chalksim run|explore|check …")
		return
	}
	cmd, args := args[0], args[1:]
	fl := flag.NewFlagSet("chalksim "+cmd, flag.ContinueOnError)
	bundle := fl.String("bundle", os.Getenv("CHALKOS_BUNDLE"), "the bundle under test, a directory of orchestration.json and hooks.json")
	model := fl.String("model", "", "the flavor's model file, which replaces the scenarios' model")
	goldens := fl.String("goldens", "", "the directory the scenarios' golden files are relative to")
	seeds := fl.String("seeds", "", "the seeds an exploration runs, as 1-64; the scenario's own by default")
	if err := fl.Parse(args); err != nil {
		t.Fatal(err)
	}
	scenarios, err := scenarioFiles(fl.Args())
	if err != nil {
		t.Fatal(err)
	}
	if len(scenarios) == 0 {
		t.Fatalf("chalksim %s: no scenario", cmd)
	}
	for _, path := range scenarios {
		t.Run(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), func(t *testing.T) {
			sc, err := load(path, *bundle, *model, *goldens)
			if err != nil {
				t.Fatal(err)
			}
			switch cmd {
			case "check":
				if err := sc.Validate(); err != nil {
					t.Fatalf("%s: %v", path, err)
				}
			case "run":
				if sc.Explore != nil {
					t.Skip("an exploration; chalksim explore runs it")
				}
				sim.Simulate(t, sc)
			case "explore":
				if sc.Explore == nil {
					t.Skip("no exploration; chalksim run runs it")
				}
				var s []uint64
				if *seeds != "" {
					if s, err = sim.ParseSeeds(*seeds); err != nil {
						t.Fatal(err)
					}
				}
				sim.Explore(t, sc, s...)
			default:
				t.Fatalf("chalksim: %q is not run, explore or check", cmd)
			}
		})
	}
}

// scenarioFiles are the scenario files of the arguments: a file itself, a directory's YAML and
// JSON files of kind Scenario.
func scenarioFiles(args []string) ([]string, error) {
	var files []string
	for _, a := range args {
		info, err := os.Stat(a)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			files = append(files, a)
			continue
		}
		err = filepath.WalkDir(a, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if ext := filepath.Ext(path); ext != ".yaml" && ext != ".yml" && ext != ".json" {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if bytes.Contains(data, []byte("Scenario")) {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// load is the scenario of path, with the bundle and model the flags give, and its golden
// relative to goldens when that is set.
func load(path, bundle, model, goldens string) (sim.Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return sim.Scenario{}, err
	}
	sc, err := sim.Decode(data)
	if err != nil {
		return sim.Scenario{}, fmt.Errorf("%s: %w", path, err)
	}
	golden := sc.Golden
	if bundle != "" && sc.Bundle == "" {
		sc.Bundle = bundle
	}
	sc.Resolve(filepath.Dir(path))
	if goldens != "" && golden != "" {
		sc.Golden = filepath.Join(goldens, golden)
	}
	if model != "" {
		sc.ModelFile = model
	}
	if sc.ModelFile != "" {
		if sc.Model, err = sim.LoadModel(sc.ModelFile); err != nil {
			return sim.Scenario{}, fmt.Errorf("%s: model: %w", path, err)
		}
	}
	return sc, nil
}
