package chalkctl

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/install"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// pushTestImage pushes an image whose contract is that of the image directory dir, as
// writeImageDir writes it with a repart definition added, to a registry of the test's, and
// returns its reference by tag and by digest.
func pushTestImage(t *testing.T, dir string) (ref, pinned string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "repart.d", "00-esp.conf"), "[Partition]\nType=esp\n")
	c, err := ociimage.ReadContractDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	md, err := schema.ParseMetadata(c.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	ref = ocitest.Registry(t) + "/lab/test-metal:v1"
	return ref, ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: md.RootHash, Architecture: "x86-64", Platform: md.Platform}, c), ref)
}

// useOCIImage makes the test name the image test-metal by ref instead of its directory,
// which it removes, so that whatever chalkctl reads of the image comes from the registry. The
// cluster's file registry.yaml holds the Registry that allows plain HTTP to ref's host.
func useOCIImage(t *testing.T, ta *testApp, ref string) {
	t.Helper()
	docs := strings.Replace(testFleetYAML, "{source: {directory: images/test-metal}}", `{source: {oci: "`+ref+`"}}`, 1)
	writeFile(t, ta.fleetFile, strings.Replace(docs, "files: [cluster.yaml]", "files: [cluster.yaml, registry.yaml]", 1))
	host, _, _ := strings.Cut(ref, "/")
	writeFile(t, filepath.Join(ta.dir, "registry.yaml"), insecureRegistry(host))
	if err := os.RemoveAll(filepath.Join(ta.dir, "images")); err != nil {
		t.Fatal(err)
	}
}

// insecureRegistry is a Registry that allows plain HTTP to host, a registry of ocitest.
func insecureRegistry(host string) string {
	return fmt.Sprintf("apiVersion: oci.chalkos.dev/v1alpha1\nkind: Registry\nmetadata: {name: lab}\nspec: {host: %q, insecure: true}\n", host)
}

// TestValidateOCIImage checks each node's config against the schemas of the contract layer of
// its image in a registry, as against an image directory's.
func TestValidateOCIImage(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	ref, pinned := pushTestImage(t, filepath.Join(ta.dir, "images", "test-metal"))
	useOCIImage(t, ta, ref)
	if err := ta.run(context.Background(), []string{"validate", "--file", ta.fleetFile}); err != nil {
		t.Fatal(err)
	}
	if want := "n1: valid for the image test-metal at " + pinned + " (test-metal on metal, root hash abababababab), config "; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout = %q, want %q", ta.stdout, want)
	}
}

// TestInstallPullsTheImageFromTheRegistry has an installer pull the node's image in a registry:
// chalkctl sends the header the artifact gives, the boot loader included, and the reference by
// digest. It sends no chunks, schemas or repart definitions; the installer takes those from the
// contract layer and authenticates with the Registry of the node's config.
func TestInstallPullsTheImageFromTheRegistry(t *testing.T) {
	ta := newTestApp(t)
	ref, pinned := pushTestImage(t, filepath.Join(ta.dir, "images", "test-metal"))
	useOCIImage(t, ta, ref)
	s := sdktest.Maintenance()
	s.Installer = true
	var got install.PartsRequest
	var checked install.Checked
	var pulled []byte
	checkingFromParts(s, newCheckerStore(t), &got, &pulled, &checked)
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"install", "n1", "--fingerprint", s.Fingerprint}, addr)); err != nil {
		t.Fatal(err)
	}
	if string(pulled) != "storehash treeukiboot loader" || got.Image.BootLoader.Size != int64(len("boot loader")) {
		t.Errorf("pulled %q for %+v", pulled, got.Image)
	}
	if !reflect.DeepEqual(got.SystemDefinitions, map[string]string{"00-esp.conf": "[Partition]\nType=esp\n"}) {
		t.Errorf("definitions = %v", got.SystemDefinitions)
	}
	if checked.Config.Version != ta.configVersion(t) {
		t.Errorf("config = %+v, want the cluster files'", checked.Config)
	}
	if want := ", which the installer pulls from " + pinned + "\n"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout = %q, want %q", ta.stdout, want)
	}
}

// TestOCIImageContractAndStatus reads the contract config apply checks a node's config against,
// and the root hash status compares a node's store with, from the node's image in a registry.
func TestOCIImageContractAndStatus(t *testing.T) {
	ta := newTestApp(t)
	ref, _ := pushTestImage(t, filepath.Join(ta.dir, "images", "test-metal"))
	useOCIImage(t, ta, ref)
	c, err := ta.loadAt(context.Background(), ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.imageContractOf("n1")
	if err != nil || ct.Platform != "metal" || len(ct.Image.Schemas.Files()) == 0 {
		t.Errorf("imageContractOf = %+v, %v", ct, err)
	}
	same, _ := hex.DecodeString(testRootHash)
	if got := (nodeFleet{c, "n1"}).ImageLine(&nodev1.BootStatus{Running: &nodev1.BootImage{RootHash: same}}); got != "" {
		t.Errorf("the line of the image the cluster files name = %q", got)
	}
	got := (nodeFleet{c, "n1"}).ImageLine(&nodev1.BootStatus{Running: &nodev1.BootImage{RootHash: bytes.Repeat([]byte{0xcd}, 32)}})
	if !strings.Contains(got, "not that of the image test-metal the cluster files name, "+testRootHash) {
		t.Errorf("the line of another image = %q", got)
	}
}
