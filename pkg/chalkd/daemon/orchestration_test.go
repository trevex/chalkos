package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

type quorumArgs struct {
	Excluding string `json:"excluding"`
}

// orchestrationDir writes two programs' descriptions, as their ProgramResponses, the hooks' spec
// and a descriptor with the quorum gate given args to a new directory.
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
	zeta := hook.Read("zeta", func(context.Context, hook.Call, hook.None) hook.Result[hook.None] { return hook.OK(hook.None{}, "") })
	other, err := protojson.Marshal(&hookv1.ProgramResponse{Response: &hookv1.ProgramResponse_Description{Description: hook.Describe(zeta)}})
	if err != nil {
		t.Fatal(err)
	}
	spec := map[string]any{
		"quorum": map[string]any{"program": []string{"/nix/store/aaaa-hooks/bin/hooks"}, "role": "reader", "sandbox": map[string]any{"PrivateNetwork": true}, "describe": filepath.Join(dir, "describe-0.json")},
		"zeta":   map[string]any{"program": []string{"/nix/store/bbbb-zeta/bin/zeta"}, "role": "reader", "sandbox": map[string]any{}, "describe": filepath.Join(dir, "describe-1.json")},
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	descriptor := `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "facts": {"hook": "zeta"},
		"phases": {"beforeReboot": {"gates": [{"hook": "quorum", "on": "target", "args": ` + args + `}]}}}`
	for name, data := range map[string]string{"describe-0.json": string(program), "describe-1.json": string(other), "spec.json": string(specJSON), "descriptor.json": descriptor} {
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
	status, _, errOut := runChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", filepath.Join(dir, "spec.json"), "--out", out, filepath.Join(dir, "descriptor.json"))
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
	if e, _, ok := b.Hooks.Hook("zeta"); !ok || e.Program[0] != "/nix/store/bbbb-zeta/bin/zeta" {
		t.Errorf("zeta: %+v", e)
	}
	if !strings.HasPrefix(string(orch), "{\n  \"apiVersion\": \"orchestration.chalkos.dev/v1alpha1\",\n") || b.Descriptor.Phases["beforeReboot"].Gates[0].Args["excluding"] != "target.name" {
		t.Errorf("orchestration.json:\n%s", orch)
	}

	// Without a descriptor, hooks.json alone.
	out = filepath.Join(dir, "hooks-only")
	if status, _, errOut := runChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", filepath.Join(dir, "spec.json"), "--out", out); status != 0 {
		t.Fatalf("hooks alone: exit %d: %s", status, errOut)
	}
	if _, err := os.Stat(filepath.Join(out, "orchestration.json")); !os.IsNotExist(err) {
		t.Errorf("orchestration.json without a descriptor: %v", err)
	}
}

// A problem of the descriptor is printed, and the check fails.
func TestOrchestrationCheckProblem(t *testing.T) {
	dir := orchestrationDir(t, `{"exclude": "target.name"}`)
	status, _, errOut := runChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", filepath.Join(dir, "spec.json"), "--out", filepath.Join(dir, "out"), filepath.Join(dir, "descriptor.json"))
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
	status, _, errOut := runChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", spec, "--out", filepath.Join(dir, "out"))
	if status != 1 || !strings.Contains(errOut, "hook qorum: its program describes no hook called qorum (it describes: quorum)") {
		t.Errorf("exit %d: %s", status, errOut)
	}
}

// An operation's issue step names an x509-ca material the image's secrets.json, which --secrets
// names, declares.
func TestOrchestrationCheckSecrets(t *testing.T) {
	dir := orchestrationDir(t, `{"excluding": "target.name"}`)
	descriptor := filepath.Join(dir, "descriptor.json")
	data, err := os.ReadFile(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	withOp := strings.Replace(string(data), `"phases"`, `"commands": {"names": ["acmedb"]}, "operations": {"cert": {"help": "Issue a certificate", "derivesFrom": ["ca"], "steps": [
		{"engine": "issue", "issue": {"from": "ca", "usages": ["client"], "subject": {"commonName": "'alice'"}, "validity": "'1h'"},
		 "output": {"name": "cert", "type": "credential", "file": {"default": "cert.pem", "mode": "0600"}}}]}}, "phases"`, 1)
	secrets := filepath.Join(dir, "secrets.json")
	for name, data := range map[string]string{
		descriptor: withOp,
		secrets:    `{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "acmedb", "materials": {"ca": {"type": "x509-ca", "subject": {"commonName": "acmedb-ca"}, "algorithm": "ecdsa-p256", "lifetime": "87600h"}}}`,
	} {
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"orchestration", "check", "--flavor", "acmedb", "--hooks", filepath.Join(dir, "spec.json"), "--out", filepath.Join(dir, "out")}
	if status, _, errOut := runChalkd(t, "", append(args, descriptor)...); status != 1 || !strings.Contains(errOut, "chalkos.orchestration.operations.cert.steps[0].issue.from: ca is no x509-ca material of the image's secrets.json") {
		t.Errorf("without --secrets: exit %d: %s", status, errOut)
	}
	if status, _, errOut := runChalkd(t, "", append(args, "--secrets", secrets, descriptor)...); status != 0 {
		t.Errorf("with --secrets: exit %d: %s", status, errOut)
	}
}

// --delivery-check names the hook chalkd calls before a delivery, which hooks.json records as its
// point; a hook not shaped as a delivery check fails the check.
func TestOrchestrationCheckDeliveryCheck(t *testing.T) {
	dir := orchestrationDir(t, `{"excluding": "target.name"}`)
	check := hook.DeliveryCheck("check-delivery", func(context.Context, hook.Call, hook.Delivery) hook.Result[hook.DeliveryFacts] {
		return hook.OK(hook.DeliveryFacts{}, "")
	})
	quorum := hook.Read("quorum", func(context.Context, hook.Call, quorumArgs) hook.Result[hook.None] {
		return hook.OK(hook.None{}, "")
	})
	program, err := protojson.Marshal(&hookv1.ProgramResponse{Response: &hookv1.ProgramResponse_Description{Description: hook.Describe(quorum, check)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "describe-0.json"), program, 0o644); err != nil {
		t.Fatal(err)
	}
	spec := filepath.Join(dir, "spec.json")
	var m map[string]any
	data, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	m["check-delivery"] = map[string]any{"program": []string{"/nix/store/aaaa-hooks/bin/hooks"}, "role": "operator", "sandbox": map[string]any{}, "describe": filepath.Join(dir, "describe-0.json")}
	if data, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	status, _, errOut := runChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", spec, "--delivery-check", "check-delivery", "--out", out)
	if status != 0 {
		t.Fatalf("exit %d: %s", status, errOut)
	}
	hooks, err := os.ReadFile(filepath.Join(out, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	table, err := hook.ParseTable(hooks)
	if err != nil || table.Points.DeliveryCheck != "check-delivery" {
		t.Errorf("hooks.json names the delivery check %q: %v", table.Points.DeliveryCheck, err)
	}
	status, _, errOut = runChalkd(t, "", "orchestration", "check", "--flavor", "acmedb", "--hooks", spec, "--delivery-check", "quorum", "--out", filepath.Join(dir, "bad"))
	if status == 0 || !strings.Contains(errOut, "the delivery check quorum takes arguments of its own") {
		t.Errorf("a quorum hook as the delivery check: exit %d: %s", status, errOut)
	}
}

// runChalkd runs chalkd's command line args with stdin and returns its status and output.
func runChalkd(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	root := daemon{}.newCommand()
	var stdout, stderr bytes.Buffer
	root.SetArgs(args)
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	return chalkd.Execute(root), stdout.String(), stderr.String()
}
