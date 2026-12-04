package nodeconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/config/slot"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/schema/schematest"
)

const nodeIdentity = `{
  "hostname": "w1",
  "network": {},
  "storage": {},
  "layers": {"kubernetes": {"nodeName": "w1", "labels": {"zone": "a"}, "taints": []}}
}`

func newTestLoader(t *testing.T) (Loader, *string) {
	t.Helper()
	root := t.TempDir()
	hostname := ""
	l := Loader{
		RunDir:      filepath.Join(root, "run", "chalkos"),
		Slots:       filepath.Join(root, "state", "config"),
		Cmdline:     filepath.Join(root, "cmdline"),
		SetHostname: func(name string) error { hostname = name; return nil },
	}
	copySchemas(t, filepath.Join(contractDir(l), contract.SchemasDir))
	writeContract(t, &l, contract.ServicesFile, "{}")
	write(t, l.Cmdline, "init=/x usrhash="+running+"\n")
	return l, &hostname
}

// contractDir is the directory of the test loader's contract.
func contractDir(l Loader) string {
	return filepath.Join(filepath.Dir(filepath.Dir(l.RunDir)), "etc")
}

// writeContract writes the file name of the test loader's contract and loads the contract again,
// its outputs rendered below RunDir/outputs.
func writeContract(t *testing.T, l *Loader, name, content string) {
	t.Helper()
	dir := contractDir(*l)
	write(t, filepath.Join(dir, name), content)
	c, err := contract.Load(dir, contract.RenderRoot(filepath.Join(l.RunDir, "outputs")))
	if err != nil {
		t.Fatal(err)
	}
	l.Contract = c
}

// running is the root hash of the image the test loader runs, as its kernel command line names it.
var running = strings.Repeat("ab", 32)

// writeSlot writes the slot of the image with the root hash, in hex, holding the identity and the
// documents, as delivered and as their defaults leave them.
func writeSlot(t *testing.T, l Loader, hash, identity, documents string) {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(documents))
	if err != nil {
		t.Fatal(err)
	}
	if err := slot.Write(filepath.Join(l.Slots, hash), slot.Stored{Delivered: docs, Documents: docs, Version: "v1", Identity: []byte(identity)}); err != nil {
		t.Fatal(err)
	}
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

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestLoad(t *testing.T) {
	l, hostname := newTestLoader(t)
	writeSlot(t, l, running, nodeIdentity, "")
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(l.RunDir, "node.json")); got != nodeIdentity {
		t.Errorf("node.json = %s", got)
	}
	if *hostname != "w1" {
		t.Errorf("hostname = %q", *hostname)
	}
}

// TestLoadWithoutSlots applies nothing on a node without config slots, which is not installed, such
// as the installer, whose STATE is not mounted: it reads no kernel command line either.
func TestLoadWithoutSlots(t *testing.T) {
	l, hostname := newTestLoader(t)
	if err := os.Remove(l.Cmdline); err != nil {
		t.Fatal(err)
	}
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.RunDir, "node.json")); !os.IsNotExist(err) || *hostname != "" {
		t.Error("applied an identity of a node that has none")
	}
}

// TestLoadSelectsTheRunningImagesSlot applies the slot the kernel command line's usrhash= names,
// not another image's.
func TestLoadSelectsTheRunningImagesSlot(t *testing.T) {
	l, hostname := newTestLoader(t)
	writeSlot(t, l, strings.Repeat("cd", 32), strings.Replace(nodeIdentity, "w1", "other", 1), "")
	writeSlot(t, l, running, nodeIdentity, "")
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if *hostname != "w1" {
		t.Errorf("hostname = %q, want the running image's w1", *hostname)
	}
	if slot, err := l.Slot(); err != nil || slot != filepath.Join(l.Slots, running) {
		t.Errorf("slot = %s, %v", slot, err)
	}
}

// TestLoadWithoutTheRunningImagesSlot fails on a node whose slots hold another image's config
// alone, and applies none of it: the boot runs without config, so boot counting falls back to an
// image that has its own.
func TestLoadWithoutTheRunningImagesSlot(t *testing.T) {
	l, hostname := newTestLoader(t)
	writeSlot(t, l, strings.Repeat("cd", 32), nodeIdentity, "")
	if err := l.Load(); err == nil || !strings.Contains(err.Error(), "no config for the running image "+running) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(l.RunDir, "node.json")); !os.IsNotExist(err) || *hostname != "" {
		t.Error("applied another image's identity")
	}
}

const loaderConfig = `
apiVersion: demo.example.org/v1alpha1
kind: Demo
metadata: {name: one}
spec: {name: first, token: {secretRef: {name: demo, key: token}}}
---
apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: demo}
spec: {data: {token: s3cret}}
`

// copySchemas copies the fixture schemas of the built-in kinds and the Demo kind into dir.
func copySchemas(t *testing.T, dir string) {
	t.Helper()
	schematest.Copy(t, dir, schematest.Builtin, schematest.Image)
}

func TestLoadWritesConfig(t *testing.T) {
	l, _ := newTestLoader(t)
	writeContract(t, &l, contract.ServicesFile, `{
	  "demo": {"kinds": ["Demo"]},
	  "idle": {"kinds": ["Host"]},
	  "reloaded": {"kinds": []}
	}`)
	writeSlot(t, l, running, nodeIdentity, loaderConfig)

	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(l.RunDir, "node.json")); got != nodeIdentity {
		t.Errorf("node.json = %s", got)
	}
	if got := read(t, filepath.Join(l.RunDir, "config", "demo.example.org", "Demo", "one.json")); !strings.Contains(got, `"name":"first"`) {
		t.Errorf("Demo = %s", got)
	}
	if _, err := os.Stat(filepath.Join(l.RunDir, "config", "chalkos.dev", "Secret")); !os.IsNotExist(err) {
		t.Error("wrote the Secret below /run/chalkos/config")
	}
	if got := read(t, filepath.Join(l.RunDir, "credentials", "demo", "demo.token")); got != "s3cret" {
		t.Errorf("credential = %q", got)
	}
	if entries, err := os.ReadDir(filepath.Join(l.RunDir, "credentials", "idle")); err != nil || len(entries) != 0 {
		t.Errorf("idle's credentials = %v, %v; want an empty directory", entries, err)
	}
	// A unit of no kinds loads no credentials.
	if _, err := os.Stat(filepath.Join(l.RunDir, "credentials", "reloaded")); !os.IsNotExist(err) {
		t.Errorf("reloaded's credentials: %v; want none", err)
	}
}

func TestLoadWithoutConfigMakesCredentialDirectories(t *testing.T) {
	l, _ := newTestLoader(t)
	writeSlot(t, l, running, nodeIdentity, "")
	writeContract(t, &l, contract.ServicesFile, `{"demo": {"kinds": ["Demo"]}}`)
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(l.RunDir, "credentials", "demo")); err != nil || len(entries) != 0 {
		t.Errorf("demo's credentials = %v, %v; want an empty directory", entries, err)
	}
}

// A boot grants each unit the image grants materials to the files of those the node holds.
func TestMaterialsAreGrantedAtBoot(t *testing.T) {
	l, _ := newTestLoader(t)
	l.Materials = filepath.Join(filepath.Dir(l.Slots), "materials")
	writeSlot(t, l, running, nodeIdentity, "")
	writeContract(t, &l, contract.SecretsFile, `{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "acmedb",
		"materials": {"clusterToken": {"type": "random", "bytes": 32}},
		"shares": [{"to": "true", "key": ["clusterToken"]}], "grantTo": {"acmedb.service": ["clusterToken"]}}`)
	if err := materials.Write(l.Materials, &nodev1.Materials{Cluster: "db-a", Materials: []*nodev1.Material{{Name: "clusterToken", Type: "random", Current: []byte("token")}}}); err != nil {
		t.Fatal(err)
	}
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(l.RunDir, "materials", "acmedb.service", "clusterToken.value")); got != "token" {
		t.Errorf("acmedb.service's clusterToken = %q", got)
	}
}

// recordingFlavor records the documents the loader has it write from, and fails with err.
type recordingFlavor struct {
	calls int
	docs  config.Documents
	err   error
}

func (r *recordingFlavor) WriteConfig(docs config.Documents) error {
	r.calls++
	r.docs = docs
	return r.err
}

// The image's flavor writes from the slot's documents, none for a slot without them, and its
// error fails the load.
func TestLoadHasTheFlavorWriteItsConfig(t *testing.T) {
	l, _ := newTestLoader(t)
	writeSlot(t, l, running, nodeIdentity, loaderConfig)
	r := &recordingFlavor{}
	l.Writer = r
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if r.calls != 1 || len(r.docs) == 0 {
		t.Errorf("the flavor wrote %d times from %d documents, want once from the slot's", r.calls, len(r.docs))
	}

	writeSlot(t, l, running, nodeIdentity, "")
	r.err = errors.New("no cluster")
	if err := l.LoadConfig(); err == nil || !strings.Contains(err.Error(), "no cluster") {
		t.Errorf("err = %v, want the flavor's", err)
	}
	if r.calls != 2 || r.docs != nil {
		t.Errorf("without documents the flavor wrote %d times from %v, want twice, the second from none", r.calls, r.docs)
	}
}

// outputLoader is a loader whose image renders the output demo from the Demo documents with the
// shell commands given, for the node its certificate on STATE names, w1.
func outputLoader(t *testing.T, render string) Loader {
	t.Helper()
	l, _ := newTestLoader(t)
	root := filepath.Dir(filepath.Dir(l.RunDir))
	l.Render = outputs.Renderer{Root: filepath.Join(l.RunDir, "outputs"), Run: outputs.Direct{}}
	l.NodeCertificate = filepath.Join(root, "state", "chalkd", "node.pem")
	cert, err := pki.NewCA("w1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	write(t, l.NodeCertificate, cert.Key+cert.Certificate)
	script := filepath.Join(t.TempDir(), "render")
	write(t, script, "#!/bin/sh\nset -e\n"+render+"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	defs, _ := json.Marshal(map[string]outputs.Definition{"demo": {
		Inputs: []string{"Demo"}, Render: []string{script}, Dir: filepath.Join(l.RunDir, "outputs", "demo"),
		User: strconv.Itoa(os.Getuid()), Group: strconv.Itoa(os.Getgid()), Mode: "0644",
	}})
	writeContract(t, &l, contract.OutputsFile, string(defs))
	writeSlot(t, l, running, nodeIdentity, loaderConfig)
	return l
}

// Load renders every output of the running slot's documents and swaps it in, as /run starts
// empty at boot, for the node its certificate names.
func TestLoadRendersOutputs(t *testing.T) {
	l := outputLoader(t, `cat > "$OUT/demo.json"`)
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	got := read(t, filepath.Join(l.RunDir, "outputs", "demo", "demo.json"))
	if !strings.Contains(got, `"name":"w1"`) || !strings.Contains(got, `"name":"first"`) || strings.Contains(got, "s3cret") {
		t.Errorf("the output = %s", got)
	}
	st, err := outputs.ReadStatus(l.Render.Root)
	if err != nil || st["demo"].Hash == "" || st["demo"].Error != "" {
		t.Errorf("status = %+v, %v", st, err)
	}
}

// A renderer that fails at boot fails the load, which fails chalkos-config and so the boot's
// health check, after the rest of the config is applied; the status names the output.
func TestLoadFailsForAFailingOutput(t *testing.T) {
	l := outputLoader(t, `exit 2`)
	err := l.Load()
	if err == nil || !strings.Contains(err.Error(), "output demo: its renderer failed (exit 2)") {
		t.Fatalf("err = %v, want the output named", err)
	}
	if got := read(t, filepath.Join(l.RunDir, "node.json")); got != nodeIdentity {
		t.Errorf("node.json = %s, want the identity applied all the same", got)
	}
	if st, _ := outputs.ReadStatus(l.Render.Root); st["demo"].Error != "its renderer failed (exit 2); see the node's journal" {
		t.Errorf("status = %+v", st)
	}
}

// An image with outputs renders them for the node its certificate names, so a boot whose
// certificate cannot be read fails the load and renders nothing for a node without a name.
func TestLoadFailsWithoutTheNodesName(t *testing.T) {
	l := outputLoader(t, `cat > "$OUT/demo.json"`)
	if err := os.Remove(l.NodeCertificate); err != nil {
		t.Fatal(err)
	}
	if err := l.Load(); err == nil || !strings.Contains(err.Error(), "the node's name for its outputs") {
		t.Fatalf("err = %v, want the node's name to fail", err)
	}
	if _, err := os.Stat(filepath.Join(l.RunDir, "outputs", "demo")); !os.IsNotExist(err) {
		t.Errorf("rendered without the node's name: %v", err)
	}
}

// A boot runs no validators: the image's checker passed the slot, its validators among it, before
// the slot was written. A validator that would refuse the documents leaves the outputs rendered.
func TestLoadRunsNoValidators(t *testing.T) {
	l := outputLoader(t, `cat > "$OUT/demo.json"`)
	ran := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "validate")
	write(t, script, `#!/bin/sh
touch `+ran+`
echo '{"refusals": [{"kind": "Demo", "name": "one", "path": "spec.name", "message": "the name is vetoed"}]}'
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	writeContract(t, &l, contract.ValidatorsFile, `{"demo": {"inputs": ["Demo"], "program": ["`+script+`"]}}`)
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the boot ran the validator: %v", err)
	}
	if got := read(t, filepath.Join(l.RunDir, "outputs", "demo", "demo.json")); !strings.Contains(got, `"name":"first"`) {
		t.Errorf("the output = %s", got)
	}
}

// The running node's loader reads and writes the node's own paths, and a loader under a root the
// same paths below it.
func TestLoaderUnder(t *testing.T) {
	l := Default()
	if l.RunDir != "/run/chalkos" || l.Slots != "/state/config" || l.Cmdline != "/proc/cmdline" ||
		l.NodeCertificate != "/state/chalkd/node.pem" || l.Render.Root != "/run/chalkos/outputs" {
		t.Errorf("Default() = %+v", l)
	}
	if l := LoaderUnder("/tmp/n"); l.Slots != "/tmp/n/state/config" || l.Render.Root != "/tmp/n/run/chalkos/outputs" {
		t.Errorf("LoaderUnder(/tmp/n) = %+v", l)
	}
}
