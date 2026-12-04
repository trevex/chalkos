package chalkd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	checkv1 "github.com/trevex/chalkos/pkg/api/check/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/check"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/config/slot"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/facts"
	"github.com/trevex/chalkos/pkg/identity"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/rules"
	"github.com/trevex/chalkos/pkg/schema/schematest"
	"github.com/trevex/chalkos/pkg/storage"
	"github.com/trevex/chalkos/pkg/testwait"
	"github.com/trevex/chalkos/pkg/tool"
	"github.com/trevex/chalkos/pkg/tool/tooltest"
)

// baseConfig is a node of the test server's image without Kubernetes, with a Demo whose token is a
// secret.
const baseConfig = `
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec: {disk: {path: /dev/vda}}
---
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

const timeSyncConfig = `---
apiVersion: time.chalkos.dev/v1alpha1
kind: TimeSync
metadata: {name: time}
spec: {servers: [{host: ntp.lan}]}
`

// schemaFixtures hold the schemas of the built-in kinds, of a networkd Network and of the Demo
// extension kind, whose token is a secretRef.
var schemaFixtures = []string{
	schematest.Builtin,
	schematest.Networkd,
	schematest.Image,
}

// fixtureSchemas returns the fixture schemas by file name, as an install header carries them.
func fixtureSchemas(t *testing.T) map[string][]byte {
	t.Helper()
	return schematest.Files(t, schemaFixtures...)
}

// writeSchemas writes the fixture schemas into the test server's contract and loads it again.
func writeSchemas(t *testing.T, s *Server) {
	t.Helper()
	for name, b := range fixtureSchemas(t) {
		write(t, filepath.Join(contractFile(s, contract.SchemasDir), name), string(b))
	}
	reloadContract(t, s)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func hashOf(t *testing.T, text string) string {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	h, err := config.Hash(docs)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// configServer is a normal-mode server of node n1, as its node certificate names it, that runs
// baseConfig: STATE holds the set, the identity it translates to and that identity's storage
// section, pinned. The image has the built-in effects, and demo.service, granted the Demo kind,
// which restarts when the output demo, the Demo documents, changes.
func configServer(t *testing.T) (*Server, *tooltest.Runner) {
	t.Helper()
	s, r := newTestServer(t, normal, vda, vdb)
	withNodeCertificate(t, s)
	writeSchemas(t, s)
	writeServices(t, s, `{"demo": {"kinds": ["Demo"]}}`)
	writeOutputs(t, s, map[string]outputs.Definition{
		"demo":     demoOutput(t, s, `cat > "$OUT/demo.json"`, ""),
		"networkd": networkdOutput(t, s),
		"chrony":   chronyOutput(t, s),
	})
	writeEffects(t, s, `{"demo": {"outputs": ["demo"], "restart": ["demo.service"]}}`)
	schemas := s.Loader.Contract.Schemas
	c, err := configure("n1", baseConfig, schemas, config.Target{Platform: "metal"})
	if err != nil {
		t.Fatal(err)
	}
	var id identity.Identity
	if err := json.Unmarshal(c.Identity, &id); err != nil {
		t.Fatal(err)
	}
	section, err := json.Marshal(id.Storage)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.Paths.StateDir, "storage")
	write(t, filepath.Join(dir, "storage.json"), string(section))
	writePins(t, s, systemPin(map[string]string{"var": varUUID}))
	if err := slot.Write(slotOf(t, s), c); err != nil {
		t.Fatal(err)
	}
	// As at boot: the outputs, networkd's and chrony's among them, are in place.
	if err := s.Loader.Load(); err != nil {
		t.Fatal(err)
	}
	return s, r
}

func sendConfig(s *Server, text string) (*nodev1.ApplyConfigResponse, error) {
	resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: text})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func TestApplyConfig(t *testing.T) {
	s, r := configServer(t)
	next := strings.NewReplacer("token: s3cret", "token: n3w", "name: first", "name: second").Replace(baseConfig)

	resp, err := sendConfig(s, next)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"systemctl show --property=ActiveState --value demo.service", "systemctl try-restart demo.service"}; !slices.Equal(r.Calls, want) {
		t.Errorf("commands = %v, want %v", r.Calls, want)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"demo.service"}) || len(resp.Changes) != 0 {
		t.Errorf("response = %+v", resp)
	}
	if v, err := slot.Version(slotOf(t, s)); err != nil || v != hashOf(t, next) {
		t.Errorf("stored version = %q, %v; want the hash of the delivered documents", v, err)
	}
	stored := readFile(t, filepath.Join(slotOf(t, s), "documents", "demo.example.org", "Demo", "one.json"))
	if !strings.Contains(stored, `"name":"second"`) || !strings.Contains(stored, `"replicas":1`) {
		t.Errorf("stored Demo = %s, want the new name and the schema's default replicas", stored)
	}
	if info, err := os.Stat(filepath.Join(slotOf(t, s), "documents", "secrets", "demo.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("stored Secret: %v, %v", info, err)
	}
	var id identity.Identity
	if err := json.Unmarshal([]byte(identityOf(t, s)), &id); err != nil ||
		id.Hostname != "n1" || id.Platform != "metal" {
		t.Errorf("identity on STATE = %+v, %v", id, err)
	}
	if got := readFile(t, filepath.Join(s.Loader.RunDir, "credentials", "demo", "demo.token")); got != "n3w" {
		t.Errorf("demo's credential = %q", got)
	}
	if got := readFile(t, filepath.Join(s.Loader.Render.Root, "demo", "demo.json")); !strings.Contains(got, `"name":"second"`) || !strings.Contains(got, `"node":{"name":"n1"}`) || strings.Contains(got, "n3w") {
		t.Errorf("the output demo = %s, want the new Demo for n1 without the secret", got)
	}
	runConfig, err := filepath.EvalSymlinks(filepath.Join(s.Loader.RunDir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	err = filepath.WalkDir(runConfig, func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		files = append(files, strings.TrimPrefix(path, runConfig+"/"))
		if text := readFile(t, path); strings.Contains(text, "n3w") || strings.Contains(text, "s3cret") {
			t.Errorf("%s holds a secret value: %s", path, text)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(files, "demo.example.org/Demo/one.json") || slices.ContainsFunc(files, func(f string) bool { return strings.Contains(f, "Secret") }) {
		t.Errorf("/run/chalkos/config holds %v", files)
	}
}

// An effect on a kind fires when a document of the kind changes, or a Secret one of them
// references, and not when another kind changes.
func TestApplyConfigTakesEffectsOnKinds(t *testing.T) {
	for name, tc := range map[string]struct {
		next string
		want bool
	}{
		"a changed Demo":   {strings.Replace(baseConfig, "name: first", "name: second", 1), true},
		"a rotated Secret": {strings.Replace(baseConfig, "token: s3cret", "token: n3w", 1), true},
		"another kind":     {baseConfig + timeSyncConfig, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := configServer(t)
			writeEffects(t, s, `{"demo-kind": {"kinds": ["Demo"], "restart": ["kind.service"]}}`)
			resp, err := sendConfig(s, tc.next)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(resp.RestartedUnits, "kind.service"); got != tc.want {
				t.Errorf("restarted %v; want kind.service among them: %v", resp.RestartedUnits, tc.want)
			}
		})
	}
}

// TestApplyConfigRetriesEffectsOnKinds: a delivery that renames a Demo, whose kind effect is due,
// and fails part way leaves the baseline, so a retry of the same config still restarts the kind
// effect's unit, and the same config again, once it is applied whole, finds nothing changed.
func TestApplyConfigRetriesEffectsOnKinds(t *testing.T) {
	s, r := configServer(t)
	writeEffects(t, s, `{"demo-kind": {"kinds": ["Demo"], "restart": ["kind.service"]}}`)
	renamed := strings.Replace(baseConfig, "name: first", "name: second", 1)
	r.Rules = []tooltest.Rule{{Prefix: "systemctl try-restart", Err: errors.New("exit status 1")}}
	if _, err := sendConfig(s, renamed); err == nil || !strings.Contains(err.Error(), "kind.service") {
		t.Fatalf("err = %v, want kind.service named among the units to restart by hand", err)
	}
	r.Rules, r.Calls = nil, nil
	resp, err := sendConfig(s, renamed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(resp.RestartedUnits, "kind.service") {
		t.Errorf("the retry restarted %v, want kind.service among them", resp.RestartedUnits)
	}
	if _, err := os.Stat(s.Paths.EffectsBaseline); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("baseline after a delivery applied whole: %v", err)
	}
	r.Calls = nil
	resp, err = sendConfig(s, renamed)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(resp.RestartedUnits, "kind.service") {
		t.Errorf("the same config again restarted %v", resp.RestartedUnits)
	}
}

// lateHookEffects restart demo.service when the demo output changes, and run hook after the
// restarts' states are read, so a hook that fails ends a delivery that restarted demo.service.
const lateHookEffects = `{"demo": {"outputs": ["demo"], "restart": ["demo.service"]}, "late": {"outputs": ["demo"], "run": ["hook"]}}`

// TestApplyConfigUndoesAFailedDelivery: a delivery that fails after it restarted demo.service on
// its config leaves demo.service running that config. The delivery of the config from before it,
// which the baseline holds, restarts demo.service again, and so does one after a delivery that
// failed before it wrote the slot, whose outputs were rendered.
func TestApplyConfigUndoesAFailedDelivery(t *testing.T) {
	s, r := configServer(t)
	writeContract(t, s, contract.EffectsFile, lateHookEffects)
	r.Rules = append([]tooltest.Rule{{Prefix: "hook", Err: errors.New("exit status 1"), Times: 1}}, r.Rules...)
	if _, err := sendConfig(s, nextConfig); err == nil || !strings.Contains(err.Error(), "run hook") {
		t.Fatalf("err = %v, want the hook's failure", err)
	}
	if !slices.Contains(r.Calls, "systemctl try-restart demo.service") {
		t.Fatalf("the failed delivery ran %v, want demo.service restarted", r.Calls)
	}
	r.ResetCalls()
	if _, err := sendConfig(s, baseConfig); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl try-restart demo.service") {
		t.Errorf("the config from before ran %v, want demo.service restarted", r.Calls)
	}
	if exists(s.Paths.EffectsBaseline) {
		t.Error("the baseline stays after a delivery applied whole")
	}
	r.ResetCalls()
	if _, err := sendConfig(s, baseConfig); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(r.Calls, "systemctl try-restart demo.service") {
		t.Errorf("the same config again ran %v", r.Calls)
	}
}

// TestApplyConfigUndoesADeliveryThatStoppedPartWay: a delivery that stops while it restarts
// demo.service on its config, as a crash or a panic stops it, returns no error to record. The
// baseline holds it from before its first change, so the delivery of the config from before it
// restarts demo.service again.
func TestApplyConfigUndoesADeliveryThatStoppedPartWay(t *testing.T) {
	s, r := configServer(t)
	stopped := false
	r.Before = func(line string) {
		if line == "systemctl try-restart demo.service" && !stopped {
			stopped = true
			panic("stopped")
		}
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = sendConfig(s, nextConfig)
	}()
	if !stopped {
		t.Fatalf("the delivery ran %v, want demo.service restarted", r.Calls)
	}
	r.ResetCalls()
	if _, err := sendConfig(s, baseConfig); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl try-restart demo.service") {
		t.Errorf("the config from before ran %v, want demo.service restarted", r.Calls)
	}
}

// TestApplyConfigUndoesAFailedDeliveryOnItsFacts: a delivery that fails after it restarted
// namer.service on the host name it wrote, which a rule reads as a fact alone, leaves
// namer.service running that host name. The delivery of the config from before it compares the
// facts with that delivery's as well, and restarts namer.service again.
func TestApplyConfigUndoesAFailedDeliveryOnItsFacts(t *testing.T) {
	s, r := configServer(t)
	writeContract(t, s, contract.FactsFile, `{"node": {"file": "`+filepath.Join(s.Loader.RunDir, "node.json")+`", "fields": ["hostname"]}}`)
	writeContract(t, s, contract.EffectsFile, `{"namer": {"when": "facts.node != oldFacts.node", "restart": ["namer.service"]},
	  "late": {"when": "facts.node != oldFacts.node", "run": ["hook"]}}`)
	r.Rules = append([]tooltest.Rule{{Prefix: "hook", Err: errors.New("exit status 1"), Times: 1}}, r.Rules...)
	if _, err := sendConfig(s, baseConfig+hostConfig("default", "h2")); err == nil || !strings.Contains(err.Error(), "run hook") {
		t.Fatalf("err = %v, want the hook's failure", err)
	}
	if !slices.Contains(r.Calls, "systemctl try-restart namer.service") {
		t.Fatalf("the failed delivery ran %v, want namer.service restarted", r.Calls)
	}
	for _, step := range []struct {
		name     string
		restarts bool
	}{{"the config from before", true}, {"the same config again", false}} {
		r.ResetCalls()
		resp, err := sendConfig(s, baseConfig)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(r.Calls, "systemctl try-restart namer.service"); got != step.restarts {
			t.Errorf("%s: restarted %v, want %v: %v", step.name, got, step.restarts, r.Calls)
		}
		if len(resp.Warnings) > 0 {
			t.Errorf("%s: warnings %q", step.name, resp.Warnings)
		}
	}
}

// factSequence answers every command fact with the first of its values, which it drops while
// others follow.
type factSequence struct{ values []string }

func (f *factSequence) Run(context.Context, facts.Command, []byte, int, io.Writer) ([]byte, error) {
	v := f.values[0]
	if len(f.values) > 1 {
		f.values = f.values[1:]
	}
	return []byte(v), nil
}

// TestApplyConfigUndoesAFailedDeliveryOfTheSameConfig: a delivery that keeps the config, as a
// share's does, can change a fact alone. One that fails after it restarted namer.service on the
// fact it changed leaves namer.service running that fact. The next delivery, which finds the fact
// as it was, restarts namer.service again.
func TestApplyConfigUndoesAFailedDeliveryOfTheSameConfig(t *testing.T) {
	s, r := configServer(t)
	lock := &factSequence{values: []string{`"a"`, `"b"`}}
	s.Facts = lock
	writeContract(t, s, contract.FactsFile, `{"lock": {"command": ["/nix/store/x-lock/bin/lock"]}}`)
	writeContract(t, s, contract.EffectsFile, `{"namer": {"when": "facts.lock != oldFacts.lock", "restart": ["namer.service"]},
	  "late": {"when": "facts.lock != oldFacts.lock", "run": ["hook"]}}`)
	r.Rules = append([]tooltest.Rule{{Prefix: "hook", Err: errors.New("exit status 1"), Times: 1}}, r.Rules...)
	if _, err := sendConfig(s, baseConfig); err == nil || !strings.Contains(err.Error(), "run hook") {
		t.Fatalf("err = %v, want the hook's failure", err)
	}
	if !slices.Contains(r.Calls, "systemctl try-restart namer.service") {
		t.Fatalf("the failed delivery ran %v, want namer.service restarted", r.Calls)
	}
	lock.values = []string{`"a"`}
	r.ResetCalls()
	if _, err := sendConfig(s, baseConfig); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl try-restart namer.service") {
		t.Errorf("the fact as it was ran %v, want namer.service restarted", r.Calls)
	}
}

// TestApplyConfigUndoesADeliveryFailedBeforeItsSlot: a delivery that fails before it writes the
// slot runs the flavor action its rule asks for on the identity and the flavor's files of its
// config. The delivery of the config from before it runs the action again.
func TestApplyConfigUndoesADeliveryFailedBeforeItsSlot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to read-only directories")
	}
	s, _ := configServer(t)
	addKubernetes(t, s, k8s.KindWorker, true)
	writeContract(t, s, contract.EffectsFile, `{"named": {"when": "config[\"demo.example.org/v1alpha1\"].Demo.one.spec.name != oldConfig[\"demo.example.org/v1alpha1\"].Demo.one.spec.name", "chalkd": "kubernetes:reload"}}`)
	var acted []string
	s.actedOnSelf = func(name string) { acted = append(acted, name) }
	slots := filepath.Dir(slotOf(t, s))
	// The directory of slots takes no new slot directory.
	if err := os.Chmod(slots, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(slots, 0o755) })
	if _, err := sendConfig(s, nextConfig); err == nil || !strings.Contains(err.Error(), "store the config") {
		t.Fatalf("err = %v, want the slot's failure", err)
	}
	if !slices.Contains(acted, "kubernetes:reload") {
		t.Fatalf("the failed delivery acted on itself %v, want kubernetes:reload", acted)
	}
	if err := os.Chmod(slots, 0o755); err != nil {
		t.Fatal(err)
	}
	acted = nil
	if _, err := sendConfig(s, baseConfig); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(acted, "kubernetes:reload") {
		t.Errorf("the config from before acted on itself %v, want kubernetes:reload", acted)
	}
}

// TestApplyConfigComparesKindsWithTheBaselineOnAKeptDelivery: a delivery without config checks no
// document against schemas, so it compares a kind's hash, here and in the baseline an earlier
// failed delivery left, with the running image's own schemas; without them a Secret a kind's
// documents reference would make the kind look changed, and its effect would wrongly fire.
func TestApplyConfigComparesKindsWithTheBaselineOnAKeptDelivery(t *testing.T) {
	s, r := configServer(t)
	writeEffects(t, s, `{"demo-kind": {"kinds": ["Demo"], "restart": ["kind.service"]}}`)
	next := baseConfig + networkConfig
	r.Rules = []tooltest.Rule{{Prefix: "systemctl reload systemd-networkd.service", Err: errors.New("exit status 1")}}
	if _, err := sendConfig(s, next); err == nil {
		t.Fatal("the failed reload went unreported")
	}
	if _, err := os.Stat(s.Paths.EffectsBaseline); err != nil {
		t.Fatalf("baseline: %v, want one left by the failed reload", err)
	}
	r.Rules, r.Calls = nil, nil
	resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Trust: withOSCAs(s, s.Certificate.OSCA())})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(resp.RestartedUnits, "kind.service") {
		t.Errorf("restarted %v, want kind.service left alone: Demo's kind did not change", resp.RestartedUnits)
	}
}

// TestApplyConfigTakesTheNodesNameFromItsCertificate translates the config, whose documents name
// no node, for the node its node certificate names, names that node in a refusal, and translates
// no config on a node without a node certificate.
func TestApplyConfigTakesTheNodesNameFromItsCertificate(t *testing.T) {
	s, _ := configServer(t)
	doc := baseConfig
	if _, err := sendConfig(s, doc); err != nil {
		t.Fatal(err)
	}
	var id identity.Identity
	if err := json.Unmarshal([]byte(identityOf(t, s)), &id); err != nil {
		t.Fatal(err)
	}
	if id.Hostname != "n1" {
		t.Errorf("hostname = %q, want n1, the node certificate's name", id.Hostname)
	}
	_, err := sendConfig(s, strings.Replace(doc, "{disk: {path: /dev/vda}}", "{disk: {path: /dev/vda}, var: {size: 1G}}", 1))
	if err == nil || !strings.Contains(err.Error(), "the config takes a reinstall of n1: ") || !strings.Contains(err.Error(), "only a reinstall of n1 carries it out") {
		t.Errorf("err = %v, want a refusal naming n1", err)
	}
	s.Certificate = nil
	if _, err := sendConfig(s, doc); codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "node certificate") {
		t.Errorf("err = %v, want an internal error for the missing node certificate", err)
	}
}

func TestApplyConfigRefusesAnInvalidSet(t *testing.T) {
	s, r := configServer(t)
	_, err := sendConfig(s, strings.Replace(baseConfig, "{disk: {path: /dev/vda}}", "{disk: {path: vda}}", 1))
	if codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), `SystemDisk "system"`) {
		t.Fatalf("err = %v, want a refusal naming the SystemDisk", err)
	}
	if len(r.Calls) != 0 {
		t.Errorf("ran %v for a refused config", r.Calls)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != hashOf(t, baseConfig) {
		t.Error("stored a refused config")
	}
}

// TestApplyConfigOnAKubernetesImage translates config with the running image's image.json.
func TestApplyConfigOnAKubernetesImage(t *testing.T) {
	s, _ := configServer(t)
	kubernetesImage(t, s)
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	var id identity.Identity
	if err := json.Unmarshal([]byte(identityOf(t, s)), &id); err != nil {
		t.Fatal(err)
	}
	if k, ok, err := k8s.NodeIdentityOf(id); !ok || err != nil || k.NodeName != "n1" || !slices.Equal(k.NodeIPs, []string{"192.168.100.21"}) {
		t.Errorf("Kubernetes identity = %+v, %v, %v", k, ok, err)
	}
}

func TestApplyConfigRefusesMalformedImageFacts(t *testing.T) {
	s, r := configServer(t)
	kubernetesImage(t, s)
	write(t, imageFileOf(s), `{"version": "1.37.1"`)
	_, err := sendConfig(s, workerConfig)
	if codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "the image's flavor facts") {
		t.Fatalf("err = %v, want a failure naming the image's flavor facts", err)
	}
	if len(r.Calls) != 0 {
		t.Errorf("ran %v", r.Calls)
	}
}

// TestApplyConfigFailingRestartNamesTheUnits: the error names the units still to restart, for an
// operator who does not deliver the config again: every unit of the systemctl call that failed,
// which does not tell which of them failed. A failed call does not stop the others.
func TestApplyConfigFailingRestartNamesTheUnits(t *testing.T) {
	s, r := configServer(t)
	r.Rules = append(r.Rules,
		tooltest.Rule{Prefix: "systemctl show --property=ActiveState --value chalkos-chrony-dhcp.service", Out: "failed\n"},
		tooltest.Rule{Prefix: "systemctl try-restart demo.service", Err: errors.New("exit status 1")})
	next := strings.Replace(baseConfig, "name: first", "name: second", 1) + timeSyncConfig
	_, err := sendConfig(s, next)
	if err == nil || !strings.Contains(err.Error(), "try-restart demo.service: exit status 1; the delivery is applied, so restart demo.service by hand") || strings.Contains(err.Error(), "chalkos-chrony-dhcp.service by hand") {
		t.Fatalf("err = %v, want it to name demo.service alone", err)
	}
	if !slices.Contains(r.Calls, "systemctl restart chalkos-chrony-dhcp.service") {
		t.Errorf("commands = %v; a failed restart must not stop the others", r.Calls)
	}
}

// TestApplyConfigReloadsThenRestarts: once the delivery is applied, chalkd reloads the units of
// the due effects that run, in one call, then runs their commands, before it restarts any unit; a
// unit it restarts it does not reload. It restarts the units that start too with restart, a
// failed one after reset-failed, and the rest with try-restart, each kind in one call, and names
// the restarted units. An effect fires on a changed output or on its rule.
func TestApplyConfigReloadsThenRestarts(t *testing.T) {
	s, r := configServer(t)
	writeContract(t, s, contract.EffectsFile, `{
	  "demo": {"outputs": ["demo"], "restart": ["demo.service"]},
	  "demo-reload": {"outputs": ["demo"], "reload": ["demo.service"], "run": ["democtl", "reload"]},
	  "logger": {"outputs": ["demo"], "reload": ["logger.service"]},
	  "stopped": {"when": "true", "reload": ["stopped.service"]},
	  "watcher": {"when": "config[\"demo.example.org/v1alpha1\"].Demo.one.spec.name != oldConfig[\"demo.example.org/v1alpha1\"].Demo.one.spec.name", "restart": ["watcher.service"]},
	  "starter": {"outputs": ["demo"], "restart": ["starter.service"], "start": true},
	  "broken": {"outputs": ["demo"], "restart": ["broken.service"]},
	  "idle": {"when": "false", "restart": ["idle.service"]}
	}`)
	r.Rules = append(r.Rules,
		tooltest.Rule{Prefix: "systemctl show --property=ActiveState --value stopped.service", Out: "inactive\n"},
		tooltest.Rule{Prefix: "systemctl show --property=ActiveState --value broken.service", Out: "failed\n"})
	resp, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1))
	if err != nil {
		t.Fatal(err)
	}
	got := r.Calls
	want := []string{
		"systemctl show --property=ActiveState --value demo.service",
		"systemctl show --property=ActiveState --value logger.service",
		"systemctl show --property=ActiveState --value stopped.service",
		"systemctl show --property=ActiveState --value broken.service",
		"systemctl show --property=ActiveState --value starter.service",
		"systemctl show --property=ActiveState --value watcher.service",
		"systemctl show --property=Names,After logger.service broken.service starter.service demo.service watcher.service",
		"systemctl reload logger.service",
		"democtl reload",
		"systemctl reset-failed broken.service",
		"systemctl restart broken.service starter.service",
		"systemctl try-restart demo.service watcher.service",
	}
	if !slices.Equal(got, want) {
		t.Errorf("commands:\n got: %s\nwant: %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
	if !slices.Equal(resp.RestartedUnits, []string{"broken.service", "demo.service", "starter.service", "watcher.service"}) {
		t.Errorf("restarted %v", resp.RestartedUnits)
	}
}

// TestApplyConfigActsInUnitOrder: chalkd hands systemctl the units of each call in their units'
// order, each after those it is ordered after, as systemctl queues their jobs one by one and a
// job queued first runs at once. After names a unit by its main name, which a unit given by an
// alias matches through its Names. A unit ordered against none of the others keeps its place,
// and the units of a cycle keep theirs after the others. The units keep the order given when
// systemctl does not answer, shows too few units or shows others than those asked for.
func TestApplyConfigActsInUnitOrder(t *testing.T) {
	const effects = `{
	  "reload": {"outputs": ["demo"], "reload": ["a.service", "b.service", "c.service", "d.service"]},
	  "restart": {"outputs": ["demo"], "restart": ["x.service", "y.service"]}
	}`
	const show = "systemctl show --property=Names,After a.service b.service c.service d.service x.service y.service"
	for _, tc := range []struct {
		name, out     string
		err           error
		reload, retry string
	}{
		{
			// a.service follows c.service, whose main name is real-c.service, and units outside
			// the delivery; c.service follows d.service, as d.service's Before= says; y.service
			// follows x.service.
			name:   "order",
			out:    "Names=a.service\nAfter=real-c.service sysinit.target\n\nNames=b.service\nAfter=\n\nAfter=d.service\nNames=real-c.service c.service\n\nNames=d.service\nAfter=basic.target\n\nNames=x.service\nAfter=\n\nNames=y.service\nAfter=x.service\n",
			reload: "b.service d.service c.service a.service",
			retry:  "x.service y.service",
		},
		{
			// a.service and b.service follow each other, and come last in the order given;
			// d.service follows c.service.
			name:   "cycle",
			out:    "Names=a.service\nAfter=b.service\n\nNames=b.service\nAfter=a.service\n\nNames=c.service\nAfter=\n\nNames=d.service\nAfter=c.service\n\nNames=x.service\nAfter=y.service\n\nNames=y.service\nAfter=\n",
			reload: "c.service d.service a.service b.service",
			retry:  "y.service x.service",
		},
		{
			name:   "no answer",
			err:    errors.New("exit status 1"),
			reload: "a.service b.service c.service d.service",
			retry:  "x.service y.service",
		},
		{
			// systemctl shows the units a glob matches in place of the glob.
			name:   "other units",
			out:    "Names=a@1.service\nAfter=d.service\n\nNames=b.service\nAfter=\n\nNames=c.service\nAfter=\n\nNames=d.service\nAfter=\n\nNames=x.service\nAfter=y.service\n\nNames=y.service\nAfter=\n",
			reload: "a.service b.service c.service d.service",
			retry:  "x.service y.service",
		},
		{
			name:   "too few units",
			out:    "Names=a.service\nAfter=d.service\n",
			reload: "a.service b.service c.service d.service",
			retry:  "x.service y.service",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, r := configServer(t)
			writeContract(t, s, contract.EffectsFile, effects)
			r.Rules = append(r.Rules, tooltest.Rule{Prefix: show, Out: tc.out, Err: tc.err})
			if _, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1)); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{show, "systemctl reload " + tc.reload, "systemctl try-restart " + tc.retry} {
				if !slices.Contains(r.Calls, want) {
					t.Errorf("commands = %q, want %q", r.Calls, want)
				}
			}
		})
	}
}

// TestApplyConfigRestartsFailedInUnitOrder: a failed unit of reload restarts with the units that
// start, after the reloads, in their order.
func TestApplyConfigRestartsFailedInUnitOrder(t *testing.T) {
	s, r := configServer(t)
	writeContract(t, s, contract.EffectsFile, `{
	  "a": {"outputs": ["demo"], "reload": ["vrf.service", "resolvers.service"]},
	  "b": {"outputs": ["demo"], "restart": ["late.service"], "start": true}
	}`)
	r.Rules = append(r.Rules,
		tooltest.Rule{Prefix: "systemctl show --property=ActiveState --value vrf.service", Out: "failed\n"},
		tooltest.Rule{Prefix: "systemctl show --property=Names,After resolvers.service vrf.service late.service", Out: "Names=resolvers.service\nAfter=vrf.service\n\nNames=vrf.service\nAfter=late.service\n\nNames=late.service\nAfter=\n"})
	if _, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1)); err != nil {
		t.Fatal(err)
	}
	reload := slices.Index(r.Calls, "systemctl reload resolvers.service")
	restart := slices.Index(r.Calls, "systemctl restart late.service vrf.service")
	if reload < 0 || restart < reload {
		t.Errorf("commands = %q, want the reload of resolvers.service, then the restart of late.service and vrf.service", r.Calls)
	}
}

// networkConfig is a networkd Network document, which the networkd output renders as a unit.
const networkConfig = `---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-uplink}
spec: {match: {name: enp1s0}, network: {address: [10.0.0.11/24]}}
`

// TestApplyConfigReloadsNetworkd: networkd reloads the units its output renders when the
// networkd documents change, and not for another change.
func TestApplyConfigReloadsNetworkd(t *testing.T) {
	s, r := configServer(t)
	for _, step := range []struct {
		name, config string
		reloads      bool
	}{
		{"unchanged", baseConfig, false},
		{"a Network added", baseConfig + networkConfig, true},
		{"the same Network", baseConfig + networkConfig, false},
		{"another Demo", strings.Replace(baseConfig, "name: first", "name: second", 1) + networkConfig, false},
		{"another address", baseConfig + strings.Replace(networkConfig, "10.0.0.11", "10.0.0.12", 1), true},
	} {
		r.Calls = nil
		if _, err := sendConfig(s, step.config); err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(r.Calls, "systemctl reload systemd-networkd.service"); got != step.reloads {
			t.Errorf("%s: reloaded %v, want %v: %v", step.name, got, step.reloads, r.Calls)
		}
	}
}

// TestApplyConfigReloadsTimeServers: chrony reloads its sources when the TimeSync's servers
// change, a server's host, port or NTS among them, and not for another change: whether the
// servers DHCP announces count is chalkos-chrony-dhcp's, which restarts.
func TestApplyConfigReloadsTimeServers(t *testing.T) {
	s, r := configServer(t)
	for _, step := range []struct {
		name, config string
		want         []string
	}{
		{"a TimeSync added", baseConfig + timeSyncConfig, []string{"chalkd chrony-reload-sources", "systemctl try-restart chalkos-chrony-dhcp.service"}},
		{"the same", baseConfig + timeSyncConfig, nil},
		{"DHCP's servers", baseConfig + strings.Replace(timeSyncConfig, "spec: {servers", "spec: {dhcp: true, servers", 1), []string{"systemctl try-restart chalkos-chrony-dhcp.service"}},
		{"another server", baseConfig + strings.Replace(timeSyncConfig, "ntp.lan", "ntp2.lan", 1), []string{"chalkd chrony-reload-sources", "systemctl try-restart chalkos-chrony-dhcp.service"}},
		{"another port", baseConfig + strings.Replace(timeSyncConfig, "{host: ntp.lan}", "{host: ntp2.lan, port: 4460}", 1), []string{"chalkd chrony-reload-sources", "systemctl try-restart chalkos-chrony-dhcp.service"}},
		{"NTS off", baseConfig + strings.Replace(timeSyncConfig, "{host: ntp.lan}", "{host: ntp2.lan, port: 4460, nts: false}", 1), []string{"chalkd chrony-reload-sources", "systemctl try-restart chalkos-chrony-dhcp.service"}},
		{"the same servers with another Demo", strings.Replace(baseConfig, "name: first", "name: second", 1) + strings.Replace(timeSyncConfig, "{host: ntp.lan}", "{host: ntp2.lan, port: 4460, nts: false}", 1), []string{"systemctl try-restart demo.service"}},
	} {
		r.Calls = nil
		if _, err := sendConfig(s, step.config); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range r.Calls {
			if !strings.HasPrefix(c, "systemctl show ") {
				got = append(got, c)
			}
		}
		if !slices.Equal(got, step.want) {
			t.Errorf("%s: commands %v, want %v", step.name, got, step.want)
		}
	}
}

// TestApplyConfigActsOnItselfInProcess: chalkd runs the flavor actions of the due effects itself,
// each once and in the order of their names, and neither asks systemd nor names itself as
// restarted.
func TestApplyConfigActsOnItselfInProcess(t *testing.T) {
	s, r := configServer(t)
	addKubernetes(t, s, k8s.KindWorker, true)
	writeContract(t, s, contract.EffectsFile, `{"cluster": {"when": "true", "chalkd": "kubernetes:restart"}, "share": {"when": "true", "chalkd": "kubernetes:reload"},
	  "again": {"when": "true", "chalkd": "kubernetes:reload"}}`)
	var acted []string
	s.actedOnSelf = func(name string) { acted = append(acted, name) }
	resp, err := sendConfig(s, baseConfig)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Calls) != 0 || len(resp.RestartedUnits) != 0 {
		t.Errorf("ran %v, restarted %v", r.Calls, resp.RestartedUnits)
	}
	if want := []string{"kubernetes:reload", "kubernetes:restart"}; !slices.Equal(acted, want) {
		t.Errorf("acted on itself %v, want %v", acted, want)
	}
}

// TestApplyConfigTakesEffectsAfterTheClientCancels: a client that goes away while an effect waits
// for readiness does not stop the effects; the flavor action still runs.
func TestApplyConfigTakesEffectsAfterTheClientCancels(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, r := configServer(t)
		addKubernetes(t, s, k8s.KindWorker, true)
		writeContract(t, s, contract.EffectsFile, `{"reload": {"when": "true", "chalkd": "kubernetes:reload",
		  "waitFor": {"description": "the route", "argv": ["/nix/store/demo/bin/check-route"], "timeoutSeconds": 5}}}`)
		var acted []string
		s.actedOnSelf = func(name string) { acted = append(acted, name) }
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r.Rules = append([]tooltest.Rule{{Prefix: "/nix/store/demo/bin/check-route", Err: &tool.Error{Code: 75}, Times: 1}}, r.Rules...)
		r.Before = func(line string) {
			if strings.HasPrefix(line, "/nix/store/demo/bin/check-route") {
				cancel()
			}
		}
		if _, err := s.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Config: baseConfig}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(acted, []string{"kubernetes:reload"}) {
			t.Errorf("acted on itself %v, commands %v", acted, r.Calls)
		}
	})
}

// TestDeliveryContext: the client's cancellation does not reach a delivery's context, chalkd
// stopping does, and its deadline is the earliest of the caller's, the trial's and
// effectsTimeout, so a trial's rollback keeps its own bound.
func TestDeliveryContext(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		now := time.Now()
		deadline := func(ctx context.Context) time.Duration {
			d, _ := ctx.Deadline()
			return d.Sub(now)
		}
		client, cancelClient := context.WithCancel(t.Context())
		lifetime, stop := context.WithCancel(t.Context())
		work, cancel := deliveryContext(client, lifetime, time.Time{})
		defer cancel()
		cancelClient()
		if work.Err() != nil || deadline(work) != effectsTimeout {
			t.Fatalf("after the client's cancellation: %v, deadline in %v", work.Err(), deadline(work))
		}
		stop()
		<-work.Done()
		if !errors.Is(work.Err(), context.Canceled) {
			t.Fatalf("after chalkd stopped: %v", work.Err())
		}

		rollback, cancelRollback := context.WithTimeout(t.Context(), trialRollbackTimeout)
		defer cancelRollback()
		work, cancel = deliveryContext(rollback, t.Context(), time.Time{})
		defer cancel()
		if deadline(work) != trialRollbackTimeout {
			t.Errorf("a rollback's deadline in %v, want %v", deadline(work), trialRollbackTimeout)
		}
		work, cancel = deliveryContext(t.Context(), t.Context(), now.Add(time.Minute))
		defer cancel()
		if deadline(work) != time.Minute {
			t.Errorf("a trial's deadline in %v, want a minute", deadline(work))
		}
	})
}

// TestTrialWithAHangingEffectRollsBackAtItsDeadline: an effect that waits past the trial's
// deadline is cut there, its flavor action still runs, and the trial rolls back.
func TestTrialWithAHangingEffectRollsBackAtItsDeadline(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, r := configServer(t)
		stopTrials(t, s)
		addKubernetes(t, s, k8s.KindWorker, true)
		// Only the config on trial makes the effect due, so the rollback does not wait.
		writeContract(t, s, contract.EffectsFile, `{"reload": {"when": "config[\"demo.example.org/v1alpha1\"].Demo.one.spec.name == \"second\"",
		  "chalkd": "kubernetes:reload",
		  "waitFor": {"description": "the route", "argv": ["/nix/store/demo/bin/check-route"], "timeoutSeconds": 60}}}`)
		var acted []string
		s.actedOnSelf = func(name string) { acted = append(acted, name) }
		r.Rules = append([]tooltest.Rule{{Prefix: "/nix/store/demo/bin/check-route", Err: &tool.Error{Code: 75}}}, r.Rules...)
		_, err := sendTrial(s, nextConfig, 10*time.Second)
		if err == nil || !strings.Contains(err.Error(), "effects did not finish within 10s") {
			t.Fatalf("trial = %v", err)
		}
		if !slices.Equal(acted, []string{"kubernetes:reload"}) {
			t.Errorf("acted on itself %v", acted)
		}
		testwait.Eventually(t, "the rollback", func() bool { return !trialOpenOn(t, s) })
		if v, _ := slot.Version(slotOf(t, s)); v != hashOf(t, baseConfig) {
			t.Errorf("the node runs %s, want baseConfig's", v)
		}
	})
}

// TestChalkdStopCancelsTheEffects: chalkd stopping ends a delivery's effects, whose flavor actions
// still run.
func TestChalkdStopCancelsTheEffects(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, r := configServer(t)
		lifetime, stop := context.WithCancel(t.Context())
		s.ResumeTrial(lifetime)
		addKubernetes(t, s, k8s.KindWorker, true)
		writeContract(t, s, contract.EffectsFile, `{"reload": {"when": "true", "chalkd": "kubernetes:reload",
		  "waitFor": {"description": "the route", "argv": ["/nix/store/demo/bin/check-route"], "timeoutSeconds": 60}}}`)
		var acted []string
		s.actedOnSelf = func(name string) { acted = append(acted, name) }
		r.Rules = append([]tooltest.Rule{{Prefix: "/nix/store/demo/bin/check-route", Err: &tool.Error{Code: 75}}}, r.Rules...)
		r.Before = func(line string) {
			if strings.HasPrefix(line, "/nix/store/demo/bin/check-route") {
				stop()
			}
		}
		if _, err := sendConfig(s, baseConfig); err == nil || !strings.Contains(err.Error(), "chalkd stopped before the effects finished") {
			t.Fatalf("apply = %v", err)
		}
		if !slices.Equal(acted, []string{"kubernetes:reload"}) {
			t.Errorf("acted on itself %v", acted)
		}
	})
}

// TestApplyConfigRefusesAnUnknownAction: an effect that names an action of a flavor the image does
// not carry is the image's failure, which refuses the delivery before it changes anything.
func TestApplyConfigRefusesAnUnknownAction(t *testing.T) {
	s, r := configServer(t)
	writeEffects(t, s, `{"routes": {"when": "true", "chalkd": "router:reload"}}`)
	renamed := strings.Replace(baseConfig, "name: first", "name: second", 1)
	_, err := sendConfig(s, renamed)
	if codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "effect routes: no action router:reload: this image carries no flavor") {
		t.Fatalf("err = %v, want the unknown action", err)
	}
	if v, err := slot.Version(slotOf(t, s)); err != nil || v != hashOf(t, baseConfig) {
		t.Errorf("stored version = %q, %v; want the config from before", v, err)
	}
	if len(r.Calls) != 0 {
		t.Errorf("a refused delivery ran %v", r.Calls)
	}
}

// TestApplyConfigFailingReloadNamesTheUnit: a reload that fails is named for a reload by hand, and
// the restarts still run.
func TestApplyConfigFailingReloadNamesTheUnit(t *testing.T) {
	s, r := configServer(t)
	writeEffects(t, s, `{
	  "logger": {"outputs": ["demo"], "reload": ["logger.service"]},
	  "demo": {"outputs": ["demo"], "restart": ["demo.service"]}
	}`)
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "systemctl reload logger.service", Err: errors.New("exit status 1")})
	_, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1))
	if err == nil || !strings.Contains(err.Error(), "reload logger.service: exit status 1; the delivery is applied, so reload logger.service by hand") {
		t.Fatalf("err = %v, want the reload named", err)
	}
	if !slices.Contains(r.Calls, "systemctl try-restart demo.service") {
		t.Errorf("commands = %v; a failed reload must not stop the restarts", r.Calls)
	}
}

// TestApplyConfigRestartsOnARuleThatFails: a rule that cannot be evaluated counts as true, so the
// unit restarts once more than it needed to rather than run on config it has not read. The
// response says why as a warning, without the values the rule read.
func TestApplyConfigRestartsOnARuleThatFails(t *testing.T) {
	s, r := configServer(t)
	writeContract(t, s, contract.EffectsFile, `{"demo": {"when": "config[\"demo.example.org/v1alpha1\"].Demo.one.spec.token.missing == \"s3cret\"", "restart": ["demo.service"]}}`)
	resp, err := sendConfig(s, baseConfig)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"the rule of effect demo: a rule cannot be evaluated: no such key; taking the effect all the same"}
	if !slices.Equal(resp.Warnings, want) {
		t.Errorf("warnings = %q, want %q", resp.Warnings, want)
	}
	if !slices.Contains(r.Calls, "systemctl try-restart demo.service") {
		t.Errorf("commands = %v", r.Calls)
	}
}

// TestApplyConfigComparesFactsBeforeAndAfter: a rule reads a fact as it was before the delivery
// changed anything, as oldFacts, and as it is once the delivery is applied, as facts: here the
// host name of the node.json the delivery writes, which the test server has none of at first, as
// after a boot whose config loader failed.
func TestApplyConfigComparesFactsBeforeAndAfter(t *testing.T) {
	s, r := configServer(t)
	if err := os.Remove(filepath.Join(s.Loader.RunDir, "node.json")); err != nil {
		t.Fatal(err)
	}
	writeContract(t, s, contract.FactsFile, `{"node": {"file": "`+filepath.Join(s.Loader.RunDir, "node.json")+`", "fields": ["hostname"]}}`)
	writeContract(t, s, contract.EffectsFile, `{"namer": {"when": "facts.node != oldFacts.node", "restart": ["namer.service"]}}`)
	for _, step := range []struct {
		name, config string
		restarts     bool
	}{
		{"the first node.json", baseConfig, true},
		{"the same", baseConfig, false},
		{"another host name", baseConfig + hostConfig("default", "h2"), true},
	} {
		r.Calls = nil
		if _, err := sendConfig(s, step.config); err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(r.Calls, "systemctl try-restart namer.service"); got != step.restarts {
			t.Errorf("%s: restarted %v, want %v: %v", step.name, got, step.restarts, r.Calls)
		}
	}
}

// TestApplyConfigFailureToStoreRestartsNothing: no unit restarts before the slot holds the new
// config, so one that cannot be written restarts nothing, and since the slot still holds the old
// config, a retry restarts what the change asks for rather than finding nothing changed.
func TestApplyConfigFailureToStoreRestartsNothing(t *testing.T) {
	s, r := clusterServer(t, k8s.KindWorker)
	slots := filepath.Dir(slotOf(t, s))
	// The directory of slots takes no new slot directory.
	if err := os.Chmod(slots, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(slots, 0o755) })
	if _, err := sendConfig(s, workerConfig); err == nil || !strings.Contains(err.Error(), "store the config") {
		t.Fatalf("err = %v, want the slot's failure", err)
	}
	restart := "systemctl restart chalkos-kubernetes.service kubelet.service"
	if slices.Contains(r.Calls, restart) {
		t.Errorf("commands = %v, want nothing restarted", r.Calls)
	}
	if err := os.Chmod(slots, 0o755); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	if _, err := sendConfig(s, workerConfig); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, restart) {
		t.Errorf("the retry ran %v, want Kubernetes restarted", r.Calls)
	}
}

func TestStatusReportsConfigVersion(t *testing.T) {
	s, _ := configServer(t)
	if got := status(t, s).ConfigVersion; got != hashOf(t, baseConfig) {
		t.Errorf("config version = %q, want the hash of the delivered documents", got)
	}
}

// TestResetVolumeTakesConfig resets a volume as the delivered config defines it.
func TestResetVolumeTakesConfig(t *testing.T) {
	s, _ := configServer(t)
	reset := func(text string) error {
		_, err := s.ResetVolume(context.Background(), &nodev1.ResetVolumeRequest{Volume: "data", Config: text, FallbackSecret: "x"})
		return err
	}
	if err := reset(baseConfig); codeOf(err) != connect.CodeNotFound || !strings.Contains(err.Error(), "the node has no volume data") {
		t.Errorf("a volume the node lacks: %v", err)
	}
	if err := reset("kind: Nope\n"); codeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("invalid config: %v", err)
	}
}

// extraConfig is baseConfig with the volume extra on a disk of its own, in the format given.
func extraConfig(format string) string {
	return baseConfig + `---
apiVersion: storage.chalkos.dev/v1alpha1
kind: Volume
metadata: {name: extra}
spec: {disk: {serial: chalk-extra}, format: ` + format + `, mountPoint: /srv/extra}
`
}

// TestResetVolumeThroughConfig resets a volume through the RPC, as the delivered config
// defines it.
func TestResetVolumeThroughConfig(t *testing.T) {
	s, r := configServer(t)
	schemas := s.Loader.Contract.Schemas
	c, err := configure("n1", extraConfig("ext4"), schemas, config.Target{Platform: "metal"})
	if err != nil {
		t.Fatal(err)
	}
	var id identity.Identity
	if err := json.Unmarshal(c.Identity, &id); err != nil {
		t.Fatal(err)
	}
	section, err := json.Marshal(id.Storage)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.Paths.StateDir, "storage")
	write(t, filepath.Join(dir, "storage.json"), string(section))
	writePins(t, s, systemPin(map[string]string{"var": varUUID}), extraPin(map[string]string{"extra": extraUUID}))
	writeIdentity(t, s, string(c.Identity))
	partitionLink(t, s, "vdb", "vdb1", "253:17", "1")
	r.Rules = []tooltest.Rule{
		{Prefix: "blkid -p -o export /dev/vdb", Err: &tool.Error{Command: "blkid", Code: 2}},
		{Prefix: "systemd-repart --dry-run=no --json=short --definitions=" + filepath.Join(dir, "disks", "extra"), Out: `[{"file":"` + filepath.Join(dir, "disks", "extra", "10-extra.conf") + `","uuid":"` + newUUID + `"}]`},
		{Prefix: "systemd-repart --dry-run=no --json=short --definitions=" + filepath.Join(dir, "disks", "system"), Out: `[{"file":"` + filepath.Join(dir, "disks", "system", "50-var.conf") + `","uuid":"` + varUUID + `"}]`},
		{Prefix: "blkid -p -o value -s TYPE", Out: "crypto_LUKS\n"},
		{Prefix: "cryptsetup luksDump --dump-json-metadata", Out: luksDump},
	}

	if _, err := s.ResetVolume(context.Background(), &nodev1.ResetVolumeRequest{Volume: "extra", Config: extraConfig("xfs"), FallbackSecret: secret}); err != nil {
		t.Fatal(err)
	}
	if !contains(r.Calls, "wipefs --all /dev/vdb1") || !contains(r.Calls, "systemctl start systemd-cryptsetup@extra.service srv-extra.mount") {
		t.Errorf("the volume was not wiped and created again: %v", r.Calls)
	}
	recorded, err := storage.ReadSection(filepath.Join(dir, "storage.json"))
	if err != nil || recorded.Volumes["extra"].Format != "xfs" {
		t.Errorf("recorded volume extra = %+v, %v; want it in the config's xfs", recorded.Volumes["extra"], err)
	}
}

// TestGetConfig returns the running slot's documents as delivered, with the Secrets' values
// replaced by their hashes, and its version; staged, the staged slot's, which a node without a
// staged image does not have.
func TestGetConfig(t *testing.T) {
	s, _ := configServer(t)
	resp, err := s.GetConfig(context.Background(), &nodev1.GetConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	docs, err := config.ParseRedacted(strings.NewReader(resp.Documents))
	if err != nil {
		t.Fatal(err)
	}
	want, err := config.Parse(strings.NewReader(baseConfig))
	if err != nil {
		t.Fatal(err)
	}
	got, redacted := docs.Documents(), config.Redact(want).Documents()
	config.SortDocuments(got)
	config.SortDocuments(redacted)
	if resp.Version != hashOf(t, baseConfig) || !reflect.DeepEqual(got, redacted) {
		t.Errorf("config %q of version %s, want baseConfig as delivered", resp.Documents, resp.Version)
	}
	if strings.Contains(resp.Documents, "s3cret") || strings.Contains(resp.Documents, `"replicas"`) {
		t.Errorf("config = %s, want the secret hidden and no defaults", resp.Documents)
	}
	if _, err := s.GetConfig(context.Background(), &nodev1.GetConfigRequest{Staged: true}); codeOf(err) != connect.CodeNotFound {
		t.Errorf("staged: %v, want not found", err)
	}
}

// TestApplyConfigRetriesAFailedReload: a reload that failed is taken again when the delivery is,
// although the slot holds the delivered config already. The baseline the retry compares with is
// readable by root alone and holds the Secrets' values as their hashes; the delivery that is
// applied whole removes it.
func TestApplyConfigRetriesAFailedReload(t *testing.T) {
	s, r := configServer(t)
	next := baseConfig + networkConfig
	r.Rules = []tooltest.Rule{{Prefix: "systemctl reload systemd-networkd.service", Err: errors.New("exit status 1")}}
	if _, err := sendConfig(s, next); err == nil || !strings.Contains(err.Error(), "reload systemd-networkd.service by hand") {
		t.Fatalf("err = %v, want the reload named", err)
	}
	info, err := os.Stat(s.Paths.EffectsBaseline)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("baseline: %v, %v; want it readable by root alone", info, err)
	}
	if b := readFile(t, s.Paths.EffectsBaseline); strings.Contains(b, "s3cret") || !strings.Contains(b, `"name":"first"`) {
		t.Errorf("baseline = %s, want the config before the delivery with its Secret hashed", b)
	}
	r.Rules, r.Calls = nil, nil
	if _, err := sendConfig(s, next); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl reload systemd-networkd.service") {
		t.Errorf("the retry ran %v, want networkd reloaded", r.Calls)
	}
	if _, err := os.Stat(s.Paths.EffectsBaseline); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("baseline after a delivery applied whole: %v", err)
	}
	r.Calls = nil
	if _, err := sendConfig(s, next); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(r.Calls, "systemctl reload systemd-networkd.service") {
		t.Errorf("the same config again ran %v", r.Calls)
	}
}

// TestApplyConfigReplacesATornBaseline: a baseline that cannot be decoded, as one a crash cut
// short, goes to the journal, and the delivery compares with the running slot instead and
// records that as the baseline.
func TestApplyConfigReplacesATornBaseline(t *testing.T) {
	s, r := configServer(t)
	var logged strings.Builder
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	write(t, s.Paths.EffectsBaseline, `{"documents": [`)
	renamed := strings.Replace(baseConfig, "name: first", "name: second", 1)
	r.Rules = []tooltest.Rule{{Prefix: "systemctl try-restart demo.service", Err: errors.New("exit status 1")}}
	if _, err := sendConfig(s, renamed); err == nil || !strings.Contains(err.Error(), "restart demo.service by hand") {
		t.Fatalf("err = %v, want demo restarted for the change from the running slot", err)
	}
	if !strings.Contains(logged.String(), "the baseline of the effects: ") || !strings.Contains(logged.String(), "comparing with the running slot") {
		t.Errorf("log = %q, want the torn baseline named", logged.String())
	}
	if _, found, err := readBaseline(s.Paths.EffectsBaseline); err != nil || !found || !strings.Contains(readFile(t, s.Paths.EffectsBaseline), `"name":"first"`) {
		t.Errorf("baseline = %s, %v; want the running slot's config", readFile(t, s.Paths.EffectsBaseline), err)
	}
}

// TestApplyConfigRefusesWithoutABaseline: a delivery whose baseline cannot be written is refused
// before it changes anything, since a failure part way would leave a retry nothing to compare
// with.
func TestApplyConfigRefusesWithoutABaseline(t *testing.T) {
	s, r := configServer(t)
	dir := filepath.Dir(s.Paths.EffectsBaseline)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	renamed := strings.Replace(baseConfig, "name: first", "name: second", 1)
	_, err := sendConfig(s, renamed)
	if codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "record the config, facts, outputs and kinds the effects compare with") {
		t.Fatalf("err = %v, want the baseline's failure", err)
	}
	if v, err := slot.Version(slotOf(t, s)); err != nil || v != hashOf(t, baseConfig) {
		t.Errorf("stored version = %q, %v; want the config from before", v, err)
	}
	if len(r.Calls) != 0 {
		t.Errorf("a refused delivery ran %v", r.Calls)
	}
}

// TestApplyConfigComparesWithTheConfigBeforeAFailure: a delivery after one that failed part way
// compares with the config from before that one, not with what it applied: the Demo the failed
// delivery renamed is renamed still, so demo restarts.
func TestApplyConfigComparesWithTheConfigBeforeAFailure(t *testing.T) {
	s, r := configServer(t)
	renamed := strings.Replace(baseConfig, "name: first", "name: second", 1)
	r.Rules = []tooltest.Rule{{Prefix: "systemctl try-restart demo.service", Err: errors.New("exit status 1")}}
	if _, err := sendConfig(s, renamed); err == nil {
		t.Fatal("the failed restart went unreported")
	}
	r.Rules, r.Calls = nil, nil
	resp, err := sendConfig(s, renamed+timeSyncConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"chalkos-chrony-dhcp.service", "demo.service"}) {
		t.Errorf("restarted %v, want demo with the TimeSync's unit", resp.RestartedUnits)
	}
}

// TestApplyConfigReloadsNetworkdForUnitsThatDiffer: networkd reloads when the units it reads
// differ from those the delivery renders, as after a boot whose render of the output failed,
// although the networkd documents are the same.
func TestApplyConfigReloadsNetworkdForUnitsThatDiffer(t *testing.T) {
	s, r := configServer(t)
	next := baseConfig + networkConfig
	if _, err := sendConfig(s, next); err != nil {
		t.Fatal(err)
	}
	dir := networkdOutput(t, s).Dir
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	if _, err := sendConfig(s, next); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl reload systemd-networkd.service") {
		t.Errorf("ran %v, want networkd reloaded for the units rendered again", r.Calls)
	}
	if _, err := os.Stat(filepath.Join(dir, "units.json")); err != nil {
		t.Errorf("the units are not rendered again: %v", err)
	}
}

// demoOutput is an output of the Demo kind whose renderer and check run the shell commands given,
// owned by the test's user.
func demoOutput(t *testing.T, s *Server, render, check string) outputs.Definition {
	t.Helper()
	d := outputs.Definition{
		Inputs: []string{"Demo"},
		Render: []string{shellScript(t, render)},
		Dir:    filepath.Join(s.Loader.Render.Root, "demo"),
		User:   strconv.Itoa(os.Getuid()),
		Group:  strconv.Itoa(os.Getgid()),
		Mode:   "0644",
	}
	if check != "" {
		d.Check = []string{shellScript(t, check)}
	}
	return d
}

// networkdOutput stands in for the image's networkd output, whose renderer chalkos-render's tests
// cover: its files change exactly when the Network, NetDev and Link documents do.
func networkdOutput(t *testing.T, s *Server) outputs.Definition {
	t.Helper()
	d := demoOutput(t, s, `cat > "$OUT/units.json"`, "")
	d.Inputs = []string{"Link", "NetDev", "Network"}
	d.Dir = filepath.Join(filepath.Dir(filepath.Dir(s.Loader.Render.Root)), "systemd", "network")
	return d
}

// chronyOutput stands in for the image's chrony output, whose template the image's examples
// cover: its file changes exactly when the TimeSync's servers do, and not for spec.dhcp alone.
func chronyOutput(t *testing.T, s *Server) outputs.Definition {
	t.Helper()
	d := demoOutput(t, s, `grep -o '"servers":\[[^]]*\]' > "$OUT/servers.sources" || true`, "")
	d.Inputs = []string{"TimeSync"}
	d.Dir = filepath.Join(s.Loader.Render.Root, "chrony")
	return d
}

// shellScript writes an executable script of the shell commands given and returns its path.
func shellScript(t *testing.T, commands string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -e\n"+commands+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeOutputs declares the image's outputs at the test server's path.
func writeOutputs(t *testing.T, s *Server, defs map[string]outputs.Definition) {
	t.Helper()
	data, err := json.Marshal(defs)
	if err != nil {
		t.Fatal(err)
	}
	writeContract(t, s, contract.OutputsFile, string(data))
}

// TestApplyConfigRestartsOnChangedOutputs restarts the units of the effects whose outputs
// changed: their files, or a Secret their documents reference, as a rotated password changes no
// file. The built-in effects restart a unit by their rules.
func TestApplyConfigRestartsOnChangedOutputs(t *testing.T) {
	for name, c := range map[string]struct {
		next string
		want []string
	}{
		"unchanged":                  {baseConfig, nil},
		"a Secret a Demo references": {strings.Replace(baseConfig, "token: s3cret", "token: n3w", 1), []string{"demo.service"}},
		"a Demo":                     {strings.Replace(baseConfig, "name: first", "name: second", 1), []string{"demo.service"}},
		"a TimeSync added":           {baseConfig + timeSyncConfig, []string{"chalkos-chrony-dhcp.service"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := configServer(t)
			resp, err := sendConfig(s, c.next)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(resp.RestartedUnits, c.want) {
				t.Errorf("restarted %v, want %v", resp.RestartedUnits, c.want)
			}
		})
	}
}

// TestApplyConfigRefusesAnOutputThatFails: a renderer or a check that fails refuses the delivery
// before it changes anything, names the output and the exit status, and leaves what the program
// wrote to standard error, which can echo the documents, to the journal; the status records it.
func TestApplyConfigRefusesAnOutputThatFails(t *testing.T) {
	for name, tc := range map[string]struct {
		render, check, want string
	}{
		"a renderer": {`echo "rendering second" >&2; grep -q first`, "", "output demo: its renderer failed (exit 1); see the node's journal"},
		"a check":    {`cat > "$OUT/demo.json"`, `echo "rejected second" >&2; grep -q first "$OUT/demo.json"`, "output demo: its check refused the rendered files (exit 1); see the node's journal"},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := configServer(t)
			writeOutputs(t, s, map[string]outputs.Definition{"demo": demoOutput(t, s, tc.render, tc.check)})
			var logged bytes.Buffer
			log.SetOutput(&logged)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			before := readFile(t, filepath.Join(s.Loader.Render.Root, "demo", "demo.json"))
			_, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1))
			if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "second") {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if !strings.Contains(logged.String(), "second") {
				t.Errorf("the journal lacks the program's stderr: %s", logged.String())
			}
			if v, _ := slot.Version(slotOf(t, s)); v != hashOf(t, baseConfig) || len(r.Calls) != 0 {
				t.Errorf("stored %s, ran %v", v, r.Calls)
			}
			if got := readFile(t, filepath.Join(s.Loader.Render.Root, "demo", "demo.json")); got != before {
				t.Errorf("the output the node serves changed to %s", got)
			}
			if _, err := os.Stat(s.Paths.EffectsBaseline); !os.IsNotExist(err) {
				t.Errorf("a refused delivery left its baseline: %v", err)
			}
			st, err := outputs.ReadStatus(s.Loader.Render.Root)
			if err != nil || st["demo"].Error != strings.TrimPrefix(tc.want, "output demo: ") || st["demo"].Hash == "" {
				t.Errorf("status = %+v, %v", st, err)
			}
		})
	}
}

// TestApplyConfigRefusesAsTheChecker: a set the translation refuses and an output whose renderer
// fails refuse a delivery as chalkd reads check.Run's refusal of the same config on the same image
// from the image's checker.
func TestApplyConfigRefusesAsTheChecker(t *testing.T) {
	for name, tc := range map[string]struct {
		next   string
		stage  check.Stage
		reason reason.Reason
	}{
		"an invalid set": {baseConfig + "---\napiVersion: demo.example.org/v1alpha1\nkind: Demo\nmetadata: {name: one}\nspec: {name: twice}\n", check.StageConfig, reason.ConfigRefused},
		"a renderer":     {strings.Replace(baseConfig, "name: first", "name: second", 1), check.StageOutputs, reason.Reason{}},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := configServer(t)
			writeOutputs(t, s, map[string]outputs.Definition{"demo": demoOutput(t, s, `exit 3`, "")})
			c := s.Loader.Contract
			img := check.Image{Schemas: c.Schemas, Target: config.Target{Platform: "metal"}, ChangeRules: mustRules(t, c), Outputs: c.Outputs, Renderer: s.Loader.Render}
			docs, err := config.Parse(strings.NewReader(tc.next))
			if err != nil {
				t.Fatal(err)
			}
			_, checked := check.Run(context.Background(), img, check.Input{Node: "n1", Delivered: config.Redact(docs), Facts: func(_, _ config.Redacted) rules.Facts { return nil }})
			r, ok := errors.AsType[*check.Refusal](checked)
			if !ok || r.Stage != tc.stage {
				t.Fatalf("check.Run: %v", checked)
			}
			_, delivered := sendConfig(s, tc.next)
			ce, ok := rpcErr(delivered)
			if !ok {
				t.Fatalf("the delivery: %v", delivered)
			}
			// The checker's refusal reads as the running image's refusal of the same config, with
			// its reason, which a renderer that fails does not have.
			rr, _ := r.ReasonDetail()
			want := s.imageRefusal(&checkv1.Refusal{Stage: string(r.Stage), Message: r.Message, Reason: rr.Name, Domain: rr.Domain}, "", nil)
			if ce.Message() != want.Error() || ce.Code() != codeOf(want) || reasonOf(delivered) != tc.reason || reasonOf(want) != tc.reason {
				t.Errorf("the delivery is refused with %v, the checker's refusal reads %v", ce, want)
			}
		})
	}
}

// TestApplyConfigWithoutConfigKeepsAFailingOutput: a delivery without config, such as the node's
// trust, renders the documents the node keeps, which it does not change, so an output that fails
// is recorded in the status and the journal and does not refuse the delivery.
func TestApplyConfigWithoutConfigKeepsAFailingOutput(t *testing.T) {
	s, _ := configServer(t)
	writeOutputs(t, s, map[string]outputs.Definition{"demo": demoOutput(t, s, `echo "rendering first" >&2; exit 4`, "")})
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	before := readFile(t, filepath.Join(s.Loader.Render.Root, "demo", "demo.json"))
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Trust: withOSCAs(s, s.Certificate.OSCA())}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "output demo: its renderer failed (exit 4)") {
		t.Errorf("the journal lacks the failure: %s", logged.String())
	}
	if got := readFile(t, filepath.Join(s.Loader.Render.Root, "demo", "demo.json")); got != before {
		t.Errorf("the output the node serves changed to %s", got)
	}
	st, err := outputs.ReadStatus(s.Loader.Render.Root)
	if err != nil || st["demo"].Error != "its renderer failed (exit 4); see the node's journal" || st["demo"].Hash == "" {
		t.Errorf("status = %+v, %v", st, err)
	}
}

// TestApplyConfigSwapsOutputsAfterTheSlot: the outputs follow the stored slot, so a delivery that
// fails before its slot is written leaves the files the node serves, and a retry, which compares
// with the baseline, renders, swaps and restarts all the same.
func TestApplyConfigSwapsOutputsAfterTheSlot(t *testing.T) {
	s, r := configServer(t)
	next := strings.Replace(baseConfig, "name: first", "name: second", 1)
	slots := filepath.Dir(slotOf(t, s))
	if err := os.Chmod(slots, 0o500); err != nil {
		t.Fatal(err)
	}
	if _, err := sendConfig(s, next); err == nil || !strings.Contains(err.Error(), "store the config") {
		t.Fatalf("err = %v, want the slot to fail", err)
	}
	if got := readFile(t, filepath.Join(s.Loader.Render.Root, "demo", "demo.json")); strings.Contains(got, "second") {
		t.Errorf("swapped the output before the slot: %s", got)
	}
	if err := os.Chmod(slots, 0o755); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	resp, err := sendConfig(s, next)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"demo.service"}) {
		t.Errorf("restarted %v", resp.RestartedUnits)
	}
	if got := readFile(t, filepath.Join(s.Loader.Render.Root, "demo", "demo.json")); !strings.Contains(got, "second") {
		t.Errorf("the output = %s", got)
	}
}

// TestApplyConfigStartsFailedUnits: a unit that failed, such as one that found no document of its
// kind at boot, is started again with the new config, which try-restart would not do. One that
// is active or inactive is try-restarted, so a stopped unit stays stopped.
func TestApplyConfigStartsFailedUnits(t *testing.T) {
	for state, want := range map[string][]string{
		"failed":   {"systemctl reset-failed demo.service", "systemctl restart demo.service"},
		"active":   {"systemctl try-restart demo.service"},
		"inactive": {"systemctl try-restart demo.service"},
	} {
		t.Run(state, func(t *testing.T) {
			s, r := configServer(t)
			r.Rules = append(r.Rules, tooltest.Rule{Prefix: "systemctl show --property=ActiveState --value demo.service", Out: state + "\n"})
			if _, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1)); err != nil {
				t.Fatal(err)
			}
			var restarts []string
			for _, c := range r.Calls {
				if strings.HasPrefix(c, "systemctl ") && !strings.HasPrefix(c, "systemctl show ") {
					restarts = append(restarts, c)
				}
			}
			if !slices.Equal(restarts, want) {
				t.Errorf("commands = %v, want %v", restarts, want)
			}
		})
	}
}

// TestApplyConfigStartsFailedUnitsItReloads: a unit to reload that failed, such as a firewall
// whose ruleset nft refused at boot, is started again with the new config after reset-failed, as
// a failed unit to restart is, since systemctl does not reload a failed unit. One that is inactive
// is left alone.
func TestApplyConfigStartsFailedUnitsItReloads(t *testing.T) {
	for state, want := range map[string][]string{
		"failed":   {"systemctl reset-failed demo.service", "systemctl restart demo.service"},
		"active":   {"systemctl reload demo.service"},
		"inactive": nil,
	} {
		t.Run(state, func(t *testing.T) {
			s, r := configServer(t)
			writeContract(t, s, contract.EffectsFile, `{"demo": {"outputs": ["demo"], "reload": ["demo.service"]}}`)
			r.Rules = append(r.Rules, tooltest.Rule{Prefix: "systemctl show --property=ActiveState --value demo.service", Out: state + "\n"})
			resp, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1))
			if err != nil {
				t.Fatal(err)
			}
			var acts []string
			for _, c := range r.Calls {
				if strings.HasPrefix(c, "systemctl ") && !strings.HasPrefix(c, "systemctl show ") {
					acts = append(acts, c)
				}
			}
			if !slices.Equal(acts, want) {
				t.Errorf("commands = %v, want %v", acts, want)
			}
			if restarted := state == "failed"; restarted != slices.Equal(resp.RestartedUnits, []string{"demo.service"}) {
				t.Errorf("restarted %v", resp.RestartedUnits)
			}
		})
	}
}

// TestApplyConfigRefusesEffectsThatDoNotCompile: the running image's effects are its own, so one
// whose rule does not compile fails the delivery before it changes anything.
func TestApplyConfigRefusesEffectsThatDoNotCompile(t *testing.T) {
	s, r := configServer(t)
	writeContract(t, s, contract.EffectsFile, `{"demo": {"when": "config ==", "restart": ["demo.service"]}}`)
	_, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1))
	if codeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), `the running image's effects: effect demo: rule "config =="`) {
		t.Fatalf("err = %v", err)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != hashOf(t, baseConfig) || len(r.Calls) != 0 {
		t.Errorf("stored %s, ran %v", v, r.Calls)
	}
}

// TestStatusReportsOutputs names each output with the hash of the files the node serves and why
// its last render failed, until one passes.
func TestStatusReportsOutputs(t *testing.T) {
	s, _ := configServer(t)
	writeOutputs(t, s, map[string]outputs.Definition{"demo": demoOutput(t, s, `cat > "$OUT/demo.json"`, "")})
	first := status(t, s).Outputs
	if len(first) != 1 || first[0].Name != "demo" || len(first[0].Hash) != 64 || first[0].Error != "" {
		t.Fatalf("outputs = %v", first)
	}
	writeOutputs(t, s, map[string]outputs.Definition{"demo": demoOutput(t, s, `cat > "$OUT/demo.json"`, `grep -q first "$OUT/demo.json"`)})
	if _, err := sendConfig(s, strings.Replace(baseConfig, "name: first", "name: second", 1)); err == nil {
		t.Fatal("the check passed")
	}
	got := status(t, s).Outputs
	if len(got) != 1 || got[0].Hash != first[0].Hash || got[0].Error != "its check refused the rendered files (exit 1); see the node's journal" {
		t.Errorf("outputs after a refused delivery = %v", got)
	}
	if _, err := sendConfig(s, strings.Replace(baseConfig, "token: s3cret", "token: n3w", 1)); err != nil {
		t.Fatal(err)
	}
	if got := status(t, s).Outputs; len(got) != 1 || got[0].Hash != first[0].Hash || got[0].Error != "" {
		t.Errorf("outputs after a delivery = %v", got)
	}
}

// TestStatusToleratesACorruptOutputStatus: a status file that cannot be read reports every
// output as not rendered yet, as the next render replaces the file.
func TestStatusToleratesACorruptOutputStatus(t *testing.T) {
	s, _ := configServer(t)
	writeOutputs(t, s, map[string]outputs.Definition{"demo": demoOutput(t, s, `cat > "$OUT/demo.json"`, "")})
	write(t, filepath.Join(s.Loader.Render.Root, ".status.json"), "{")
	if got := status(t, s).Outputs; len(got) != 1 || got[0].Name != "demo" || got[0].Hash != "" || got[0].Error != "" {
		t.Errorf("outputs = %v", got)
	}
}

// TestApplyConfigKeepsThePreviousConfig keeps the config a delivery replaces as the running
// image's previous one, which Status names and GetConfig serves, and keeps it when the same config
// comes again.
func TestApplyConfigKeepsThePreviousConfig(t *testing.T) {
	s, _ := configServer(t)
	status := func() *nodev1.StatusResponse {
		t.Helper()
		resp, err := s.Status(context.Background(), &nodev1.StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if v := status().PreviousConfigVersion; v != "" {
		t.Errorf("previous version before any delivery = %q", v)
	}
	if _, err := s.GetConfig(context.Background(), &nodev1.GetConfigRequest{Previous: true}); codeOf(err) != connect.CodeNotFound {
		t.Errorf("previous config before any delivery: %v, want not found", err)
	}
	next := strings.Replace(baseConfig, "name: first", "name: second", 1)
	for range 2 {
		if _, err := sendConfig(s, next); err != nil {
			t.Fatal(err)
		}
		if st := status(); st.ConfigVersion != hashOf(t, next) || st.PreviousConfigVersion != hashOf(t, baseConfig) {
			t.Errorf("status names config %s and previous %s, want next and baseConfig", st.ConfigVersion, st.PreviousConfigVersion)
		}
	}
	resp, err := s.GetConfig(context.Background(), &nodev1.GetConfigRequest{Previous: true})
	if err != nil || resp.Version != hashOf(t, baseConfig) || !strings.Contains(resp.Documents, `"name":"first"`) || strings.Contains(resp.Documents, "s3cret") {
		t.Errorf("previous config = %+v, %v; want baseConfig with its secret hidden", resp, err)
	}
	if _, err := s.GetConfig(context.Background(), &nodev1.GetConfigRequest{Previous: true, Staged: true}); codeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("staged and previous: %v, want invalid argument", err)
	}
}
