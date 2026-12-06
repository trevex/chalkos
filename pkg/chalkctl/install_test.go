package chalkctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	imagecontract "github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/identity"
	"github.com/trevex/chalkos/pkg/imagecheck"
	"github.com/trevex/chalkos/pkg/install"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/schema/schematest"
	"github.com/trevex/chalkos/pkg/sdk/sdktest"
	"github.com/trevex/chalkos/pkg/statusview"
	"github.com/trevex/chalkos/pkg/storage"
	"github.com/trevex/chalkos/pkg/upgrade"
)

func TestInstallInPlace(t *testing.T) {
	ta := newTestApp(t)
	s := sdktest.Maintenance()
	var got install.Request
	s.InPlace = func(_ context.Context, req install.Request, _ []byte) error { got = req; return nil }
	addr := ta.startNode(t, s)

	if err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--insecure"}, addr)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stderr.String(), "fingerprint is "+s.Fingerprint) {
		t.Errorf("stderr = %q, want the observed fingerprint", ta.stderr)
	}
	if !strings.Contains(ta.stdout.String(), "n1 is installed and reboots") {
		t.Errorf("stdout = %q", ta.stdout)
	}
	want := ta.configVersion(t)
	if got.Config.Version != want || got.Section.Disks[storage.SystemDisk].Ref.Selector.Serial != "chalk-target" {
		t.Errorf("install request config = %+v, section = %+v; want the config of version %s", got.Config, got.Section, want)
	}
	key, _ := clustersecrets.RecoveryKey(ta.secrets.RecoverySecret, "n1")
	if got.FallbackSecret != key {
		t.Errorf("fallback secret = %q, want the node's recovery key", got.FallbackSecret)
	}
	nodeCert, err := pki.VerifyNode(string(got.NodeCertificate), string(got.NodeKey), ta.secrets.OSCA.Certificate, time.Now())
	if err != nil {
		t.Fatalf("node certificate: %v", err)
	}
	cert := nodeCert.Leaf
	if err := cert.VerifyHostname("n1"); err != nil {
		t.Errorf("node certificate: %v", err)
	}
	if issuer, _ := pki.ParseCertificate([]byte(secretstest.NodeCA(t, ta.secrets).Certificate)); cert.CheckSignatureFrom(issuer) != nil {
		t.Error("the node certificate is not the node CA's")
	}
	if len(cert.IPAddresses) != 1 || !cert.IPAddresses[0].Equal(net.ParseIP("10.0.0.11")) {
		t.Errorf("node certificate addresses = %v, want the static address", cert.IPAddresses)
	}
	if string(got.CA) != ta.secrets.OSCA.Certificate {
		t.Error("the OS CA was not sent")
	}
}

// TestInstallInPlaceWithAReadOnlySecretsFile installs from a secrets file chalkctl can't write, as
// one in the Nix store: checking the file again before the install only reads it.
func TestInstallInPlaceWithAReadOnlySecretsFile(t *testing.T) {
	ta := newTestApp(t)
	s := sdktest.Maintenance()
	installs := 0
	s.InPlace = func(context.Context, install.Request, []byte) error { installs++; return nil }
	addr := ta.startNode(t, s)
	path := readOnlySecrets(t, ta)
	if err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--insecure", "--secrets", path}, addr)); err != nil {
		t.Fatal(err)
	}
	if installs != 1 {
		t.Errorf("installed %d times, want once", installs)
	}
}

// TestInstallRefusesARetiredName installs no node of a retired name: its certificate would be
// refused everywhere.
func TestInstallRefusesARetiredName(t *testing.T) {
	ta := newTestApp(t)
	if _, err := ta.secrets.Retire("n1"); err != nil {
		t.Fatal(err)
	}
	ta.saveSecrets(t)
	s := sdktest.Maintenance()
	called := false
	s.InPlace = func(context.Context, install.Request, []byte) error { called = true; return nil }
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--insecure"}, addr))
	if want := "n1 is retired; a retired name can't be issued again. Give the machine a new name"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("install = %v, want %q", err, want)
	}
	if called {
		t.Error("installed a retired node")
	}
}

// TestInstallInPlaceRefusesAStaleSecretsFile names a secrets file older than the trust of the
// installed node it reaches stale, rather than only that the node is installed.
func TestInstallInPlaceRefusesAStaleSecretsFile(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	addr := ta.startNode(t, s)
	file, node := newerTrust(t, ta, s)
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--insecure"}, addr))
	want := fmt.Sprintf("the secrets file is stale: trust generation %d is older than %d, which n1 holds", file, node)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("install = %v, want %q", err, want)
	}
}

// TestInstallInPlaceRefusesAnotherPlatform refuses to install a node in place that runs an image
// of another platform than its image's.
func TestInstallInPlaceRefusesAnotherPlatform(t *testing.T) {
	ta := newTestApp(t)
	writeImageDir(t, filepath.Join(ta.dir, "images", "test-metal"), "test-kvm", "kvm", testRootHash, false)
	s := sdktest.Maintenance()
	called := false
	s.InPlace = func(context.Context, install.Request, []byte) error { called = true; return nil }
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--fingerprint", s.Fingerprint}, addr))
	if want := "n1 runs an image built for metal, but its image test-metal is built for kvm; changing a node's platform is a reinstall"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("install = %v, want %q", err, want)
	}
	if called {
		t.Error("installed a node of another platform")
	}
}

func TestInstallRefusesWrongFingerprint(t *testing.T) {
	ta := newTestApp(t)
	s := sdktest.Maintenance()
	called := false
	s.InPlace = func(context.Context, install.Request, []byte) error { called = true; return nil }
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--fingerprint", strings.Repeat("00", 32)}, addr))
	if err == nil || !strings.Contains(err.Error(), "fingerprint") {
		t.Fatalf("err = %v", err)
	}
	if called {
		t.Error("installed a node whose fingerprint did not match")
	}
	if err := ta.run(context.Background(), ta.args([]string{"install", "n1"}, addr)); err == nil || !strings.Contains(err.Error(), "--fingerprint") {
		t.Errorf("err = %v, want a demand for --fingerprint or --insecure", err)
	}
}

// TestInstallNamesTheSourceOfAnUnreachableAddress names an address install cannot reach with
// where it comes from, as status does.
func TestInstallNamesTheSourceOfAnUnreachableAddress(t *testing.T) {
	ta := newTestApp(t)
	// Port 1 refuses the connection at once.
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--insecure"}, "127.0.0.1:1"))
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1:1 (from --address)") {
		t.Errorf("an unreachable --address: %v, want it named with --address", err)
	}
}

// TestInstallFromPartsStreamsTheImage sends the installer the image's store, hash tree, UKI and
// boot loader with the header describing them, and the image's definitions. The image may be
// another than the node's image in the fleet documents: the installer checks the config against the
// image's schemas.
func TestInstallFromPartsStreamsTheImage(t *testing.T) {
	ta := newTestApp(t)
	imageDir := testUpgradeImage(t, "gpu-metal", "0.1.0")
	schematest.Copy(t, filepath.Join(imageDir, "schemas"), sdktest.Schemas...)
	writeFile(t, filepath.Join(imageDir, "repart.d", "50-state.conf"), "[Partition]\nLabel=state\n")
	// The build named its revision and tag, which the node records.
	md, err := os.ReadFile(filepath.Join(imageDir, "metadata.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(imageDir, "metadata.json"), strings.Replace(string(md), `"kinds"`, `"revision": "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678", "tag": "v1.5.0", "kinds"`, 1))
	s := sdktest.Maintenance()
	s.Installer = true
	var got install.PartsRequest
	var streamed []byte
	s.FromParts = func(_ context.Context, req install.PartsRequest) error {
		got = req
		var err error
		streamed, err = io.ReadAll(req.Parts)
		return err
	}
	addr := ta.startNode(t, s)
	fp := s.Fingerprint

	if err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--fingerprint", fp, "--image", imageDir}, addr)); err != nil {
		t.Fatal(err)
	}
	h := got.Image
	if h.ImageID != "chalkos" || len(h.RootHash) != 32 || h.Platform != "metal" || h.BootLoader.Size == 0 ||
		h.Provenance != (upgrade.Provenance{Revision: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678", Tag: "v1.5.0"}) {
		t.Errorf("image = %+v", h)
	}
	if want := "chalkos " + statusview.ImageName(h.RootHash, h.Provenance.Revision, h.Provenance.Tag) + ", sending"; !strings.Contains(ta.stdout.String(), want) || !strings.Contains(want, "(v1.5.0, a1b2c3d4e5f6)") {
		t.Errorf("output lacks %q:\n%s", want, ta.stdout)
	}
	size := h.Store.Size + h.Verity.Size + h.UKI.Size + h.BootLoader.Size
	loader := sha256.Sum256(streamed[max(len(streamed)-int(h.BootLoader.Size), 0):])
	if int64(len(streamed)) != size || !bytes.Equal(loader[:], h.BootLoader.SHA256) {
		t.Errorf("streamed %d bytes, want %d ending in the boot loader", len(streamed), size)
	}
	if !strings.Contains(ta.stdout.String(), "sending "+binarySize(uint64(size))+" of store") {
		t.Errorf("chalkctl printed %q, not the size it sends", ta.stdout)
	}
	if got.Target != (storage.Ref{Selector: storage.Selector{Serial: "chalk-target"}}) || got.WipeDisk {
		t.Errorf("target = %+v, wipe = %v", got.Target, got.WipeDisk)
	}
	if !reflect.DeepEqual(got.SystemDefinitions, map[string]string{"50-state.conf": "[Partition]\nLabel=state\n"}) {
		t.Errorf("definitions = %v", got.SystemDefinitions)
	}
}

// TestInstallChecksThePlatform refuses an image of another platform than the node's image in
// the fleet documents before the installer is sent anything.
func TestInstallChecksThePlatform(t *testing.T) {
	ta := newTestApp(t)
	s := sdktest.Maintenance()
	s.Installer = true
	sent := false
	s.FromParts = func(context.Context, install.PartsRequest) error {
		sent = true
		return nil
	}
	addr := ta.startNode(t, s)
	img := testImageOf(t, "test-kvm", "kvm", "0.1.0", 512, nil)
	writeFile(t, filepath.Join(img, "repart.d", "50-state.conf"), "[Partition]\nLabel=state\n")
	schematest.Copy(t, filepath.Join(img, "schemas"), sdktest.Schemas...)
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--fingerprint", s.Fingerprint, "--image", img}, addr))
	if err == nil || !strings.Contains(err.Error(), "n1 runs on metal; the image is built for kvm") {
		t.Errorf("install = %v, want the platform refused", err)
	}
	if sent {
		t.Error("the installer was sent the image")
	}
}

func TestInstallReportsNodeRefusal(t *testing.T) {
	ta := newTestApp(t)
	s := sdktest.Maintenance()
	s.InPlace = func(context.Context, install.Request, []byte) error {
		return errors.New("the identity places the system on /dev/vdb, but the node runs from /dev/vda")
	}
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--insecure"}, addr))
	if err == nil || !strings.Contains(err.Error(), "runs from /dev/vda") {
		t.Fatalf("err = %v", err)
	}
}

// TestInstallInPlaceOnAnImageOfAnotherName installs a node in place that runs an image of
// another name than its image's: the node checks the config against its image's schemas.
func TestInstallInPlaceOnAnImageOfAnotherName(t *testing.T) {
	ta := newTestApp(t)
	s := sdktest.Maintenance()
	called := false
	s.InPlace = func(context.Context, install.Request, []byte) error { called = true; return nil }
	s.Paths.OSRelease = filepath.Join(t.TempDir(), "os-release")
	writeFile(t, s.Paths.OSRelease, "IMAGE_ID=chalkos\nIMAGE_VERSION=\"\"\nCHALKOS_IMAGE=w-metal\nCHALKOS_PLATFORM=metal\n")
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--fingerprint", s.Fingerprint}, addr)); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Error("the node was not installed in place")
	}
}

// checkerStore is the store of an image whose system /nix/store/x holds a checker, the fixture
// schemas and, unless empty, the image.json given, as install.Store reads it.
type checkerStore string

func newCheckerStore(t *testing.T, imageJSON string) checkerStore {
	t.Helper()
	root := t.TempDir()
	system := filepath.Join(root, "nix/store/x")
	writeFile(t, filepath.Join(system, "sw/bin/chalkd"), "")
	schematest.Copy(t, filepath.Join(system, "etc/chalkos/schemas"), sdktest.Schemas...)
	if imageJSON != "" {
		writeFile(t, filepath.Join(system, kubernetes.ImageFile), imageJSON)
	}
	return checkerStore(root)
}

func (d checkerStore) ReadFile(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(string(d), name))
}

func (d checkerStore) Resolve(name string) (string, error) {
	p := filepath.Join(string(d), name)
	_, err := os.Stat(p)
	return p, err
}

func (d checkerStore) Dir() string { return filepath.Join(string(d), "nix", "store") }

// checkingFromParts makes s install from the installer as FromParts does, as far as the config
// goes: it keeps the request and the image's parts, and has the image whose store is st check the
// config, with s's own code as the image's checker, and keeps what the check gave.
func checkingFromParts(s *chalkd.Server, st checkerStore, got *install.PartsRequest, parts *[]byte, checked *install.Checked) {
	s.CheckImage = imagecheck.Local{Check: s.Check}
	s.FromParts = func(ctx context.Context, req install.PartsRequest) error {
		*got = req
		var err error
		if *parts, err = io.ReadAll(req.Parts); err != nil {
			return err
		}
		c, err := req.Check(ctx, st, "/nix/store/x")
		*checked = c
		return err
	}
}

// A config the image's validator refuses, which chalkctl's own checks pass, fails the install
// from the installer with the image's message, and the node is not installed.
func TestInstallFromPartsRefusedByTheImage(t *testing.T) {
	ta := newTestApp(t)
	imageDir := testUpgradeImage(t, "test-metal", "0.1.0")
	writeFile(t, filepath.Join(imageDir, "repart.d", "50-state.conf"), "[Partition]\nLabel=state\n")
	s := sdktest.Maintenance()
	s.Installer = true
	st := newCheckerStore(t, "")
	validate := filepath.Join(t.TempDir(), "validate")
	writeFile(t, validate, "#!/bin/sh\necho '{\"refusals\": [{\"kind\": \"SystemDisk\", \"name\": \"system\", \"path\": \"spec.disk\", \"message\": \"the image takes no such disk\"}]}'\n")
	if err := os.Chmod(validate, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(string(st), "nix/store/x/etc/chalkos/validators.json"), `{"disk": {"inputs": ["SystemDisk"], "program": ["`+validate+`"]}}`)
	var got install.PartsRequest
	var checked install.Checked
	checkingFromParts(s, st, &got, new([]byte), &checked)
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--fingerprint", s.Fingerprint, "--image", imageDir}, addr))
	if err == nil || !strings.HasSuffix(err.Error(), "install n1: failed_precondition: install: the config is refused: SystemDisk/system: spec.disk: the image takes no such disk") {
		t.Fatalf("install = %v, want the image's refusal", err)
	}
	if strings.Contains(ta.stdout.String(), "is installed") {
		t.Errorf("stdout = %q, want no install", ta.stdout)
	}
}

// TestInstallFromPartsSendsTheImageContract sends the installer the schemas and image.json
// of the image it installs, which it translates the config for, and the share, which the
// installer's Kubernetes plugin checks once the image checked the config.
func TestInstallFromPartsSendsTheImageContract(t *testing.T) {
	ta := newTestApp(t)
	withKind(t, ta, kubernetes.KindWorker)
	imageDir := testUpgradeImage(t, "gpu-metal", "0.1.0")
	schematest.Copy(t, filepath.Join(imageDir, "schemas"), sdktest.Schemas...)
	writeFile(t, filepath.Join(imageDir, "facts", "kubernetes.json"), testImageJSON)
	declared, err := json.Marshal(secretstest.KubernetesDeclarations())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(imageDir, materials.File), string(declared))
	// The image carries the flavor of n1's cluster.
	md, err := os.ReadFile(filepath.Join(imageDir, "metadata.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(imageDir, "metadata.json"), strings.Replace(string(md), `"flavor": ""`, `"flavor": "kubernetes"`, 1))
	writeFile(t, filepath.Join(imageDir, "repart.d", "50-state.conf"), "[Partition]\nLabel=state\n")
	s := sdktest.Maintenance()
	s.Installer = true
	// The installer's image carries no flavor; all its plugins read the sent image's facts.
	s.Plugins = chalkdtest.Plugins(t, s, flavor.None)
	// The installer's own image has no schemas: the config checks against those sent alone.
	none := t.TempDir()
	if err := os.Mkdir(filepath.Join(none, imagecontract.SchemasDir), 0o755); err != nil {
		t.Fatal(err)
	}
	sdktest.LoadContract(t, s, none)
	var got install.PartsRequest
	var checked install.Checked
	checkingFromParts(s, newCheckerStore(t, testImageJSON), &got, new([]byte), &checked)
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--fingerprint", s.Fingerprint, "--image", imageDir}, addr)); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Section.Disks[storage.SystemDisk]; !ok {
		t.Errorf("install request section = %+v, want the one of the installer's translation", got.Section)
	}
	var id identity.Identity
	if err := json.Unmarshal(checked.Config.Identity, &id); err != nil {
		t.Fatal(err)
	}
	if k, _, _ := kubernetes.NodeIdentityOf(id); checked.Config.Version == "" || k.NodeName != "n1" {
		t.Errorf("checked config = %+v, kubernetes = %+v; want both translated for the image sent", checked.Config, k)
	}
	// The installer writes the node's materials.
	if share, ok := installedMaterials(t, checked.State); !ok || share.Node() != "n1" {
		t.Errorf("the materials the install writes: %v, for %q", ok, share.Node())
	}
}

// wipingInstall is a node in maintenance mode that runs the installer, an image directory for it,
// and the arguments of an install of n1 onto it with --wipe-disk; installs counts what the
// installer received.
func wipingInstall(t *testing.T, ta *testApp, extra ...string) (args []string, installs *int) {
	t.Helper()
	imageDir := testUpgradeImage(t, "gpu-metal", "0.1.0")
	schematest.Copy(t, filepath.Join(imageDir, "schemas"), sdktest.Schemas...)
	writeFile(t, filepath.Join(imageDir, "repart.d", "50-state.conf"), "[Partition]\nLabel=state\n")
	s := sdktest.Maintenance()
	s.Installer = true
	installs = new(int)
	s.FromParts = func(_ context.Context, req install.PartsRequest) error {
		*installs++
		_, err := io.Copy(io.Discard, req.Parts)
		return err
	}
	addr := ta.startNode(t, s)
	return ta.args(append([]string{"install", "n1", "--fingerprint", s.Fingerprint, "--image", imageDir, "--wipe-disk"}, extra...), addr), installs
}

// TestInstallRefusesARetirementCommittedMeanwhile checks the secrets file again before the
// installer gets the header: a retirement committed while the install ran, here while it asked to
// wipe the disk, would otherwise leave the installed node with lists from before it, which no
// trust update reaches in maintenance mode.
func TestInstallRefusesARetirementCommittedMeanwhile(t *testing.T) {
	ta := newTestApp(t)
	args, installs := wipingInstall(t, ta)
	ta.ask = func(context.Context, string) (string, error) {
		ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
			_, err := s.Retire("n1")
			return err
		})
		return "n1", nil
	}
	err := ta.run(context.Background(), args)
	if want := "the secrets file moved on to trust generation "; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("install = %v, want %q", err, want)
	}
	if *installs != 0 {
		t.Error("installed a node retired during the install")
	}
}

// TestInstallIgnoreRevokedConfirmsBeforeTheCutoff asks to wipe the disk before it moves the
// revoked node's cutoff: a declined install leaves the cutoff where it was.
func TestInstallIgnoreRevokedConfirmsBeforeTheCutoff(t *testing.T) {
	ta := newTestApp(t)
	ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("n1", "", time.Now().Add(-time.Minute))
		return err
	})
	before, _ := ta.readSecrets(t).CutoffOf("n1")
	args, installs := wipingInstall(t, ta, "--ignore-revoked")
	ta.ask = func(context.Context, string) (string, error) { return "no", nil }
	if err := ta.run(context.Background(), args); err == nil {
		t.Fatal("a declined install succeeded")
	}
	if after, _ := ta.readSecrets(t).CutoffOf("n1"); !after.Equal(before) || *installs != 0 {
		t.Errorf("cutoff %v → %v, %d installs; want the cutoff kept and nothing installed", before, after, *installs)
	}
}
