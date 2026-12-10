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
	"github.com/chalkos-dev/chalkos/pkg/clientfile"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// edgeCluster is a second Cluster, edge, beside the test cluster lab, whose node gw no test
// reaches.
const edgeCluster = `---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: edge}
spec:
  secrets: {file: {path: edge.json}}
  images:
    test-metal: {source: {directory: images/test-metal}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: edge}
spec:
  clusterRef: {name: edge}
  imageName: test-metal
  machines:
    gw: {address: 10.0.0.1}
`

// TestContextWorkflow runs the command lines of a person who works on two clusters of one
// repository with contexts, in an empty $XDG_CONFIG_HOME and under umask 0, against an in-process
// chalkd: client new for each cluster, context list and use, status with and without -c, a
// reissue after the client expired, a handed-over client file imported with context set, and
// context delete. It checks config.yaml and the mode of every file on disk.
func TestContextWorkflow(t *testing.T) {
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
	// Secrets of two days ago issue a client that expired.
	ta := newTestAppAt(t, time.Now().Add(-48*time.Hour))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "xdg"))
	ta.configDir = contexts.Dir()
	s, _ := installedNode(t, ta, nil)
	addr := ta.startNode(t, s)
	fleetSecrets(t, ta, "{file: {path: secrets.json}}")
	data, err := os.ReadFile(ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, ta.fleetFile, string(data)+edgeCluster)
	edge, _ := secretstest.Cluster(t, "edge", time.Now()).Encode()
	writeFile(t, filepath.Join(ta.dir, "edge.json"), string(edge))
	t.Chdir(ta.dir)
	run := func(args ...string) (string, error) {
		t.Helper()
		ta.stdout.Reset()
		ta.stderr.Reset()
		err := ta.app.run(context.Background(), args)
		return ta.stdout.String(), err
	}
	clients := filepath.Join(ta.configDir, "clients")

	// One client per cluster; the first context is the current one.
	out, err := run("client", "new", "-c", "lab", "--name", "alice", "--role", "operator")
	if err != nil || !strings.HasPrefix(out, "context lab: client alice with the operator role, expires on ") || !strings.HasSuffix(out, "; lab is the current context\n") {
		t.Fatalf("client new -c lab = %q, %v", out, err)
	}
	out, err = run("client", "new", "-c", "edge", "--name", "alice", "--role", "reader")
	if err != nil || !strings.HasPrefix(out, "context edge: client alice with the reader role") || strings.Contains(out, "current") {
		t.Fatalf("client new -c edge = %q, %v", out, err)
	}
	out, err = run("context", "list")
	if err != nil || !strings.Contains(out, "         edge  edge     "+ta.fleetFile+"  alice, reader, expires ") || !strings.Contains(out, "*        lab   lab      "+ta.fleetFile+"  alice, operator, expires ") {
		t.Errorf("context list = %v:\n%s", err, out)
	}
	if _, err := run("status", "n1", "--address", addr); err != nil {
		t.Errorf("status in the context lab: %v", err)
	}

	// From the context edge, -c lab takes lab's client, the one context of these files and lab.
	if out, err := run("context", "use", "edge"); err != nil || out != "current context: edge (cluster edge of "+ta.fleetFile+")\n" {
		t.Errorf("context use edge = %q, %v", out, err)
	}
	if _, err := run("status", "n1", "-c", "lab", "--address", addr); err != nil {
		t.Errorf("status -c lab in the context edge: %v", err)
	}
	if _, err := run("status", "n1", "--address", addr); err == nil || !strings.Contains(err.Error(), "n1 is a node of cluster lab, not of edge") {
		t.Errorf("status of lab's node in the context edge: %v", err)
	}
	if out, _ := run("context", "show", "lab", "--ca"); out != ta.secrets.CABundle() && out != ta.secrets.CABundle()+"\n" {
		t.Errorf("context show lab --ca = %q, want lab's cluster CAs", out)
	}

	// An expired client names the command that reissues it, which keeps its name and role.
	expired := ta.writeConfig(t, "alice", pki.RoleOperator, time.Hour, time.Now().Add(-2*time.Hour))
	data, _ = os.ReadFile(expired)
	writeFile(t, filepath.Join(clients, "lab.json"), string(data))
	if err := os.Chmod(filepath.Join(clients, "lab.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("status", "n1", "-c", "lab", "--address", addr); err == nil || !strings.Contains(err.Error(), "the client of context lab expired on ") || !strings.Contains(err.Error(), "reissue it with chalkctl client new --context lab") {
		t.Errorf("status with an expired client: %v", err)
	}
	out, err = run("client", "new", "--context", "lab")
	if err != nil || !strings.HasPrefix(out, "context lab: client alice with the operator role, expires on ") || !strings.Contains(out, "(replaced one that expired on ") {
		t.Errorf("client new --context lab = %q, %v", out, err)
	}
	if _, err := run("status", "n1", "-c", "lab", "--address", addr); err != nil {
		t.Errorf("status after the reissue: %v", err)
	}
	if _, err := run("client", "new", "--context", "edge", "-c", "lab"); err == nil || !strings.Contains(err.Error(), "context edge is of cluster edge, not lab; pass --context with another name") {
		t.Errorf("client new into a context of another cluster: %v", err)
	}

	// A client file handed over, imported into a context of the same files and cluster: two
	// contexts then hold clients of lab.
	bob := filepath.Join(t.TempDir(), "bob.json")
	if out, err := run("client", "new", "-c", "lab", "--name", "bob", "--role", "reader", "--out", bob); err != nil || !strings.HasPrefix(out, "wrote "+bob+" for bob with the reader role") {
		t.Fatalf("client new --out = %q, %v", out, err)
	}
	if _, err := run("context", "set", "bob-lab", "--file", ta.fleetFile, "--client", bob); err != nil {
		t.Fatal(err)
	}
	if _, err := run("status", "n1", "-c", "lab", "--address", addr); err == nil || !strings.Contains(err.Error(), "contexts bob-lab and lab all hold credentials of cluster lab; pass --context") {
		t.Errorf("status -c lab with two contexts of lab: %v", err)
	}
	if _, err := run("status", "n1", "--context", "bob-lab", "--address", addr); err != nil {
		t.Errorf("status --context bob-lab: %v", err)
	}
	if out, err := run("context", "delete", "bob-lab"); err != nil || out != "deleted context bob-lab and "+filepath.Join(clients, "bob-lab.json")+"\n" {
		t.Errorf("context delete bob-lab = %q, %v", out, err)
	}

	// A certificate directory for skopeo, outside the contexts.
	certs := filepath.Join(ta.dir, "registry-certs")
	if out, err := run("client", "new", "-c", "lab", "--name", "push", "--role", "admin", "--ttl", "8h", "--certs-dir", certs); err != nil || !strings.HasPrefix(out, "wrote "+filepath.Join(certs, "client.cert")+", client.key and ca.crt for push with the admin role, cluster lab; the certificate expires on ") {
		t.Errorf("client new --certs-dir = %q, %v", out, err)
	}
	if _, err := run("client", "new", "-c", "lab", "--name", "push", "--role", "admin", "--ttl", "8h", "--certs-dir", certs); err == nil || !strings.Contains(err.Error(), "client.key exists; pass --overwrite") {
		t.Errorf("client new --certs-dir again: %v", err)
	}
	key, _ := os.ReadFile(filepath.Join(certs, "client.key"))
	cert, _ := os.ReadFile(filepath.Join(certs, "client.cert"))
	if _, _, err := (pki.CertKey{Certificate: string(cert), Key: string(key)}).Parse(); err != nil {
		t.Errorf("the certificate directory's key pair: %v", err)
	}

	cfg, err := os.ReadFile(filepath.Join(ta.configDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := `version: 1
current: edge
contexts:
  edge:
    file: ` + ta.fleetFile + `
    cluster: edge
    client: clients/edge.json
  lab:
    file: ` + ta.fleetFile + `
    cluster: lab
    client: clients/lab.json
`
	if string(cfg) != want {
		t.Errorf("config.yaml =\n%s\nwant\n%s", cfg, want)
	}
	for path, want := range map[string]os.FileMode{
		ta.configDir: 0o700 | os.ModeDir,
		clients:      0o700 | os.ModeDir,
		filepath.Join(ta.configDir, "config.yaml"): 0o600,
		filepath.Join(clients, "lab.json"):         0o600,
		filepath.Join(clients, "edge.json"):        0o600,
		bob:                                        0o600,
		certs:                                      0o700 | os.ModeDir,
		filepath.Join(certs, "client.key"):         0o600,
		filepath.Join(certs, "client.cert"):        0o644,
		filepath.Join(certs, "ca.crt"):             0o644,
	} {
		if got := modeOf(t, path); got != want {
			t.Errorf("%s has mode %v, want %v", path, got, want)
		}
	}
	entries, _ := os.ReadDir(clients)
	if len(entries) != 2 {
		t.Errorf("clients/ holds %d files, want lab.json and edge.json", len(entries))
	}
	if c, err := clientfile.Read(filepath.Join(clients, "lab.json")); err != nil || c.Name != "alice" || c.Role != pki.RoleOperator {
		t.Errorf("lab's client after the reissue: %v, %v", c, err)
	}
}

// A context's client in the last third of its lifetime draws a warning naming the reissue.
// A config file others may write draws a warning from chalkctl as New builds it, before its
// streams are bound, and the command runs.
func TestNewWarnsOfAWritableConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	t.Setenv(contexts.Env, "")
	cfg, err := contexts.Load(contexts.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Set("lab", contexts.Context{File: filepath.Join(dir, "chalkos.yaml")}); err != nil {
		t.Fatal(err)
	}
	cfg.Current = "lab"
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg.Path(), 0o664); err != nil {
		t.Fatal(err)
	}
	args := []string{"context", "list"}
	root := New(Options{Args: args})
	var stdout, stderr strings.Builder
	root.SetArgs(args)
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	if status := Execute(context.Background(), root); status != 0 {
		t.Fatalf("context list exits with %d:\n%s", status, stderr.String())
	}
	if !strings.Contains(stderr.String(), "is writable by others (mode 0664); chmod 600 it") || !strings.Contains(stdout.String(), "lab") {
		t.Errorf("context list of a config file of mode 0664:\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
}

func TestContextClientExpiresSoon(t *testing.T) {
	ta := newTestAppAt(t, time.Now().Add(-48*time.Hour))
	s, _ := installedNode(t, ta, nil)
	addr := ta.startNode(t, s)
	// A 30-hour certificate with 9 hours left is in the last third of its lifetime.
	soon := ta.writeConfig(t, "alice", pki.RoleReader, 30*time.Hour, time.Now().Add(-21*time.Hour))
	ta.setContext(t, "lab", contexts.Context{Client: soon})
	if err := ta.app.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if want := "chalkctl: warning: the client of context lab expires on "; !strings.Contains(ta.stderr.String(), want) || !strings.Contains(ta.stderr.String(), "; reissue it with chalkctl client new --context lab") {
		t.Errorf("stderr = %q, want %q", ta.stderr, want)
	}
}

// A CA rotation's finish names the contexts of the cluster whose client the new cluster CA did
// not issue, with the command that reissues each.
func TestContextReissues(t *testing.T) {
	ta := newTestApp(t)
	alice := ta.writeConfig(t, "alice", pki.RoleReader, time.Hour, time.Now())
	ta.setContext(t, "lab", contexts.Context{Client: alice})
	ta.setContext(t, "site", contexts.Context{Cluster: "site", Secrets: "/s/site.age"})
	if got := ta.contextReissues("lab", ta.secrets.CA.Current.Certificate); len(got) != 0 {
		t.Errorf("contextReissues by the issuing CA = %q, want none", got)
	}
	next := secretstest.Cluster(t, "lab", time.Now())
	if got := ta.contextReissues("lab", next.CA.Current.Certificate); len(got) != 1 || got[0] != "chalkctl client new --context lab" {
		t.Errorf("contextReissues by a new CA = %q", got)
	}
	if got := ta.contextReissues("edge", next.CA.Current.Certificate); len(got) != 0 {
		t.Errorf("contextReissues of another cluster = %q, want none", got)
	}
}
