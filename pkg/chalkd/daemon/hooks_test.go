package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/hook"
)

// hooksPlugin is the plugin of a flavor with two built-in hooks.
type hooksPlugin struct{ chalkdtest.Stub }

type greeting struct {
	Greeting string `json:"greeting"`
}

func (hooksPlugin) Hooks() []hook.Handler {
	return []hook.Handler{
		hook.Read("zeta", func(_ context.Context, c hook.Call, _ hook.None) hook.Result[greeting] {
			return hook.OK(greeting{"hello " + c.Self}, "greeted")
		}),
		hook.Write("alpha", func(context.Context, hook.Call, hook.None) hook.Result[hook.None] {
			return hook.OK(hook.None{}, "done")
		}),
	}
}

// hooksChalkd runs chalkd built with the hooks plugin as acmedb and returns its status and output.
func hooksChalkd(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	acmedb := func(flavor.Node) flavor.Plugin { return hooksPlugin{chalkdtest.Stub{Name: "acmedb"}} }
	root, err := daemon{flavors: []flavor.Factory{acmedb, factory("other")}}.newCommand()
	if err != nil {
		t.Fatal(err)
	}
	// chalkd hooks run sets the process's loggers, which are the test's again afterwards.
	logger, out, flags := slog.Default(), log.Writer(), log.Flags()
	defer func() {
		slog.SetDefault(logger)
		log.SetOutput(out)
		log.SetFlags(flags)
	}()
	var stdout, stderr bytes.Buffer
	root.SetArgs(args)
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	return chalkd.Execute(root), stdout.String(), stderr.String()
}

// chalkd hooks describe prints a flavor's built-in hooks sorted; another flavor's has none.
func TestHooksDescribe(t *testing.T) {
	status, out, errOut := hooksChalkd(t, "", "hooks", "describe", "--flavor", "acmedb")
	if status != 0 {
		t.Fatalf("exit %d: %s", status, errOut)
	}
	var d hookv1.Description
	if err := protojson.Unmarshal([]byte(out), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Hooks) != 2 || d.Hooks[0].Name != "alpha" || d.Hooks[1].Name != "zeta" || d.ApiVersions[0] != hook.APIVersion {
		t.Errorf("description %v", &d)
	}
	status, out, _ = hooksChalkd(t, "", "hooks", "describe", "--flavor", "other")
	if err := protojson.Unmarshal([]byte(out), &d); status != 0 || err != nil || len(d.Hooks) != 0 {
		t.Errorf("a flavor without hooks: exit %d, %v %v", status, &d, err)
	}
	if status, _, _ := hooksChalkd(t, "", "hooks", "describe"); status != 2 {
		t.Errorf("without --flavor: exit %d", status)
	}
}

// chalkd hooks run answers a hook call as a hook program does, and exits as one.
func TestHooksRun(t *testing.T) {
	req := `{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","callId":"abcdef01","self":"n1","run":{"hook":"zeta"}}`
	status, out, errOut := hooksChalkd(t, req, "hooks", "run", "--flavor", "acmedb")
	if status != 0 {
		t.Fatalf("exit %d: %s", status, errOut)
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	run, _ := resp["run"].(map[string]any)
	if run["result"] != "RESULT_OK" || run["facts"].(map[string]any)["greeting"] != "hello n1" {
		t.Errorf("response %s", out)
	}
	if status, _, _ := hooksChalkd(t, strings.Replace(req, "zeta", "nope", 1), "hooks", "run", "--flavor", "acmedb"); status != hook.ExitBadRequest {
		t.Errorf("a hook it lacks: exit %d", status)
	}
}

// An image without hooks.json and orchestration.json has no bundle; one whose files do not parse
// stops chalkd.
func TestLoadBundle(t *testing.T) {
	dir := t.TempDir()
	if b, err := loadBundle(dir); b != nil || err != nil {
		t.Errorf("without files: %v, %v", b, err)
	}
	path := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(path, []byte(`{"apiVersion": "hooks.chalkos.dev/v2"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadBundle(dir); err == nil || !strings.Contains(err.Error(), "this chalkd reads hooks.chalkos.dev/v1") {
		t.Errorf("a table of another version: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"apiVersion": "hooks.chalkos.dev/v1", "flavor": "acmedb", "hooks": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := loadBundle(dir); err != nil || b.Hooks.Flavor != "acmedb" || b.Descriptor != nil {
		t.Errorf("a table: %v, %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "orchestration.json"), []byte(`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := loadBundle(dir); err != nil || b.Descriptor.Flavor != "acmedb" || len(b.NodeHealth()) != 0 {
		t.Errorf("a table and a descriptor: %v, %v", b, err)
	}
}
