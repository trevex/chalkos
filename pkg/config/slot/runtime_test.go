package slot

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// demoSchemas declare the Demo kind, whose token is a secretRef.
func demoSchemas(t *testing.T) *schema.Schemas {
	t.Helper()
	s, err := schema.LoadSchemas("../../../pkg/schema/schematest/fixtures/image/schemas")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWriteRuntime(t *testing.T) {
	run := t.TempDir()
	units := map[string][]string{"demo": {"Demo"}, "idle": {"Host"}}
	if err := WriteRuntime(run, parse(t, set), demoSchemas(t), units); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(run, "config", "demo.example.org", "Demo", "one.json")); !strings.Contains(got, `"name":"first"`) {
		t.Errorf("Demo = %s", got)
	}
	for _, p := range []string{filepath.Join("chalkos.dev", "Secret"), secretsDir, versionFile} {
		if _, err := os.Stat(filepath.Join(run, "config", p)); !os.IsNotExist(err) {
			t.Errorf("wrote %s below config/", p)
		}
	}
	cred := filepath.Join(run, "credentials", "demo", "demo.token")
	if got := readFile(t, cred); got != "s3cret" {
		t.Errorf("credential = %q", got)
	}
	if m := mode(t, cred); m != 0o600 {
		t.Errorf("credential mode = %v", m)
	}
	if m := mode(t, filepath.Join(run, "credentials", "demo")); m != 0o700 {
		t.Errorf("credential directory mode = %v", m)
	}
	if entries, err := os.ReadDir(filepath.Join(run, "credentials", "idle")); err != nil || len(entries) != 0 {
		t.Errorf("idle's credentials = %v, %v; want an empty directory", entries, err)
	}

	// The Demo no longer references the Secret: its value leaves the unit's directory.
	unreferenced := strings.Replace(set, "token: {secretRef: {name: demo, key: token}}", "token: null", 1)
	if err := WriteRuntime(run, parse(t, unreferenced), demoSchemas(t), units); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cred); !os.IsNotExist(err) {
		t.Error("kept the value of a secret no kind references")
	}
}

func TestWriteRuntimeWithoutConfig(t *testing.T) {
	run := t.TempDir()
	if err := WriteRuntime(run, nil, nil, map[string][]string{"demo": {"Demo"}}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(run, "config"), filepath.Join(run, "credentials", "demo")} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("%s = %v, %v; want an empty directory", dir, entries, err)
		}
	}
}

func TestWriteRuntimeRefusesAUnitName(t *testing.T) {
	if err := WriteRuntime(t.TempDir(), nil, nil, map[string][]string{"../escape": {"Demo"}}); err == nil {
		t.Error("wrote credentials for the unit ../escape")
	}
}

// withheldSchemas are demoSchemas with Bundle, a kind the image withholds from its services.
func withheldSchemas(t *testing.T) *schema.Schemas {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../../pkg/schema/schematest/fixtures/image/schemas")); err != nil {
		t.Fatal(err)
	}
	bundle := `{"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object", "x-chalkos-kind": {"group": "bundle.example.org", "version": "v1alpha1", "kind": "Bundle", "multiple": true, "withheld": true}}`
	if err := os.WriteFile(filepath.Join(dir, "bundle.example.org_v1alpha1_Bundle.json"), []byte(bundle), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := schema.LoadSchemas(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The documents of a withheld kind stay in the stored set, which root alone reads: they are
// chalkd's to read, so no file below /run holds them, and one an earlier write left is removed.
func TestWriteRuntimeLeavesOutWithheldKinds(t *testing.T) {
	run := t.TempDir()
	units := map[string][]string{"demo": {"Demo"}}
	if err := WriteRuntime(run, parse(t, set), withheldSchemas(t), units); err != nil {
		t.Fatal(err)
	}
	bundles := filepath.Join(run, "config", "bundle.example.org", "Bundle")
	if err := os.MkdirAll(bundles, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundles, "old.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withBundle := set + `---
apiVersion: bundle.example.org/v1alpha1
kind: Bundle
metadata: {name: manifests}
spec: {objects: [{apiVersion: v1, kind: Secret, metadata: {name: s}, data: {k: dg==}}]}
`
	if err := WriteRuntime(run, parse(t, withBundle), withheldSchemas(t), units); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(run, "config", "bundle.example.org")); !os.IsNotExist(err) {
		t.Errorf("wrote Bundle documents below config/: %v", err)
	}
	if got := readFile(t, filepath.Join(run, "config", "demo.example.org", "Demo", "one.json")); !strings.Contains(got, `"name":"first"`) {
		t.Errorf("Demo = %s", got)
	}

	stored := filepath.Join(t.TempDir(), "config")
	if err := Write(stored, Stored{Delivered: parse(t, withBundle), Documents: parse(t, withBundle), Version: "v1"}); err != nil {
		t.Fatal(err)
	}
	got, _, err := Read(stored)
	if err != nil || !slices.ContainsFunc(got.Documents, func(d config.Document) bool { return d.Kind == "Bundle" }) {
		t.Errorf("the stored set lost its Bundle: %v", err)
	}
	if m := mode(t, stored); m != 0o700 {
		t.Errorf("stored slot mode = %v, want 0700", m)
	}
}

// TestCredentialSecrets reads a secretRef's value from the file systemd loads it as, and nothing
// without the file or the directory.
func TestCredentialSecrets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret_hub.token"), []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := CredentialSecrets(dir)
	if v, ok := secret(config.SecretRef{Name: "hub", Key: "token"}); !ok || v != "s3cret" {
		t.Errorf("hub.token = %q, %v", v, ok)
	}
	if _, ok := secret(config.SecretRef{Name: "hub", Key: "nope"}); ok {
		t.Error("a missing file gave a value")
	}
	if _, ok := CredentialSecrets("")(config.SecretRef{Name: "hub", Key: "token"}); ok {
		t.Error("no directory gave a value")
	}
}

// TestCredentialSecretsStaysInTheDirectory gives no value for a reference that would name a file
// outside the directory.
func TestCredentialSecretsStaysInTheDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "credentials")
	if err := os.MkdirAll(filepath.Join(dir, "secret_hub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "outside.token"), []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, ok := CredentialSecrets(dir)(config.SecretRef{Name: "hub/../../outside", Key: "token"}); ok {
		t.Errorf("a reference with / read %q", v)
	}
}

// A unit granted a withheld kind gets its documents whole as files of runDir/documents/<unit>,
// readable by root alone, which it loads as credentials; other units get no such directory.
func TestWriteRuntimeGivesWithheldDocumentsToGrantedUnits(t *testing.T) {
	run := t.TempDir()
	units := map[string][]string{"demo": {"Demo"}, "bundler": {"Bundle"}}
	withBundle := set + `---
apiVersion: bundle.example.org/v1alpha1
kind: Bundle
metadata: {name: manifests}
spec: {objects: [{apiVersion: v1, kind: Secret, metadata: {name: s}, data: {k: dg==}}]}
`
	if err := WriteRuntime(run, parse(t, withBundle), withheldSchemas(t), units); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(run, "documents", "bundler", "Bundle.manifests.json")
	if got := readFile(t, file); !strings.Contains(got, `"data":{"k":"dg=="}`) {
		t.Errorf("the Bundle the unit gets = %s, want the embedded Secret whole", got)
	}
	if m := mode(t, filepath.Dir(file)); m != 0o700 {
		t.Errorf("documents mode = %v, want 0700", m)
	}
	if _, err := os.Stat(filepath.Join(run, "documents", "demo")); !os.IsNotExist(err) {
		t.Errorf("a unit of no withheld kind got documents: %v", err)
	}
	// The Bundle removed, the unit's directory stays, empty.
	if err := WriteRuntime(run, parse(t, set), withheldSchemas(t), units); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Dir(file)); err != nil || len(entries) != 0 {
		t.Errorf("after the Bundle went: %v, %v", entries, err)
	}
}
