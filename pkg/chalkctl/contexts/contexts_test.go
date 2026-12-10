package contexts

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func write(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "chalkos"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Current != "" || len(c.Contexts) != 0 || c.Version != Version {
		t.Errorf("Load of a missing file = %+v, want an empty config", c)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, `version: 1
current: edge
contexts:
  edge:
    file: /home/alice/homelab/chalkos.yaml
    cluster: edge
    client: clients/edge.json
  site:
    file: /home/alice/site
    cluster: site
    secrets: /home/alice/site/site.age
  bare: {}
`)
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Names(), ","); got != "bare,edge,site" {
		t.Errorf("Names = %s", got)
	}
	edge, err := c.Get("edge")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.ClientPath(edge.Client), filepath.Join(dir, "clients", "edge.json"); got != want {
		t.Errorf("ClientPath = %s, want %s", got, want)
	}
	if !c.Owned(edge.Client) {
		t.Error("clients/edge.json is not owned")
	}
	if _, err := c.Get("lab2"); err == nil || err.Error() != "context lab2 does not exist; chalkctl context list shows the contexts" {
		t.Errorf("Get of a missing context = %v", err)
	}
}

func TestLoadRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"unknown field":   {"version: 1\ncontexts:\n  a:\n    key: secret\n", "key"},
		"unknown top":     {"version: 1\nclusters: {}\n", "clusters"},
		"version":         {"version: 2\n", "version 2 is not supported"},
		"no version":      {"contexts: {}\n", "version 0 is not supported"},
		"name":            {"version: 1\ncontexts:\n  Edge: {}\n", `"Edge" is no context name`},
		"leading dash":    {"version: 1\ncontexts:\n  -a: {}\n", `"-a" is no context name`},
		"secrets stdin":   {"version: 1\ncontexts:\n  a:\n    secrets: \"-\"\n", "secrets can't be -"},
		"relative file":   {"version: 1\ncontexts:\n  a:\n    file: chalkos.yaml\n", "not an absolute path"},
		"missing current": {"version: 1\ncurrent: b\ncontexts:\n  a: {}\n", "current names the context b"},
		"duplicate":       {"version: 1\ncontexts:\n  a: {}\n  a: {}\n", "already"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, tc.content)
			if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load = %v, want an error with %q", err, tc.want)
			}
		})
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"a", "lab", "two-lab", "k8s.home", "0a"} {
		if err := ValidName(ok); err != nil {
			t.Errorf("ValidName(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Lab", ".a", "-a", "a/b", "a b", "a_b"} {
		if ValidName(bad) == nil {
			t.Errorf("ValidName(%q) accepted", bad)
		}
	}
}

func TestOwned(t *testing.T) {
	c := &Config{dir: "/cfg"}
	for client, want := range map[string]bool{
		"clients/lab.json":       true,
		"/cfg/clients/lab.json":  true,
		"/state/lab/client.json": false,
		"clients":                false,
		"clients/sub/lab.json":   false,
		"../clients/lab.json":    false,
		"other.json":             false,
	} {
		if got := c.Owned(client); got != want {
			t.Errorf("Owned(%s) = %v, want %v", client, got, want)
		}
	}
}

// Save and WriteClient write 0600 files in 0700 directories also under umask 0, replace in one
// step, and the first context set becomes the current one.
func TestSaveModesAndRoundTrip(t *testing.T) {
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
	dir := filepath.Join(t.TempDir(), "xdg", "chalkos")
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := c.WriteClient("lab", []byte("{}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Set("lab", Context{File: "/home/alice/lab/chalkos.yaml", Cluster: "lab", Client: rel}); err != nil {
		t.Fatal(err)
	}
	if err := c.Set("site", Context{Cluster: "site", Secrets: "sops://vault/site"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{
		dir:                                    0o700 | os.ModeDir,
		filepath.Join(dir, "clients"):          0o700 | os.ModeDir,
		filepath.Join(dir, FileName):           0o600,
		filepath.Join(dir, "clients/lab.json"): 0o600,
	} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode() != want {
			t.Errorf("%s has mode %v, want %v", path, fi.Mode(), want)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	want := `version: 1
current: lab
contexts:
  lab:
    file: /home/alice/lab/chalkos.yaml
    cluster: lab
    client: clients/lab.json
  site:
    cluster: site
    secrets: sops://vault/site
`
	if string(data) != want {
		t.Errorf("config.yaml =\n%s\nwant\n%s", data, want)
	}
	// Replacing leaves no temporary file behind.
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("the config directory holds %d entries, want config.yaml and clients", len(entries))
	}
	again, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again.Current != "lab" || again.Contexts["site"].Secrets != "sops://vault/site" {
		t.Errorf("Load after Save = %+v", again)
	}
}

func TestSetRefuses(t *testing.T) {
	c := &Config{dir: t.TempDir()}
	if err := c.Set("Lab", Context{}); err == nil {
		t.Error("Set of an invalid name accepted")
	}
	if err := c.Set("lab", Context{Secrets: "-"}); err == nil {
		t.Error("Set of secrets - accepted")
	}
	if c.Current != "" {
		t.Errorf("a refused Set made %s current", c.Current)
	}
}

// Delete removes the client file a context owns, never one elsewhere, and clears Current.
func TestDelete(t *testing.T) {
	c := &Config{dir: t.TempDir()}
	rel, err := c.WriteClient("lab", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "chalkctl.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = c.Set("lab", Context{Client: rel})
	_ = c.Set("quickstart", Context{Client: outside})
	removed, err := c.Delete("lab")
	if err != nil || removed != filepath.Join(c.dir, rel) {
		t.Errorf("Delete(lab) = %q, %v", removed, err)
	}
	if _, err := os.Stat(removed); !os.IsNotExist(err) {
		t.Errorf("the owned client file is still there: %v", err)
	}
	if c.Current != "" {
		t.Errorf("Current = %s after deleting it", c.Current)
	}
	if removed, err := c.Delete("quickstart"); err != nil || removed != "" {
		t.Errorf("Delete(quickstart) = %q, %v", removed, err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("a client file outside clients/ was deleted: %v", err)
	}
	if _, err := c.Delete("quickstart"); err == nil {
		t.Error("Delete of a deleted context succeeded")
	}
}
