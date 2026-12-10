package chalkctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// contextRun runs a chalkctl context command line and returns its standard output.
func contextRun(t *testing.T, ta *testApp, args ...string) (string, error) {
	t.Helper()
	ta.stdout.Reset()
	ta.stderr.Reset()
	err := ta.run(context.Background(), append([]string{"context"}, args...))
	return ta.stdout.String(), err
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode()
}

// context set imports a handed-over client file with mode 0600 whatever its own, also under umask
// 0, in a config directory created 0700; it refuses one of another cluster, a secrets file of -,
// and a cluster the cluster files do not declare. The first context becomes the current one.
func TestContextSet(t *testing.T) {
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
	ta := newTestApp(t)
	t.Chdir(t.TempDir())
	bob := ta.writeConfig(t, "bob", pki.RoleReader, 365*24*time.Hour, time.Now())
	if err := os.Chmod(bob, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := contextRun(t, ta, "set", "bob-lab", "--file", ta.fleetFile, "--client", bob)
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(ta.configDir, "clients", "bob-lab.json")
	for _, want := range []string{
		"copied " + bob + " to " + copied + " (mode 0600); you may delete the original",
		"context bob-lab: cluster lab of " + ta.fleetFile + ", client bob with the reader role, expires on ",
		"; bob-lab is the current context",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	for path, want := range map[string]os.FileMode{
		ta.configDir:         0o700 | os.ModeDir,
		filepath.Dir(copied): 0o700 | os.ModeDir,
		copied:               0o600,
		filepath.Join(ta.configDir, "config.yaml"): 0o600,
	} {
		if got := modeOf(t, path); got != want {
			t.Errorf("%s has mode %v, want %v", path, got, want)
		}
	}
	cfg, err := contexts.Load(ta.configDir)
	if err != nil {
		t.Fatal(err)
	}
	if x := cfg.Contexts["bob-lab"]; cfg.Current != "bob-lab" || x.Cluster != "lab" || x.Client != "clients/bob-lab.json" || x.File != ta.fleetFile {
		t.Errorf("config = %+v, bob-lab %+v", cfg, x)
	}

	edge := ta.writeConfigOf(t, secretstest.Cluster(t, "edge", time.Now()), "eve", pki.RoleReader, time.Hour, time.Now())
	if _, err := contextRun(t, ta, "set", "bob-lab", "--client", edge); err == nil || !strings.Contains(err.Error(), "is a client of cluster edge, not lab") {
		t.Errorf("set --client of another cluster: %v", err)
	}
	if _, err := contextRun(t, ta, "set", "site", "--secrets", "-"); err == nil || !strings.Contains(err.Error(), "--secrets can't be -") {
		t.Errorf("set --secrets -: %v", err)
	}
	if _, err := contextRun(t, ta, "set", "db", "--file", ta.fleetFile, "--cluster", "db"); err == nil || !strings.Contains(err.Error(), "Cluster db") {
		t.Errorf("set of a cluster the files do not declare: %v", err)
	}
	if _, err := contextRun(t, ta, "set", "Site"); err == nil {
		t.Error("set of an invalid name succeeded")
	}
	out, err = contextRun(t, ta, "set", "site", "--secrets", "site.age", "--cluster", "site")
	if err != nil || !strings.Contains(out, "context site: cluster site, with the secrets file "+filepath.Join(mustGetwd(t), "site.age")) || strings.Contains(out, "current") {
		t.Errorf("set site = %q, %v", out, err)
	}
	// An empty value removes a field; removing the client deletes the copy.
	if _, err := contextRun(t, ta, "set", "bob-lab", "--client", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copied); !os.IsNotExist(err) {
		t.Errorf("the copied client file is still there: %v", err)
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

// context list, use, current, show and delete; the config file's mode draws a warning when others
// may write it.
func TestContextCommands(t *testing.T) {
	ta := newTestApp(t)
	elsewhere := t.TempDir()
	t.Chdir(elsewhere)
	reader := ta.writeConfig(t, "alice", pki.RoleReader, 365*24*time.Hour, time.Now())
	expired := ta.writeConfig(t, "old", pki.RoleOperator, time.Hour, time.Now().Add(-2*time.Hour))
	ta.setContext(t, "site", contexts.Context{File: "/srv/site", Cluster: "site", Secrets: "/srv/site/site.age"})
	ta.setContext(t, "old", contexts.Context{Client: expired})
	ta.setContext(t, "gone", contexts.Context{Client: "/nowhere.json"})
	ta.setContext(t, "lab", contexts.Context{File: ta.fleetFile, Client: reader})

	out, err := contextRun(t, ta, "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CURRENT  NAME  CLUSTER  FILE",
		"*        lab   lab      " + ta.fleetFile + "  alice, reader, expires ",
		"         old   lab",
		"operator, expired ",
		"         gone",
		"missing",
		"         site  site     /srv/site",
		"secrets /srv/site/site.age",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
	if out, _ := contextRun(t, ta, "current"); out != "lab\n" {
		t.Errorf("current = %q", out)
	}
	t.Setenv(contexts.Env, "site")
	if out, _ := contextRun(t, ta, "current"); out != "site\n" {
		t.Errorf("current with $CHALKOSCONTEXT = %q", out)
	}
	if out, _ := contextRun(t, ta, "list"); !strings.Contains(out, "*        site") || !strings.Contains(ta.stderr.String(), "$CHALKOSCONTEXT selects the context site") {
		t.Errorf("list with $CHALKOSCONTEXT:\n%s%s", out, ta.stderr)
	}
	if out, _ := contextRun(t, ta, "current", "--context", "old"); out != "old\n" {
		t.Errorf("current --context old = %q", out)
	}
	t.Setenv(contexts.Env, "")
	// ./chalkos.yaml of other cluster files beats the current context.
	t.Chdir(t.TempDir())
	writeFile(t, "chalkos.yaml", siteCluster)
	if out, _ := contextRun(t, ta, "current"); out != "./chalkos.yaml\n" {
		t.Errorf("current beside other cluster files = %q", out)
	}
	t.Chdir(filepath.Dir(ta.fleetFile))
	if out, _ := contextRun(t, ta, "current"); out != "lab\n" {
		t.Errorf("current beside the context's cluster files = %q", out)
	}
	t.Chdir(elsewhere)

	out, err = contextRun(t, ta, "use", "site")
	if err != nil || out != "current context: site (cluster site of /srv/site)\n" {
		t.Errorf("use site = %q, %v", out, err)
	}
	if _, err := contextRun(t, ta, "use", "nope"); err == nil || !strings.Contains(err.Error(), "context nope does not exist") {
		t.Errorf("use nope: %v", err)
	}
	// Without a name and a terminal, use names the contexts.
	if _, err := contextRun(t, ta, "use"); err == nil || !strings.Contains(err.Error(), "name a context: gone, lab, old or site") {
		t.Errorf("use without a terminal: %v", err)
	}
	ta.ask = func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "* 4  site  cluster site of /srv/site") {
			t.Errorf("prompt:\n%s", prompt)
		}
		return "2", nil
	}
	if out, err := contextRun(t, ta, "use"); err != nil || !strings.HasPrefix(out, "current context: lab") {
		t.Errorf("use, picking 2 = %q, %v", out, err)
	}
	ta.ask = nil

	out, err = contextRun(t, ta, "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"name:     lab (in effect)", "cluster:  lab", "client:   " + reader, "alice with the reader role, expires on ", "cluster CA: "} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "PRIVATE KEY") {
		t.Errorf("show printed a key:\n%s", out)
	}
	out, err = contextRun(t, ta, "show", "lab", "-o", "json")
	if err != nil || !strings.Contains(out, `"user": "alice"`) || strings.Contains(out, "PRIVATE KEY") {
		t.Errorf("show -o json = %s, %v", out, err)
	}

	// A config file others may write draws a warning, and works.
	if err := os.Chmod(filepath.Join(ta.configDir, "config.yaml"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := contextRun(t, ta, "list"); err != nil || !strings.Contains(ta.stderr.String(), "is writable by others (mode 0666); chmod 600 it") {
		t.Errorf("list of a config file of mode 0666: %v\n%s", err, ta.stderr)
	}

	ta.setContext(t, "copy", contexts.Context{})
	cfg, _ := contexts.Load(ta.configDir)
	rel, err := cfg.WriteClient("copy", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	ta.setContext(t, "copy", contexts.Context{Client: rel})
	out, err = contextRun(t, ta, "delete", "copy", "lab")
	if err != nil {
		t.Fatal(err)
	}
	if want := "deleted context copy and " + filepath.Join(ta.configDir, rel) + "\ndeleted context lab\n"; out != want {
		t.Errorf("delete = %q, want %q", out, want)
	}
	if _, err := os.Stat(reader); err != nil {
		t.Errorf("delete removed a client file outside clients/: %v", err)
	}
	if out, _ := contextRun(t, ta, "current"); out != "" {
		t.Errorf("current after deleting it = %q", out)
	}
	if _, err := contextRun(t, ta, "delete", "lab"); err == nil {
		t.Error("delete of a deleted context succeeded")
	}
	if _, err := contextRun(t, ta); err == nil || !strings.Contains(err.Error(), cli.ErrUsage.Error()) {
		t.Errorf("context alone: %v", err)
	}
}
