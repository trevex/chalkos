package chalkctl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/config/slot"
	imagecontract "github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/schema/schematest"
	"github.com/trevex/chalkos/pkg/sdk/sdktest"
	"github.com/trevex/chalkos/pkg/storage"
)

func TestApplyConfigAndStatus(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{"hostname": "old"}`))
	addr := ta.startNode(t, s)

	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "config none (not the fleet documents'; chalkctl config apply n1 delivers it)") || !strings.Contains(ta.stdout.String(), "var") {
		t.Errorf("status before = %q", ta.stdout)
	}

	ta.stdout.Reset()
	r.calls = nil
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	// The config's Network is new: the units that read the node's static addresses restart, and so
	// does containerd, for the Cluster's pod sandbox image is new too.
	if !slices.Contains(r.calls, "systemctl restart chalkos-kubernetes.service kubelet.service") || !slices.Contains(r.calls, "systemctl try-restart chalkos-containerd-config.service containerd.service") {
		t.Errorf("node ran %v", r.calls)
	}
	want := ta.configVersion(t)
	if v, err := slot.Version(slotOf(t, s)); err != nil || v != want {
		t.Errorf("config version on the node = %q, %v; want %s", v, err, want)
	}
	if !strings.Contains(ta.stdout.String(), "n1 runs config "+want) {
		t.Errorf("stdout = %q", ta.stdout)
	}

	ta.stdout.Reset()
	r.calls = []string{}
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "platform metal (the fleet documents')") || !strings.Contains(ta.stdout.String(), "config "+want+" (the fleet documents')") {
		t.Errorf("status after = %q", ta.stdout)
	}
}

// config apply prints why the rule of an effect could not be evaluated as a warning, without the
// values it read; the node took the rule's effect all the same.
func TestApplyConfigWarnsOfRulesThatFail(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{}`))
	var effects map[string]any
	raw, err := os.ReadFile(filepath.Join(sdktest.ContractDir(t, s), imagecontract.EffectsFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &effects); err != nil {
		t.Fatal(err)
	}
	effects["report"] = map[string]any{"when": `config["chalkos.dev/v1alpha1"].Cluster.missing.spec.endpoint == ""`, "restart": []string{"report.service"}}
	data, _ := json.Marshal(effects)
	sdktest.WriteContract(t, s, imagecontract.EffectsFile, string(data))
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	want := "chalkctl: warning: n1: the rule of effect report: a rule cannot be evaluated: no such key; taking the effect all the same\n"
	if ta.stderr.String() != want {
		t.Errorf("stderr = %q, want %q", ta.stderr, want)
	}
	if !slices.Contains(r.calls, "systemctl try-restart chalkos-containerd-config.service containerd.service report.service") {
		t.Errorf("node ran %v, want report restarted", r.calls)
	}
}

func TestApplyConfigNamesTheRemedy(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	// The node recorded VAR as xfs, so the fleet documents' ext4 is a destructive change, which
	// only a reinstall carries out, since a reset cannot recreate VAR while the node runs.
	recordVarFormat(t, ta, s, "xfs")
	addr := ta.startNode(t, s)

	err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr))
	if err == nil || !strings.Contains(err.Error(), "only a reinstall of n1 carries it out") {
		t.Fatalf("err = %v, want a reinstall of n1", err)
	}
}

// config apply refuses a config that disagrees with another node of the fleet documents on a field
// every node of a cluster holds alike, before the node gets anything: by the node's image, and
// with --staged by the fleet documents' image for it.
func TestApplyConfigRefusesNodesThatDisagreeOnAFixedField(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{}`))
	sdktest.WriteContract(t, s, filepath.Join(imagecontract.SchemasDir, "demo.example.org_v1alpha1_Demo.json"), demoSchema(t, "mode"))
	writeNodes(t, ta.dir, []testNode{{"n1", "", "test-metal"}, {"n2", "", "test-metal"}}, nil)
	image := filepath.Join(ta.dir, "images", "test-metal")
	writeImageDir(t, image, "test-metal", "metal", testRootHash, false)
	writeDemoSchema(t, image, "mode")
	writeDemoNode(t, ta.dir, "n1", 0, "{name: one, mode: safe}")
	writeDemoNode(t, ta.dir, "n2", 1, "{name: two}")
	addr := ta.startNode(t, s)
	for _, flags := range [][]string{{"--dry-run"}, {"--dry-run", "--staged"}} {
		args := ta.args(append([]string{"config", "apply", "n1"}, flags...), addr)
		writeDemoNode(t, ta.dir, "n1", 0, "{name: one, mode: safe}")
		if err := ta.run(context.Background(), args); err != nil {
			t.Fatalf("config apply %v of nodes that agree: %v", flags, err)
		}
		writeDemoNode(t, ta.dir, "n1", 0, "{name: one, mode: fast}")
		r.calls = nil
		err := ta.run(context.Background(), args)
		want := `the nodes n1 and n2 disagree on fields every node of the cluster holds alike: Demo d: spec.mode is "fast" on n1 and "safe" on n2; give every node of the cluster the same value`
		if err == nil || !strings.Contains(err.Error(), want) || !refusesConfig(err) {
			t.Errorf("config apply %v = %v, want the refusal %q", flags, err, want)
		}
		for _, c := range r.calls {
			if strings.HasPrefix(c, "systemctl restart") {
				t.Errorf("node ran %s", c)
			}
		}
	}
}
func TestApplyConfigAsksForPasswordOnlyForNewEncryptedVolumes(t *testing.T) {
	ta := newTestApp(t)
	ta.writeNode(t, passwordSystemDisk, n1Network)
	s, r := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)

	// Nothing to enroll: the password is not asked for.
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if len(ta.prompts) != 0 {
		t.Errorf("asked %q for an identity that enrolls nothing", ta.prompts)
	}

	// The new encrypted volume gets the password: it is asked twice, and a typo stops the
	// command before the identity is sent.
	withPassword(t, ta, storage.EncryptionTPM2)
	r.calls = nil
	ta.answers = []string{"right", "wrong"}
	err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr))
	if err == nil || !strings.Contains(err.Error(), "differ") {
		t.Fatalf("err = %v, want the typo noticed", err)
	}
	if len(ta.prompts) != 2 || len(r.changes()) != 0 {
		t.Errorf("prompts = %q, node ran %v", ta.prompts, r.changes())
	}
}

func TestStorageResetAsksForPasswordOnlyForEncryptedVolume(t *testing.T) {
	for _, c := range []struct {
		encryption string
		prompts    int
		// want is why the reset fails: the node has no partition of volume data yet, or the password
		// typed twice differs.
		want string
	}{{storage.EncryptionNone, 0, "volume data has no recorded partition"}, {storage.EncryptionTPM2, 2, "differ"}} {
		t.Run(c.encryption, func(t *testing.T) {
			ta := newTestApp(t)
			withPassword(t, ta, c.encryption)
			s, _ := installedNode(t, ta, []byte(`{}`))
			addr := ta.startNode(t, s)
			ta.answers = []string{"right", "wrong"}
			err := ta.run(context.Background(), ta.args([]string{"storage", "reset", "n1", "data", "--yes"}, addr))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("reset = %v, want %q", err, c.want)
			}
			if len(ta.prompts) != c.prompts {
				t.Errorf("prompts = %q, want %d", ta.prompts, c.prompts)
			}
		})
	}
}

// TestApplyConfigRefusesAnotherPlatform refuses to deliver config to a node whose image was built
// for another platform than its image's: the node would translate the config
// for its own.
func TestApplyConfigRefusesAnotherPlatform(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{}`))
	s.Paths.OSRelease = filepath.Join(t.TempDir(), "os-release")
	writeFile(t, s.Paths.OSRelease, "IMAGE_ID=chalkos\nIMAGE_VERSION=\"\"\nCHALKOS_IMAGE=test-kvm\nCHALKOS_PLATFORM=kvm\n")
	addr := ta.startNode(t, s)
	want := "n1 runs an image built for kvm, but its image test-metal is built for metal; changing a node's platform is a reinstall"
	for _, cmd := range [][]string{{"config", "apply", "n1"}, {"storage", "reset", "n1", "var"}} {
		err := ta.run(context.Background(), ta.args(cmd, addr))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %q", cmd[0], err, want)
		}
	}
	if len(r.changes()) != 0 {
		t.Errorf("node ran %v for refused config", r.changes())
	}
}

// TestApplyConfigToAnImageOfAnotherName delivers config to a node that runs an image of another
// name than its image's: the node checks the config against its image's schemas.
func TestApplyConfigToAnImageOfAnotherName(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{"hostname": "old"}`))
	s.Paths.OSRelease = filepath.Join(t.TempDir(), "os-release")
	writeFile(t, s.Paths.OSRelease, "IMAGE_ID=chalkos\nIMAGE_VERSION=\"\"\nCHALKOS_IMAGE=w-metal\nCHALKOS_PLATFORM=metal\n")
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	want := ta.configVersion(t)
	if v, err := slot.Version(slotOf(t, s)); err != nil || v != want {
		t.Errorf("config version on the node = %q, %v; want %s", v, err, want)
	}
}

// TestApplyConfigStopsOnAFailingCheck sends nothing when the documents do not check against the
// schemas of the node's image: here the image lacks networkd's Network kind.
func TestApplyConfigStopsOnAFailingCheck(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{"hostname": "old"}`))
	dir := sdktest.ContractDir(t, s)
	for name := range schematest.Files(t, schematest.Networkd) {
		if err := os.Remove(filepath.Join(dir, imagecontract.SchemasDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	sdktest.LoadContract(t, s, dir)
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr))
	if err == nil || !strings.Contains(err.Error(), "the config of n1") {
		t.Fatalf("config apply = %v, want the check's refusal", err)
	}
	if len(r.changes()) != 0 {
		t.Errorf("node ran %v", r.changes())
	}
	if got, _, _ := slot.Read(slotOf(t, s)); string(got.Identity) != `{"hostname": "old"}` {
		t.Errorf("identity on the node = %s", got)
	}
	if v, err := slot.Version(slotOf(t, s)); err != nil || v != "" {
		t.Errorf("config version on the node = %q, %v; want none", v, err)
	}
}

func TestApplyConfigIgnoreRevokedHelp(t *testing.T) {
	ta := newTestApp(t)
	cmd, _, err := newCommand(ta.app).Find([]string{"config", "apply"})
	if err != nil {
		t.Fatal(err)
	}
	if f := cmd.Flags().Lookup("ignore-revoked"); f == nil || f.Usage != "deliver to a node whose certificate its name's cutoff revokes; it stays revoked" {
		t.Errorf("--ignore-revoked: %v", f)
	}
	if f := cmd.Flags().Lookup("ignore-readiness"); f == nil || !strings.Contains(f.Usage, "runtime readiness") {
		t.Errorf("--ignore-readiness: %v", f)
	}
}

func TestApplyConfigForceRetriesAfterFailedReadiness(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{}`))
	sdktest.WriteContract(t, s, imagecontract.EffectsFile, `{
	  "resolver": {
	    "kinds": ["SystemDisk"], "restart": ["resolver.service"],
	    "waitFor": {"description": "a route", "argv": ["/nix/store/demo/bin/probe", "probe-failure"], "timeoutSeconds": 1}
	  }
	}`)
	addr := ta.startNode(t, s)
	r.setFail("probe-failure")
	run := ta.runner(addr)

	if err := run("config", "apply", "n1", "--dry-run", "--ignore-readiness"); err != nil ||
		!strings.Contains(ta.stderr.String(), "failed runtime readiness checks would be ignored") ||
		slices.Contains(r.calls, "/nix/store/demo/bin/probe probe-failure") {
		t.Fatalf("dry run: %v, stderr = %q, commands = %v", err, ta.stderr, r.calls)
	}
	if err := run("config", "apply", "n1"); err == nil || !strings.Contains(err.Error(), "probe for a route could not run") ||
		slices.Contains(r.calls, "systemctl try-restart resolver.service") {
		t.Fatalf("plain apply: %v, commands = %v", err, r.calls)
	}
	if err := run("config", "apply", "n1", "--ignore-readiness"); err != nil ||
		!strings.Contains(ta.stderr.String(), "ignored a failed runtime readiness check: effect resolver") ||
		!slices.Contains(r.calls, "systemctl try-restart resolver.service") {
		t.Fatalf("forced retry: %v, stderr = %q, commands = %v", err, ta.stderr, r.calls)
	}
}

// config rollback delivers the node's previous config again and prints what it changes;
// status names the previous config; a second rollback undoes the first, --diff changes nothing,
// and the secrets file and the node's address do without fleet documents.
func TestApplyConfigRollback(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	run := ta.runner(addr)
	if err := run("config", "rollback", "n1"); err == nil || !strings.Contains(err.Error(), "n1 keeps no previous config of the image it runs") {
		t.Errorf("without a previous config: %v", err)
	}
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	first := ta.configVersion(t)
	ta.writeNode(t, n1SystemDisk, n1Network, "apiVersion: time.chalkos.dev/v1alpha1\nkind: TimeSync\nmetadata: {name: default}\nspec: {servers: [{host: ntp.lan}]}\n")
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	second := ta.configVersion(t)
	if err := run("status", "n1"); err != nil || !strings.Contains(ta.stdout.String(), "previous config "+first+" (config rollback restores it)") {
		t.Errorf("status = %v:\n%s", err, ta.stdout)
	}
	if err := run("config", "rollback", "n1", "--diff"); err != nil || !strings.Contains(ta.stdout.String(), "n1: config 0 added, 1 removed (TimeSync \"default\"), 0 changed") {
		t.Errorf("--diff = %v:\n%s", err, ta.stdout)
	}
	if want := "- TimeSync \"default\" (in the running config, not in the previous one)\n"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("--diff lacks %q:\n%s", want, ta.stdout)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != second {
		t.Errorf("--diff changed the node's config to %s", v)
	}
	if err := run("config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
	if want := "n1 runs config " + first + " again; config " + second + " is its previous one now"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout lacks %q:\n%s", want, ta.stdout)
	}
	if err := run("config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != second {
		t.Errorf("after a second rollback the node runs %s, want %s", v, second)
	}
	// The node keeps the config it rolls back to, so the secrets file and the address do without an
	// fleet documents.
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"config", "rollback", "n1", "--address", addr}); err != nil {
		t.Fatalf("without fleet documents: %v", err)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != first {
		t.Errorf("after a rollback without fleet documents the node runs %s, want %s", v, first)
	}
}

// apply is the short form of config apply: a command of its own with the same flags, which
// runs the same delivery.
func TestApplyIsConfigApply(t *testing.T) {
	ta := newTestApp(t)
	root := newCommand(ta.app)
	long, _, err := root.Find([]string{"config", "apply"})
	if err != nil {
		t.Fatal(err)
	}
	short, _, err := root.Find([]string{"apply"})
	if err != nil {
		t.Fatal(err)
	}
	if long == short {
		t.Fatal("config apply and apply are one command")
	}
	if !strings.Contains(short.Long, "short form of chalkctl config apply") {
		t.Errorf("apply's help does not name config apply:\n%s", short.Long)
	}
	for _, flag := range []string{"--diff", "--staged", "--materials"} {
		err = ta.run(context.Background(), []string{"apply", "n1", "--ignore-readiness", flag, "--fleet", ta.fleetFile})
		if err == nil || !strings.Contains(err.Error(), "--ignore-readiness goes with config for the running image") {
			t.Errorf("apply %s: err = %v", flag, err)
		}
	}
	if err := ta.run(context.Background(), []string{"apply", "n1", "--materials", "--staged", "--fleet", ta.fleetFile}); err == nil || !strings.Contains(err.Error(), "--materials and --staged: staged config carries no materials") {
		t.Errorf("apply --materials --staged: err = %v", err)
	}
	// A delivery without a run follows no orchestration.
	for _, flag := range []string{"--diff", "--staged", "--dry-run"} {
		err = ta.run(context.Background(), []string{"apply", "n1", flag, "--set", "acmedb.skipVacuum=true", "--fleet", ta.fleetFile})
		if err == nil || !strings.Contains(err.Error(), "--set, --allow-disruption, --allow-degraded and --max-pause go with a run, not with --staged, --diff or --dry-run") {
			t.Errorf("apply %s --set: err = %v", flag, err)
		}
	}
}

// recordVarFormat has the node record its VAR volume, alone, as formatted with format.
func recordVarFormat(t *testing.T, ta *testApp, s *chalkd.Server, format string) {
	t.Helper()
	section := ta.identity(t).Storage
	v := section.Volumes["var"]
	v.Format = format
	section.Volumes = map[string]storage.Volume{"var": v}
	data, _ := json.Marshal(section)
	writeFile(t, filepath.Join(s.Paths.StateDir, "storage", "storage.json"), string(data))
}
