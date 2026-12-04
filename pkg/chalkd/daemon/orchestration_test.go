package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/orchestration"
)

type quorumArgs struct {
	Excluding string `json:"excluding"`
}

// orchestrationDir writes a program's description, as its ProgramResponse, chalkd's built-in
// one, the hooks' spec and a descriptor with the quorum gate given args to a new directory.
func orchestrationDir(t *testing.T, args string) string {
	t.Helper()
	dir := t.TempDir()
	quorum := hook.Read("quorum", func(context.Context, hook.Call, quorumArgs) hook.Result[hook.None] {
		return hook.OK(hook.None{}, "")
	})
	program, err := protojson.Marshal(&hookv1.ProgramResponse{Response: &hookv1.ProgramResponse_Description{Description: hook.Describe(quorum)}})
	if err != nil {
		t.Fatal(err)
	}
	_, builtin, _ := hooksChalkd(t, "", "hooks", "describe", "--flavor", "acmedb")
	spec := map[string]any{
		"quorum": map[string]any{"builtin": false, "program": []string{"/nix/store/aaaa-hooks/bin/hooks"}, "role": "reader", "sandbox": map[string]any{"PrivateNetwork": true}, "describe": filepath.Join(dir, "describe-0.json")},
		"zeta":   map[string]any{"builtin": true, "program": nil, "role": "reader", "sandbox": map[string]any{}, "describe": filepath.Join(dir, "builtin.json")},
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	descriptor := `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "facts": {"hook": "zeta"},
		"phases": {"beforeReboot": {"gates": [{"hook": "quorum", "on": "target", "args": ` + args + `}]}}}`
	for name, data := range map[string]string{"describe-0.json": string(program), "builtin.json": builtin, "spec.json": string(specJSON), "descriptor.json": descriptor} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// chalkd orchestration check writes hooks.json and the normalised descriptor of a descriptor
// that checks clean.
func TestOrchestrationCheck(t *testing.T) {
	dir := orchestrationDir(t, `{"excluding": "target.name"}`)
	out := filepath.Join(dir, "out")
	status, _, errOut := hooksChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", filepath.Join(dir, "spec.json"), "--out", out, filepath.Join(dir, "descriptor.json"))
	if status != 0 {
		t.Fatalf("exit %d: %s", status, errOut)
	}
	hooks, err := os.ReadFile(filepath.Join(out, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	orch, err := os.ReadFile(filepath.Join(out, "orchestration.json"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := orchestration.Load(orch, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if e, s, ok := b.Hooks.Hook("quorum"); !ok || e.Program[0] != "/nix/store/aaaa-hooks/bin/hooks" || e.Sandbox["PrivateNetwork"] != true || s.Effect != hookv1.HookSchema_EFFECT_READ {
		t.Errorf("quorum: %+v %v", e, s)
	}
	if e, _, ok := b.Hooks.Hook("zeta"); !ok || !e.Builtin {
		t.Errorf("zeta: %+v", e)
	}
	if !strings.HasPrefix(string(orch), "{\n  \"apiVersion\": \"orchestration.chalkos.dev/v1alpha1\",\n") || b.Descriptor.Phases["beforeReboot"].Gates[0].Args["excluding"] != "target.name" {
		t.Errorf("orchestration.json:\n%s", orch)
	}

	// Without a descriptor, hooks.json alone.
	out = filepath.Join(dir, "hooks-only")
	if status, _, errOut := hooksChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", filepath.Join(dir, "spec.json"), "--out", out); status != 0 {
		t.Fatalf("hooks alone: exit %d: %s", status, errOut)
	}
	if _, err := os.Stat(filepath.Join(out, "orchestration.json")); !os.IsNotExist(err) {
		t.Errorf("orchestration.json without a descriptor: %v", err)
	}
}

// A problem of the descriptor is printed, and the check fails.
func TestOrchestrationCheckProblem(t *testing.T) {
	dir := orchestrationDir(t, `{"exclude": "target.name"}`)
	status, _, errOut := hooksChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", filepath.Join(dir, "spec.json"), "--out", filepath.Join(dir, "out"), filepath.Join(dir, "descriptor.json"))
	if status != 1 || !strings.Contains(errOut, `chalkos.orchestration.phases.beforeReboot.gates[0]: hook quorum takes no argument "exclude" (it takes: excluding)`+"\n") {
		t.Errorf("exit %d: %s", status, errOut)
	}
}

// A hook its program does not describe is named.
func TestOrchestrationCheckUndescribedHook(t *testing.T) {
	dir := orchestrationDir(t, `{"excluding": "target.name"}`)
	spec := filepath.Join(dir, "spec.json")
	data, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), `"quorum":`, `"qorum":`, 1))
	if err := os.WriteFile(spec, data, 0o644); err != nil {
		t.Fatal(err)
	}
	status, _, errOut := hooksChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", spec, "--out", filepath.Join(dir, "out"))
	if status != 1 || !strings.Contains(errOut, "hook qorum: its program describes no hook called qorum (it describes: quorum)") {
		t.Errorf("exit %d: %s", status, errOut)
	}
}
