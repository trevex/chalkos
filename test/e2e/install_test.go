package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/lab"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// consoleFacts say that the console runs on tty1 without restarting and the getty it replaces does
// not.
var consoleFacts = map[string]string{"console_active": "active", "console_restarts": "0", "getty_tty1": "inactive"}

// bootstrapClientFile writes a bootstrap client of the test Bootstrap CA, which the test images
// carry, to a file as chalkbuild bootstrap-ca client writes it, and returns its path.
func bootstrapClientFile(t *testing.T) string {
	t.Helper()
	dir := filepath.Dir(os.Getenv("CHALKLAB_SECRETS"))
	var ca pki.CertKey
	for _, f := range []struct {
		to   *string
		name string
	}{{&ca.Certificate, "test-bootstrap-ca.pem"}, {&ca.Key, "test-bootstrap-ca.key"}} {
		data, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil {
			t.Fatal(err)
		}
		*f.to = string(data)
	}
	client, err := pki.IssueClient(ca, "e2e-installer", pki.RoleAdmin, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "e2e-installer.pem")
	if err := os.WriteFile(path, []byte(client.Certificate+client.Key), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestInstallInPlace enrols the test Secure Boot keys in firmware in Setup Mode, which reboots the
// node with Secure Boot on, installs the test image where it runs with a bootstrap client of the
// image's own Bootstrap CA and checks the installed node: VAR is mounted, STATE and VAR have a
// TPM2 and a fallback keyslot, chalkd requires client certificates of the cluster CA, the base
// diagnostics run in their sandbox, and config applies additive storage changes live and refuses
// destructive ones. An extension kind reaches the unit
// granted it, with its secret, and an apply that changes it restarts the unit. The console runs on
// the screen in either mode, in place of the getty on tty1.
func TestInstallInPlace(t *testing.T) {
	requireEnv(t, append([]string{"CHALKLAB_OVMF_CODE", "CHALKLAB_OVMF_VARS", "CHALKLAB_SB_KEYS", "CHALKLAB_IMAGE_DIR"}, chalkdEnv...)...)
	dir := vmDir(t)
	system := prepareDisk(t, dir, diskOpts{sign: true})
	extraPath := filepath.Join(dir, "extra.qcow2")
	if err := lab.CreateDisk(context.Background(), extraPath, "1G"); err != nil {
		t.Fatal(err)
	}
	extra := lab.VMDisk{Path: extraPath, Serial: "chalk-extra"}
	n := startNode(t, lab.VMConfig{Dir: dir, FirmwareVars: os.Getenv("CHALKLAB_OVMF_VARS"), Disks: []lab.VMDisk{system, extra}})
	assertFacts(t, readFacts(t, n.VM, 5*time.Minute), consoleFacts)
	// The facts come from a unit of their own, which may finish before chalkd listens.
	waitForChalkd(t, n, time.Minute)

	// The image carries the cluster CA, so even in maintenance mode a client needs its certificate.
	if err := refusesAnonymous(n, time.Minute); err != nil {
		t.Errorf("in maintenance mode: %v", err)
	}
	// The firmware starts in Setup Mode. Enrolling the test keys, whose db key signed the image, and
	// Microsoft's CAs, which make db and KEK hold several lists, turns Secure Boot on; the node
	// boots again, with a STATE its TPM seals to the new PCR 7.
	out, err := chalkctl(t, n, "", "secureboot", "enroll", "--keys", os.Getenv("CHALKLAB_SB_KEYS"), "--microsoft", "--insecure")
	if err != nil {
		t.Fatalf("secureboot enroll: %v", err)
	}
	for _, want := range []string{"db before: empty\n", "db after:\n  CN=chalkos test db\n", "  CN=Microsoft Corporation UEFI CA 2011,", "  CN=Microsoft Option ROM UEFI CA 2023,", "KEK after:\n  CN=chalkos test KEK\n", "  CN=Microsoft Corporation KEK 2K CA 2023,", "Secure Boot is on"} {
		if !strings.Contains(out, want) {
			t.Errorf("secureboot enroll printed no %q", want)
		}
	}
	assertFacts(t, readFacts(t, n.VM, 5*time.Minute), map[string]string{"secureboot": "1", "state_tpm2": "1", "state_boots": "1"})
	// The image carries a Bootstrap CA of its own besides the cluster CA; chalkctl presents the
	// bootstrap client of that CA, which it gets before its admin certificate, and says so.
	if _, err := chalkdInfo(n, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	out, err = chalkctl(t, n, "base", "install", "chalklab", "--insecure", "--bootstrap-client", bootstrapClientFile(t))
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if want := "accepts installers of the Bootstrap CA chalkos test bootstrap 2026: presenting the bootstrap client e2e-installer"; !strings.Contains(out, want) {
		t.Errorf("install printed no %q", want)
	}

	installed := readFacts(t, n.VM, 5*time.Minute)
	assertFacts(t, installed, map[string]string{
		"var_fstype":     "ext4",
		"state_keyslots": "2",
		"var_keyslots":   "2",
	})
	assertFacts(t, installed, consoleFacts)
	waitForNode(t, n, "chalklab")

	// The test image declares the Greeting kind; chalktest-greeting reads the node's Greeting with
	// chalkcfg and its token from the credential chalkd writes for it. The unit may still be
	// starting when chalkd answers, so its journal is read until it logged.
	sum := sha256.Sum256([]byte("s3cret"))
	token := hex.EncodeToString(sum[:])[:16]
	greeted := func(message string) {
		t.Helper()
		want := "greeting " + message + ", token " + token
		waitFor(t, 2*time.Minute, "chalktest-greeting to log "+want, func() error {
			out, err := chalkctl(t, n, "base", "logs", "chalklab", "--unit", "chalktest-greeting.service")
			if err != nil {
				return err
			}
			if !strings.Contains(out, want) {
				return fmt.Errorf("its journal:\n%s", out)
			}
			return nil
		})
	}
	greeted("hello")

	out, err = chalkctl(t, n, "base", "status", "chalklab")
	if err != nil || !strings.Contains(out, "(the cluster files')") || !regexp.MustCompile(`\s/var\s+mounted`).MatchString(out) {
		t.Errorf("status: %v", err)
	}
	if err := refusesAnonymous(n, time.Minute); err != nil {
		t.Errorf("installed: %v", err)
	}
	reader := dialNode(t, n, "chalklab", clientCertificate(t, pki.RoleReader))
	if err := info(reader); err != nil {
		t.Errorf("a reader could not call Info: %v", err)
	}

	// The image's base diagnostics run in transient units of their own: one without arguments,
	// one with, two with a capability under a dynamic user, and bash's /dev/tcp to chalkd's own
	// port.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"addresses"}, `"ifname":"lo"`},
		{[]string{"route-get", "address=10.0.2.2"}, `"dst":"10.0.2.2"`},
		{[]string{"ping", "address=127.0.0.1", "count=1"}, "1 received"},
		{[]string{"nft-ruleset"}, "table inet nixos-fw"},
		{[]string{"tcp-connect", "address=127.0.0.1", "port=50000"}, "connected to 127.0.0.1 port 50000"},
	} {
		out, err := chalkctl(t, n, "base", append([]string{"node", "diag", "chalklab"}, tc.args...)...)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("node diag %s: %v, want output holding %s", strings.Join(tc.args, " "), err, tc.want)
		}
	}
	if out, err := chalkctl(t, n, "base", "node", "diag", "chalklab"); err != nil || !strings.Contains(out, "tcp-connect") {
		t.Errorf("node diag lists no tcp-connect: %v", err)
	}

	if out, err := chalkctl(t, n, "destructive", "config", "apply", "chalklab"); err == nil || !strings.Contains(out, "only a reinstall of chalklab carries it out") {
		t.Errorf("destructive config was not refused naming a reinstall: %v", err)
	}
	// The test image's validator greeting, which runs in the renderers' sandbox, refuses a
	// Greeting that shouts, which the schema and chalkctl validate accept.
	if out, err := chalkctl(t, n, "shout", "config", "apply", "--dry-run", "chalklab"); err == nil || !strings.Contains(out, "the config is refused: Greeting/hello: spec.message: the message shouts; write it in lower case") {
		t.Errorf("a dry run of a Greeting that shouts: %v\n%s", err, out)
	}
	out, err = chalkctl(t, n, "added", "config", "apply", "chalklab")
	if err != nil || !strings.Contains(out, "volume extra: new volume on new disk extra") || !strings.Contains(out, "restarted chalktest-greeting") {
		t.Fatalf("config apply: %v", err)
	}
	greeted("hello again")
	out, err = chalkctl(t, n, "added", "status", "chalklab")
	if err != nil || !strings.Contains(out, "(the cluster files')") || !regexp.MustCompile(`\s/srv/extra\s+mounted`).MatchString(out) {
		t.Errorf("the new volume is not mounted: %v", err)
	}

	// After a reboot the new volume opens like the others, with its fallback keyslot.
	if _, err := chalkctl(t, n, "added", "node", "reboot", "chalklab", "--no-drain"); err != nil {
		t.Fatal(err)
	}
	assertFacts(t, readFacts(t, n.VM, 5*time.Minute), map[string]string{
		"var_boots":      "2",
		"extra_fstype":   "ext4",
		"extra_tpm2":     "1",
		"extra_keyslots": "2",
		"extra_disk":     "vdb",
		"extra_boots":    "1",
	})
}
