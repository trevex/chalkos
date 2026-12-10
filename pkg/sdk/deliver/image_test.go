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

// registryLab writes Lab's cluster files of the nodes named, whose image test-metal is pushed
// to a test registry that cluster.yaml allows plain HTTP to, and returns the path of their chalkos.yaml and the image's reference.
func registryLab(t *testing.T, nodes ...string) (path, ref string) {
	t.Helper()
	path = delivertest.Lab(t, nodes...)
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
	ref = ocitest.Registry(t) + "/lab/test-metal:v1"
	ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: md.RootHash, Architecture: "x86-64", Platform: md.Platform}, ct), ref)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	delivertest.WriteFile(t, path, strings.Replace(string(data), "{source: {directory: images/test-metal}}", `{source: {oci: "`+ref+`"}}`, 1))
	// The nodes reach the test registry over plain HTTP.
	shared := filepath.Join(filepath.Dir(path), "cluster.yaml")
	if data, err = os.ReadFile(shared); err != nil {
		t.Fatal(err)
	}
	host, _, _ := strings.Cut(ref, "/")
	delivertest.WriteFile(t, shared, string(data)+"---\napiVersion: oci.chalkos.dev/v1alpha1\nkind: Registry\nmetadata: {name: lab}\nspec: {host: \""+host+"\", insecure: true}\n")
	return path, ref
}

// openRegistryImage opens the image registryLab's cluster files give the node.
func openRegistryImage(t *testing.T, cluster *deliver.Cluster, node string) *deliver.RegistryImage {
	t.Helper()
	nc, err := cluster.Config(node)
	if err != nil {
		t.Fatal(err)
	}
	img, err := deliver.OpenRegistryImage(nil, nc, false)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// TestRegistryImage reads a node's image in a registry: the node pulls it by its reference, and
// its contract is its contract layer's, built for its header's platform. Its name and platform
// make it an image a caller can give, as chalkctl upgrade --image gives a disk image.
func TestRegistryImage(t *testing.T) {
	path, ref := registryLab(t, "n1")
	fc := delivertest.Load(t, path)
	img := openRegistryImage(t, deliver.NewCluster(fc, nil, nil), "n1")
	if img.Source().GetOci().GetReference() != img.Origin() || !strings.HasPrefix(img.Origin(), strings.TrimSuffix(ref, ":v1")) {
		t.Errorf("source %v, origin %q", img.Source(), img.Origin())
	}
	if img.Contract().Platform != "metal" || img.Contract().Image == nil {
		t.Errorf("contract = %+v", img.Contract())
	}
	if img.Label() != deliver.ImageLabel(img.Origin(), img.Header().GetRootHash()) || img.Name() == "" {
		t.Errorf("label %q, name %q", img.Label(), img.Name())
	}
	if img.ImageName() != "test-metal" || img.Platform() != "metal" {
		t.Errorf("image name %q, platform %q", img.ImageName(), img.Platform())
	}
	if _, _, err := img.Stream(); err == nil {
		t.Error("a pulled image streams")
	}
}
