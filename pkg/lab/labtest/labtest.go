// Package labtest is the harness of end-to-end tests that boot chalkos images in chalklab VMs:
// chalkos's own and a flavor's. It sets a test run up (Setup), starts VMs with the test firmware
// and a TPM, creates labs through chalklab, runs chalkctl, and waits for what a test checks.
//
// The tests read what they boot from environment variables, which chalkosLib.e2eCheck sets for a
// flavor's check, and chalkos's own checks in nix/checks/e2e.nix: CHALKLAB_OVMF_CODE and
// CHALKLAB_OVMF_VARS, the firmware; CHALKLAB_CHALKLAB and CHALKLAB_CHALKCTL, the programs;
// CHALKLAB_SECRETS, the secrets file; CHALKLAB_FIXTURES, the fixtures' directory; and a variable
// per image directory. A test skips while a variable it needs is unset (RequireEnv).
package labtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/lab"
)

// FixtureImagesFile names, in the fixtures' directory, the file that maps where each of the
// fixtures' images points to the variable that names the image directory to link there.
const FixtureImagesFile = "images.json"

// FixtureSecretsFile names, in the copy of the fixtures' directory, the link to the secrets file
// CHALKLAB_SECRETS, which a lab's Cluster names in spec.secrets.file, relative to its cluster file.
const FixtureSecretsFile = "secrets.json"

// Setup prepares a run of the tests, as TestMain calls it before m.Run: it denies io_uring to the
// QEMU the tests start, as chalklab does, and copies CHALKLAB_FIXTURES to a new directory, with the
// image directories the environment names linked where the fixtures' images.json says, and
// CHALKLAB_SECRETS linked at secrets.json unless the fixtures hold that file. It returns
// the copy, empty without CHALKLAB_FIXTURES, and what removes it.
func Setup() (fixtures string, cleanup func(), err error) {
	if err := lab.DenyIOURing(); err != nil {
		return "", nil, err
	}
	dir, err := copyFixtures()
	if err != nil {
		return "", nil, err
	}
	return dir, func() {
		if dir != "" {
			os.RemoveAll(dir)
		}
	}, nil
}

// copyFixtures copies the fixtures to a new directory, which chalkctl may read beside the image
// directories it links there. It removes the copy when it fails.
func copyFixtures() (dir string, err error) {
	src := os.Getenv("CHALKLAB_FIXTURES")
	if src == "" {
		return "", nil
	}
	data, err := os.ReadFile(filepath.Join(src, FixtureImagesFile))
	if err != nil {
		return "", err
	}
	var images map[string]string
	if err := json.Unmarshal(data, &images); err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Join(src, FixtureImagesFile), err)
	}
	if dir, err = os.MkdirTemp("", "chalkos-fixtures-"); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
			dir = ""
		}
	}()
	if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
		return "", err
	}
	// The copy leaves out the images directories, such as image directories linked there to
	// validate the fixtures by hand: the environment names the images.
	stale, err := filepath.Glob(filepath.Join(dir, "*", "images"))
	if err != nil {
		return "", err
	}
	for _, d := range stale {
		if err := os.RemoveAll(d); err != nil {
			return "", err
		}
	}
	for link, env := range images {
		target := os.Getenv(env)
		if target == "" {
			continue
		}
		path := filepath.Join(dir, link)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.Symlink(target, path); err != nil {
			return "", err
		}
	}
	secrets := filepath.Join(dir, FixtureSecretsFile)
	if target := os.Getenv("CHALKLAB_SECRETS"); target != "" {
		if _, err := os.Lstat(secrets); errors.Is(err, os.ErrNotExist) {
			if err := os.Symlink(target, secrets); err != nil {
				return "", err
			}
		}
	}
	return dir, nil
}

// RequireEnv skips the test while a variable of names is unset.
func RequireEnv(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if os.Getenv(name) == "" {
			t.Skipf("%s not set", name)
		}
	}
}

// VMDir returns a short directory path because Unix socket paths are limited to 108 bytes.
// The directory is kept when the test fails, and the console tail is logged too because
// the directory is unreachable when the test runs in the Nix sandbox.
func VMDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("kept VM directory %s", dir)
			LogConsoleTail(t, filepath.Join(dir, "console.log"), 200)
			return
		}
		os.RemoveAll(dir)
	})
	return dir
}

// terminalControl matches what a serial console carries besides text: escape sequences of
// the firmware and of systemd, and carriage returns. Nix's build log shows a line that ends
// in a carriage return as an empty one.
var terminalControl = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b[]P^_X][^\x1b\x07]*(\x07|\x1b\\)?|\x1b[ -~]|\r`)

// LogConsoleTail logs the last n lines of the console log at path, without terminal control.
func LogConsoleTail(t testing.TB, path string, n int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	text := terminalControl.ReplaceAllString(string(data), "")
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	t.Logf("last %d lines of %s:\n%s", len(lines), path, strings.Join(lines, "\n"))
}

// StartVM starts a VM in dir with the firmware variables vars and the disks, as BootVM does.
func StartVM(t *testing.T, dir, vars string, disks ...lab.VMDisk) *lab.VM {
	t.Helper()
	return BootVM(t, lab.VMConfig{Dir: dir, FirmwareVars: vars, Disks: disks})
}

// BootVM starts a VM with the test firmware, a TPM, and the resources an image needs: 2 GiB of
// memory unless the configuration asks for another amount.
func BootVM(t testing.TB, c lab.VMConfig) *lab.VM {
	t.Helper()
	c.Name = "node"
	c.FirmwareCode = os.Getenv("CHALKLAB_OVMF_CODE")
	if c.MemoryMB == 0 {
		c.MemoryMB = 2048
	}
	c.CPUs = 2
	c.TPM = true
	return StartVMConfig(t, c)
}

// StartVMConfig starts a VM of c as it is, which a test made from another VM's configuration, and
// stops it when the test ends.
func StartVMConfig(t testing.TB, c lab.VMConfig) *lab.VM {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	vm, err := lab.StartVM(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { vm.Stop() })
	return vm
}

// Poll calls check every interval until it succeeds or timeout has passed, and returns check's
// last error.
func Poll(timeout, interval time.Duration, check func() error) error {
	deadline := time.Now().Add(timeout)
	for {
		err := check()
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(interval)
	}
}

// WaitFor polls check every 5 seconds and fails the test when it has not succeeded within
// timeout.
func WaitFor(t *testing.T, timeout time.Duration, what string, check func() error) {
	t.Helper()
	if err := Poll(timeout, 5*time.Second, check); err != nil {
		t.Fatalf("waiting for %s: %v", what, err)
	}
}

// RunLogged runs cmd and logs its output under its arguments.
func RunLogged(t testing.TB, cmd *exec.Cmd) (string, error) {
	t.Helper()
	out, err := cmd.CombinedOutput()
	t.Logf("%s %s:\n%s", filepath.Base(cmd.Path), strings.Join(cmd.Args[1:], " "), out)
	return string(out), err
}

// Chalkctl runs CHALKLAB_CHALKCTL with args, for at most ten minutes, and logs what it printed.
func Chalkctl(t testing.TB, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return ChalkctlContext(ctx, t, args...)
}

// ChalkctlContext is Chalkctl ended when ctx is.
func ChalkctlContext(ctx context.Context, t testing.TB, args ...string) (string, error) {
	t.Helper()
	return RunLogged(t, exec.CommandContext(ctx, os.Getenv("CHALKLAB_CHALKCTL"), args...))
}

// ConsoleFont is the font of the images' consoles, CHALKLAB_CONSOLE_FONT, with which a test reads
// a VM's screen.
func ConsoleFont(t *testing.T) *lab.Font {
	t.Helper()
	f, err := lab.ReadPSF(os.Getenv("CHALKLAB_CONSOLE_FONT"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// ScreenText is the text on the VM's screen, a line per row.
func ScreenText(vm *lab.VM, font *lab.Font) (string, error) {
	s, err := vm.Screen()
	if err != nil {
		return "", err
	}
	return strings.Join(font.Text(s), "\n"), nil
}

// WaitForScreen waits until the screen shows re and returns the last match; on a timeout it fails
// the test with the screen's text.
func WaitForScreen(t *testing.T, vm *lab.VM, font *lab.Font, re *regexp.Regexp, timeout time.Duration) []string {
	t.Helper()
	var text string
	var m []string
	err := Poll(timeout, 2*time.Second, func() error {
		var err error
		if text, err = ScreenText(vm, font); err != nil {
			return err
		}
		all := re.FindAllStringSubmatch(text, -1)
		if len(all) == 0 {
			return fmt.Errorf("the screen shows no %s", re)
		}
		m = all[len(all)-1]
		return nil
	})
	if err != nil {
		t.Fatalf("%v; the screen:\n%s", err, text)
	}
	return m
}

// RunChalklab runs CHALKLAB_CHALKLAB, with 30 minutes for a create to install the nodes, and logs
// what it printed.
func RunChalklab(t testing.TB, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	return RunLogged(t, exec.CommandContext(ctx, os.Getenv("CHALKLAB_CHALKLAB"), args...))
}

// Node is a node of a lab: its VM and where its chalkd answers, host:port.
type Node struct {
	VM   *lab.VM
	Addr string
}

// Lab is a lab StartLab created: its nodes by name, chalklab's record of it, what chalklab create
// printed and the lab's state directory, which holds its cluster files, chalkos.yaml.
type Lab struct {
	Nodes map[string]*Node
	Lab   *lab.Lab
	Out   string
	State string
}

// StartLab creates the lab of the lab file, whose metadata.name is name, through chalklab, which
// installs the nodes of each cluster with the secrets file its Cluster names, and attaches to their
// VMs; dir holds chalklab's state and the chalkctl contexts it registers, which chalkctl reads for
// the rest of the test. chalklab destroy removes the lab when the test ends, after the consoles of
// a test that failed are logged. args are chalklab create's further arguments.
func StartLab(t *testing.T, dir, name, labFile string, args ...string) *Lab {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	state, err := lab.StateDir(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Read before destroy removes it, so a create that failed logs the consoles too.
		l, _ := lab.ReadLab(state)
		if t.Failed() && l != nil {
			for _, n := range l.Nodes {
				LogConsoleTail(t, l.VMConfig(n).ConsolePath(), 200)
			}
		}
		if _, err := RunChalklab(t, "destroy"); err != nil {
			t.Errorf("chalklab destroy: %v", err)
		}
		if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("chalklab destroy left %s: %v", state, err)
		}
		if l != nil {
			for _, n := range l.Nodes {
				if lab.Running(l.VMConfig(n)) {
					t.Errorf("the VM of %s runs after chalklab destroy", n.Name)
				}
			}
		}
	})
	out, err := RunChalklab(t, append([]string{"create", "--lab", labFile}, args...)...)
	if err != nil {
		t.Fatalf("chalklab create: %v", err)
	}
	l, err := lab.ReadLab(state)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	nodes := map[string]*Node{}
	for _, n := range l.Nodes {
		vm, err := lab.AttachVM(ctx, l.VMConfig(n))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(vm.Detach)
		nodes[n.Name] = &Node{VM: vm, Addr: fmt.Sprintf("127.0.0.1:%d", n.ChalkdPort)}
	}
	return &Lab{Nodes: nodes, Lab: l, Out: out, State: state}
}
