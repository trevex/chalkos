// Package e2e boots chalkos images in chalklab VMs. The dev shell sets the firmware, key and font
// variables; a test skips while another variable it needs is unset. nix/testing/env.nix says what
// each variable names, and nix/checks/e2e.nix sets them for each check.
package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/image"
	"github.com/chalkos-dev/chalkos/pkg/imagesign"
	"github.com/chalkos-dev/chalkos/pkg/lab"
	"github.com/chalkos-dev/chalkos/pkg/lab/labtest"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// TestMain sets the run up through labtest.Setup, which denies io_uring to the QEMU the tests
// start, as chalklab does, and copies the fixtures.
func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

// runTests runs the tests with a copy of the fixtures, which it removes once they ran.
func runTests(m *testing.M) int {
	dir, cleanup, err := labtest.Setup()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer cleanup()
	fixtures = dir
	return m.Run()
}

// fixtures is a copy of CHALKLAB_FIXTURES, the e2e clusters' fleet documents and config files,
// with the image directories the environment names linked where their fleet documents point; empty
// without CHALKLAB_FIXTURES.
var fixtures string

// The harness of package labtest, under the names the tests use.
var (
	requireEnv    = labtest.RequireEnv
	vmDir         = labtest.VMDir
	startVM       = labtest.StartVM
	bootVM        = labtest.BootVM
	startVMConfig = labtest.StartVMConfig
	poll          = labtest.Poll
	waitFor       = labtest.WaitFor
	runLogged     = labtest.RunLogged
	consoleFont   = labtest.ConsoleFont
	screenText    = labtest.ScreenText
	waitForScreen = labtest.WaitForScreen
)

// fleet documents maps the tests' short names to the fixtures' files of fleet documents, which
// chalkctl takes with --fleet.
var fleetFiles = map[string]string{
	"base":         "chalklab/chalkos.yaml",
	"added":        "chalklab/added.yaml",
	"destructive":  "chalklab/destructive.yaml",
	"shout":        "chalklab/shout.yaml",
	"upgrade":      "chalklab/upgrade.yaml",
	"upgrade-stay": "chalklab/upgrade-stay.yaml",
}

// fleetPath is the copied file of fleet documents of the name.
func fleetPath(name string) string {
	return filepath.Join(fixtures, fleetFiles[name])
}

// rootHash is the root hash of the store of the image directory the variable names, in hex, as
// its metadata.json gives it: an image is its root hash. chalkctl names an image by its first 12
// hex digits, and a slot's labels by its first 16.
func rootHash(t *testing.T, env string) string {
	t.Helper()
	md, err := schema.ReadMetadata(os.Getenv(env))
	if err != nil {
		t.Fatal(err)
	}
	return md.RootHash
}

type diskOpts struct {
	// imageEnv names the variable holding the image directory; empty means CHALKLAB_IMAGE_DIR.
	imageEnv string
	sign     bool
	mutate   func(t *testing.T, raw string, parts []image.Partition)
}

// prepareDisk returns a 16 GiB qcow2 overlay of the test image in dir, so first-boot repart has
// room for slot B, STATE, and VAR. An image to modify or sign is copied into dir first; otherwise
// the overlay is backed by the image itself, which QEMU only reads.
func prepareDisk(t *testing.T, dir string, o diskOpts) lab.VMDisk {
	t.Helper()
	ctx := context.Background()
	if o.imageEnv == "" {
		o.imageEnv = "CHALKLAB_IMAGE_DIR"
	}
	imageDir := os.Getenv(o.imageEnv)
	raw, err := image.FindRaw(imageDir)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := image.ReadPartitions(filepath.Join(imageDir, "repart-output.json"))
	if err != nil {
		t.Fatal(err)
	}

	if o.mutate != nil || o.sign {
		copied := filepath.Join(dir, "image.raw")
		if err := lab.CopySparse(ctx, raw, copied); err != nil {
			t.Fatal(err)
		}
		raw = copied
	}
	if o.mutate != nil {
		o.mutate(t, raw, parts)
	}
	if o.sign {
		esp, err := image.FindPartition(parts, "esp")
		if err != nil {
			t.Fatal(err)
		}
		keys := os.Getenv("CHALKLAB_SB_KEYS")
		if err := imagesign.SignImage(raw, esp.Offset, filepath.Join(keys, "db.key"), filepath.Join(keys, "db.crt")); err != nil {
			t.Fatal(err)
		}
	}

	disk := filepath.Join(dir, "disk.qcow2")
	if err := lab.CreateOverlay(ctx, raw, disk, "16G"); err != nil {
		t.Fatal(err)
	}
	return lab.VMDisk{Path: disk}
}

// signedImage signs a copy of the image directory the variable names in dir with the test's db
// key, as chalkbuild sign does, and returns the copy's path.
func signedImage(t *testing.T, dir, env string) string {
	t.Helper()
	keys := os.Getenv("CHALKLAB_SB_KEYS")
	out := filepath.Join(dir, strings.ToLower(env))
	if _, err := imagesign.SignDirectory(context.Background(), os.Getenv(env), out, filepath.Join(keys, "db.key"), filepath.Join(keys, "db.crt")); err != nil {
		t.Fatal(err)
	}
	return out
}

// prepareDataDisk creates the empty second disk chalklab-storage's config selects by its serial.
func prepareDataDisk(t *testing.T, dir string) lab.VMDisk {
	t.Helper()
	path := filepath.Join(dir, "data.qcow2")
	if err := lab.CreateDisk(context.Background(), path, "2G"); err != nil {
		t.Fatal(err)
	}
	return lab.VMDisk{Path: path, Serial: "chalk-data"}
}

var factRE = regexp.MustCompile(`CHALKTEST ([a-z0-9_]+)=(\S*)`)

// readFacts collects the probe's facts up to its final "done" fact.
func readFacts(t *testing.T, vm *lab.VM, timeout time.Duration) map[string]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	facts := map[string]string{}
	for {
		m, err := vm.Console.WaitFor(ctx, factRE)
		if err != nil {
			t.Fatalf("reading probe facts (so far %v): %v", facts, err)
		}
		if m[1] == "done" {
			return facts
		}
		facts[m[1]] = m[2]
	}
}

func assertFacts(t *testing.T, got, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("fact %s = %q, want %q (all facts: %v)", k, got[k], v, got)
		}
	}
}
