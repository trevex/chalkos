package deliver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
)

// TestRegistryImage reads a node's image in a registry: the node pulls it by its reference, and
// its contract is its contract layer's, built for its header's platform.
func TestRegistryImage(t *testing.T) {
	path := delivertest.Lab(t, "n1")
	dir := filepath.Join(filepath.Dir(path), "images", "test-metal")
	delivertest.WriteFile(t, filepath.Join(dir, "repart.d", "00-esp.conf"), "[Partition]\nType=esp\n")
	ct, err := ociimage.ReadContractDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	md, err := schema.ParseMetadata(ct.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	ref := ocitest.Registry(t) + "/lab/test-metal:v1"
	ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: md.RootHash, Architecture: "x86-64", Platform: md.Platform}, ct), ref)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	delivertest.WriteFile(t, path, strings.Replace(string(data), "{source: {directory: images/test-metal}}", `{source: {oci: "`+ref+`"}}`, 1))
	set, fc := delivertest.Load(t, path)
	nc, err := deliver.NewCluster(set, fc, nil, nil).Config("n1")
	if err != nil {
		t.Fatal(err)
	}
	img, err := deliver.OpenRegistryImage(nil, nc, false)
	if err != nil {
		t.Fatal(err)
	}
	if img.Source().GetOci().GetReference() != img.Origin() || !strings.HasPrefix(img.Origin(), strings.TrimSuffix(ref, ":v1")) {
		t.Errorf("source %v, origin %q", img.Source(), img.Origin())
	}
	if img.Contract().Platform != "metal" || img.Contract().Image == nil {
		t.Errorf("contract = %+v", img.Contract())
	}
	if img.Label() != deliver.ImageLabel(img.Origin(), img.Header().GetRootHash()) || img.Name() == "" {
		t.Errorf("label %q, name %q", img.Label(), img.Name())
	}
	if _, _, err := img.Stream(); err == nil {
		t.Error("a pulled image streams")
	}
}
