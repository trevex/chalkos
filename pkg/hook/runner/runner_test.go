package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/command"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

func program() Program {
	return Program{
		Name: "caught-up", CallID: "7f3a91c2",
		Argv: []string{"/nix/store/aaaa-acmedb-hooks/bin/acmedb-hooks", "--verbose"},
		Sandbox: map[string]any{
			"PrivateNetwork":          false,
			"RestrictAddressFamilies": []any{"AF_UNIX", "AF_INET"},
			"MemoryMax":               float64(268435456),
		},
		Env:     map[string]string{"CHALKOS_HOOK": "caught-up", "CHALKOS_CALL_ID": "7f3a91c2"},
		Timeout: 30 * time.Second,
	}
}

func TestSystemdArgv(t *testing.T) {
	p := program()
	unit, err := unitName(p)
	if err != nil || !regexp.MustCompile(`^chalkos-hook-caught-up-7f3a91c2-[0-9a-f]{8}\.service$`).MatchString(unit) {
		t.Fatalf("unit %q, %v", unit, err)
	}
	if other, _ := unitName(p); other == unit {
		t.Errorf("two calls of one call ID share the unit %s", unit)
	}
	got, err := Systemd{}.argv(p, unit, p.Timeout)
	if err != nil {
		t.Fatal(err)
	}
	// systemd keeps the program's arguments as they are, "${v}" too. The floor comes after
	// command.Hardened and before the hook's sandbox, which may widen it.
	want := []string{"systemd-run", "--pipe", "--wait", "--quiet", "--collect", "--expand-environment=no", "--unit=" + unit}
	want = append(want, command.Hardened...)
	want = append(want,
		"--property=PrivateTmp=yes",
		"--property=CapabilityBoundingSet=",
		"--property=AmbientCapabilities=",
		"--property=DevicePolicy=closed",
		"--property=TemporaryFileSystem=/state:ro",
	)
	want = append(want,
		"--property=MemoryMax=268435456",
		"--property=PrivateNetwork=no",
		"--property=RestrictAddressFamilies=AF_UNIX AF_INET",
		"--property=RuntimeMaxSec=30000ms",
		"--setenv=CHALKOS_CALL_ID=7f3a91c2",
		"--setenv=CHALKOS_HOOK=caught-up",
		"--", "/nix/store/aaaa-acmedb-hooks/bin/acmedb-hooks", "--verbose")
	if !slices.Equal(got, want) {
		t.Errorf("argv\n%q\nwant\n%q", got, want)
	}
}

// A staged hook runs from the staged image's store, its program's links followed within it.
func TestSystemdArgvStaged(t *testing.T) {
	store := filepath.Join(t.TempDir(), "nix", "store")
	if err := os.MkdirAll(filepath.Join(store, "y/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(store, "aaaa-acmedb-hooks/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "y/bin/hooks"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nix/store/y/bin/hooks", filepath.Join(store, "aaaa-acmedb-hooks/bin/acmedb-hooks")); err != nil {
		t.Fatal(err)
	}
	p := program()
	p.Store = store
	got, err := Systemd{}.argv(p, "u.service", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tail := []string{"--property=RuntimeMaxSec=1000ms", "--property=BindReadOnlyPaths=" + store + ":/nix/store",
		"--property=ExecPaths=" + store}
	i := slices.Index(got, tail[0])
	if i < 0 || !slices.Equal(got[i:i+3], tail) {
		t.Errorf("argv %q lacks %q", got, tail)
	}
	if end := got[len(got)-3:]; !slices.Equal(end, []string{"--", store + "/y/bin/hooks", "--verbose"}) {
		t.Errorf("argv ends %q", end)
	}
}

func TestSystemdArgvRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(p *Program)
		want string
	}{
		"a map":         {func(p *Program) { p.Sandbox["X"] = map[string]any{"a": "b"} }, "sandbox setting X"},
		"a newline":     {func(p *Program) { p.Sandbox["X"] = "a\nb" }, "sandbox setting X"},
		"a bad setting": {func(p *Program) { p.Sandbox["X=Y"] = "a" }, `sandbox setting "X=Y"`},
		"a bad name":    {func(p *Program) { p.Name = "Caught_up" }, "hook name"},
		"a bad call":    {func(p *Program) { p.CallID = "x/y" }, "call ID"},
	} {
		t.Run(name, func(t *testing.T) {
			p := program()
			tc.edit(&p)
			_, err := unitName(p)
			if err == nil {
				_, err = (Systemd{}).argv(p, "u.service", time.Second)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// fakeSystemdRun puts a systemd-run on PATH that records its unit and runs until it is killed.
func fakeSystemdRun(t *testing.T) (units func() []string) {
	t.Helper()
	bin := t.TempDir()
	calls := filepath.Join(bin, "units")
	script := "#!/bin/sh\nfor a; do case $a in --unit=*) echo \"${a#--unit=}\" >>" + calls + " ;; esac; done\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return func() []string {
		data, _ := os.ReadFile(calls)
		return strings.Fields(string(data))
	}
}

// A cancelled call stops its own unit at once, not another call's of the same call ID.
func TestSystemdStopsTheUnitOnCancel(t *testing.T) {
	units := fakeSystemdRun(t)
	stops := make(chan string, 4)
	prev := stopUnit
	stopUnit = func(unit string) { stops <- unit }
	t.Cleanup(func() { stopUnit = prev })

	p := program()
	p.Timeout = time.Hour
	first, cancelFirst := context.WithCancel(context.Background())
	second, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	done := make(chan error, 2)
	go func() { _, err := (Systemd{}).Run(first, p, io.Discard); done <- err }()
	go func() { _, err := (Systemd{}).Run(second, p, io.Discard); done <- err }()
	testwait.Eventually(t, "both units start", func() bool { return len(units()) == 2 })
	cancelFirst()
	if err := <-done; err == nil {
		t.Error("a cancelled call succeeded")
	}
	stopped := <-stops
	started := units()
	if !slices.Contains(started, stopped) || started[0] == started[1] {
		t.Errorf("stopped %s of %q", stopped, started)
	}
	cancelSecond()
	<-done
	if other := <-stops; other == stopped {
		t.Errorf("both calls stopped %s", stopped)
	}
}

// A call that ends by itself stops no unit.
func TestSystemdLeavesAFinishedUnit(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte("#!/bin/sh\necho '{}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	prev := stopUnit
	stopUnit = func(unit string) { t.Errorf("stopped %s", unit) }
	t.Cleanup(func() { stopUnit = prev })
	ctx, cancel := context.WithCancel(context.Background())
	if out, err := (Systemd{}).Run(ctx, program(), io.Discard); err != nil || string(out) != "{}\n" {
		t.Errorf("Run = %q, %v", out, err)
	}
	cancel()
}

// A hook granted materials loads their directory as its credentials.
func TestSystemdArgvMaterials(t *testing.T) {
	p := program()
	p.Materials = "/run/chalkos/hooks/materials/caught-up"
	got, err := Systemd{}.argv(p, "u.service", p.Timeout)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "--property=LoadCredential=material:/run/chalkos/hooks/materials/caught-up") {
		t.Errorf("argv %q", got)
	}
	// systemd hides the other units' credentials below /run/credentials itself and mounts the
	// hook's own there; a property of chalkd's own for /run/credentials would keep the hook, which
	// runs without capabilities, from them.
	if slices.ContainsFunc(got, func(a string) bool { return strings.Contains(a, "/run/credentials") }) {
		t.Errorf("argv %q names /run/credentials, which keeps the hook from its own credentials", got)
	}
}
