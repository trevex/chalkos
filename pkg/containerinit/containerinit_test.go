package containerinit

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/platform"
)

// fake is an initer whose mounts and exec are recorded, below a temporary root.
type fake struct {
	initer
	mounted []mount
	execd   []string
}

// targets are the targets of f's mounts, in order.
func (f *fake) targets() []string {
	var t []string
	for _, m := range f.mounted {
		t = append(t, m.target)
	}
	return t
}

// flags are the flags of the last mount at target, which hold for it.
func (f *fake) flags(target string) uintptr {
	var flags uintptr
	for _, m := range f.mounted {
		if m.target == target {
			flags = m.flags
		}
	}
	return flags
}

func newFake(t *testing.T, installed bool) (*fake, string) {
	t.Helper()
	root := t.TempDir()
	system := filepath.Join(t.TempDir(), "system")
	if installed {
		if err := os.MkdirAll(filepath.Join(root, "state"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := installstate.MarkInstalled(filepath.Join(root, "state"), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "etc", "chalkos"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(system, filepath.Join(root, systemLink)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "proc", "self", "cgroup"), "0::/\n")
	for _, dev := range []string{"tty", "tty1", "tty63", "null", "watchdog", "watchdog0"} {
		write(t, filepath.Join(root, "dev", dev), "")
	}
	f := &fake{}
	f.initer = initer{
		root: root,
		mount: func(source, target string, flags uintptr) error {
			f.mounted = append(f.mounted, mount{source, target, flags})
			return nil
		},
		exec:  func(path string, argv, _ []string) error { f.execd = append([]string{path}, argv...); return nil },
		newID: func() (string, error) { return "6d39973e-0000-4000-8000-000000000000", nil },
	}
	return f, system
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// container-init writes the start's boot ID and the system's links, makes its mounts in order,
// removes the host's terminals and watchdogs, and runs the system's systemd in its place.
func TestRun(t *testing.T) {
	f, system := newFake(t, true)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if id, _ := os.ReadFile(filepath.Join(f.root, platform.BootID)); string(id) != "6d39973e-0000-4000-8000-000000000000\n" {
		t.Errorf("boot ID %q", id)
	}
	for _, link := range []string{"run/current-system", "run/booted-system"} {
		if got, _ := os.Readlink(filepath.Join(f.root, link)); got != system {
			t.Errorf("%s leads to %q", link, got)
		}
	}
	want := []string{"/sys", "/sys/fs/cgroup", "/proc/sys", "/proc/sys", "/proc/sys/net", "/proc/sys/net", "/proc/sysrq-trigger", "/proc/sysrq-trigger",
		"/proc/irq", "/proc/irq", "/proc/bus", "/proc/bus", "/proc/fs", "/proc/fs", "/state", "/etc/machine-id", "/etc/machine-id", "/var", "/"}
	if got := f.targets(); !slices.Equal(got, want) {
		t.Errorf("mounted %q, want %q", got, want)
	}
	if !slices.Contains(f.mounted, mount{machineIDFile, "/etc/machine-id", unix.MS_BIND}) {
		t.Errorf("mounted %v, no bind of %s onto /etc/machine-id", f.mounted, machineIDFile)
	}
	for _, target := range []string{"/sys", "/proc/sys", "/proc/sysrq-trigger", "/proc/irq", "/proc/bus", "/proc/fs", "/etc/machine-id"} {
		if f.flags(target)&unix.MS_RDONLY == 0 {
			t.Errorf("%s is writable", target)
		}
	}
	for _, target := range []string{"/sys/fs/cgroup", "/proc/sys/net", "/state", "/var"} {
		if f.flags(target)&unix.MS_RDONLY != 0 {
			t.Errorf("%s is read-only", target)
		}
	}
	for _, target := range []string{"/state", "/var"} {
		if flags := f.flags(target); flags&unix.MS_NOEXEC == 0 || flags&unix.MS_NOSUID == 0 || flags&unix.MS_NODEV == 0 {
			t.Errorf("%s is not nosuid,nodev,noexec", target)
		}
	}
	for dev, kept := range map[string]bool{"tty": true, "null": true, "tty1": false, "tty63": false, "watchdog": false, "watchdog0": false} {
		if _, err := os.Stat(filepath.Join(f.root, "dev", dev)); (err == nil) != kept {
			t.Errorf("/dev/%s kept: %v, want %v", dev, err == nil, kept)
		}
	}
	if want := []string{system + "/systemd/lib/systemd/systemd", "/run/current-system/systemd/lib/systemd/systemd"}; !slices.Equal(f.execd, want) {
		t.Errorf("exec %q, want %q", f.execd, want)
	}
}

// container-init writes a machine ID to a STATE without one and keeps it at the next start.
func TestRunKeepsTheMachineID(t *testing.T) {
	f, _ := newFake(t, true)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.root, machineIDFile)
	id, _ := os.ReadFile(path)
	if !regexp.MustCompile(`^[0-9a-f]{32}\n$`).Match(id) {
		t.Fatalf("machine ID %q", id)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o444 {
		t.Errorf("machine ID mode %v, %v", info.Mode(), err)
	}
	// The next start's /run is empty again.
	if err := os.Remove(filepath.Join(f.root, platform.BootID)); err != nil {
		t.Fatal(err)
	}
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(path); string(again) != string(id) {
		t.Errorf("machine ID %q, then %q", id, again)
	}
}

// A /state without an installed node stops the container before anything changes.
func TestRunRefusesAnUninstalledState(t *testing.T) {
	f, _ := newFake(t, false)
	err := f.run()
	if err == nil || !strings.Contains(err.Error(), "chalkctl node state") {
		t.Errorf("run = %v", err)
	}
	if len(f.mounted) > 0 || f.execd != nil {
		t.Errorf("mounted %q, exec %q", f.targets(), f.execd)
	}
	if _, err := os.Stat(filepath.Join(f.root, platform.BootID)); err == nil {
		t.Error("wrote a boot ID")
	}
	if _, err := os.Stat(filepath.Join(f.root, machineIDFile)); err == nil {
		t.Error("wrote a machine ID")
	}
}

// A container in its host's cgroup namespace stops before anything changes: systemd would manage
// the host's cgroups.
func TestRunRefusesTheHostsCgroupNamespace(t *testing.T) {
	f, _ := newFake(t, true)
	write(t, filepath.Join(f.root, "proc", "self", "cgroup"), "0::/system.slice/docker-6d39973e.scope\n")
	err := f.run()
	if err == nil || !strings.Contains(err.Error(), "--cgroupns=private") {
		t.Errorf("run = %v", err)
	}
	if len(f.mounted) > 0 || f.execd != nil {
		t.Errorf("mounted %q, exec %q", f.targets(), f.execd)
	}
	if _, err := os.Stat(filepath.Join(f.root, platform.BootID)); err == nil {
		t.Error("wrote a boot ID")
	}
}

// A mount that fails stops the container: a privileged one would otherwise run on the host's
// writable /proc/sys.
func TestRunStopsAtAFailedMount(t *testing.T) {
	f, _ := newFake(t, true)
	f.mount = func(_, target string, _ uintptr) error {
		if target == "/proc/sys" {
			return errors.New("operation not permitted")
		}
		return nil
	}
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "/proc/sys") || f.execd != nil {
		t.Errorf("run = %v, exec %q", err, f.execd)
	}
}

func TestNewBootID(t *testing.T) {
	id, err := newBootID()
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Errorf("newBootID = %q, %v", id, err)
	}
}
