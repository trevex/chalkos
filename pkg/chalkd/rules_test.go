package chalkd

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/facts"
	"github.com/chalkos-dev/chalkos/pkg/install"
)

// A fact a rule reads that cannot be loaded refuses the config, without a reason, as it may load
// next time, and changes nothing.
func TestApplyConfigRefusesWhenAFactCannotBeLoaded(t *testing.T) {
	s, r := configServer(t)
	write(t, filepath.Join(s.Paths.StateDir, "storage", "storage.json"), "{")
	r.Calls = nil
	_, err := sendConfig(s, nextConfig)
	if codeOf(err) != connect.CodeFailedPrecondition || !reasonOf(err).IsZero() || !strings.Contains(err.Error(), "cannot check: fact recorded: ") || !strings.Contains(err.Error(), "storage.json is not JSON") {
		t.Fatalf("err = %v", err)
	}
	if len(r.Calls) != 0 {
		t.Errorf("ran %v", r.Calls)
	}
}

// stdinRecorder answers every command fact with null and keeps what it read.
type stdinRecorder struct{ stdin []byte }

func (r *stdinRecorder) Run(_ context.Context, _ facts.Command, stdin []byte, _ int, _ io.Writer) ([]byte, error) {
	r.stdin = stdin
	return []byte("null"), nil
}

// Command facts read the config with its secret values hashed.
func TestCommandFactsReadSecretsHashed(t *testing.T) {
	s, _ := configServer(t)
	rec := &stdinRecorder{}
	s.Facts = rec
	writeContract(t, s, contract.FactsFile, `{"probe": {"command": ["/nix/store/x-probe/bin/probe"]}}`)
	docs, err := config.Parse(strings.NewReader(`apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: s}
spec: {data: {token: plain-secret}}
`))
	if err != nil {
		t.Fatal(err)
	}
	f := s.factsFor(context.Background(), config.Redact(docs), config.Redact(docs), "")
	if _, err := f.Fact("probe"); err != nil {
		t.Fatal(err)
	}
	if len(rec.stdin) == 0 || strings.Contains(string(rec.stdin), "plain-") {
		t.Errorf("the command read %s", rec.stdin)
	}
}

// withBrokenRule is the schema raw with a kind's rule that does not compile.
func withBrokenRule(t *testing.T, raw []byte) []byte {
	t.Helper()
	var sch map[string]any
	if err := json.Unmarshal(raw, &sch); err != nil {
		t.Fatal(err)
	}
	sch["x-chalkos-kind"].(map[string]any)["rules"] = []any{map[string]any{"rule": "documents =="}}
	data, err := json.Marshal(sch)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Rules of the running image that do not compile are the node's failure, not the request's.
func TestApplyConfigRunningRulesThatDoNotCompile(t *testing.T) {
	s, _ := configServer(t)
	name := filepath.Join(contract.SchemasDir, "storage.chalkos.dev_v1alpha1_SystemDisk.json")
	raw, err := os.ReadFile(contractFile(s, name))
	if err != nil {
		t.Fatal(err)
	}
	writeContract(t, s, name, string(withBrokenRule(t, raw)))
	_, err = sendConfig(s, baseConfig)
	if codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "the running image's rules: SystemDisk: rule ") {
		t.Errorf("err = %v", err)
	}
}

// Rules of the image an installer's install writes that do not compile leave its checker unable
// to check config, which refuses the install.
func TestInstallRulesThatDoNotCompile(t *testing.T) {
	s, _ := newTestServer(t, maintenance, vda)
	s.Installer = true
	schemas := fixtureSchemas(t)
	schemas["storage.chalkos.dev_v1alpha1_SystemDisk.json"] = withBrokenRule(t, schemas["storage.chalkos.dev_v1alpha1_SystemDisk.json"])
	var got install.PartsRequest
	var checked install.Checked
	s.FromParts = checkedFromParts(imageWith(t, s, schemas, ""), &got, &checked)
	h := header(t, &nodev1.InstallHeader_Disk{Disk: &nodev1.DiskReference{Serial: "chalk-target"}})
	h.Image = &nodev1.ImageHeader{ImageId: "chalkos", Platform: "metal", Architecture: "x86-64", RootHash: newImage}
	contractOf(h).Schemas = schemas
	err := sendInstall(t, s, h, nil)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "the image cannot check config: the image's rules: SystemDisk: rule ") {
		t.Errorf("err = %v", err)
	}
}
