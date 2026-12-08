package deliver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
)

// TestClusterDeclarationsOfAnUnflavoredImage reads an unflavored image without secrets.json as
// one that declares nothing.
func TestClusterDeclarationsOfAnUnflavoredImage(t *testing.T) {
	set, fc := delivertest.Load(t, delivertest.Lab(t, "n1"))
	cd, unread, err := deliver.ClusterDeclarations(set, fc, false)
	if err != nil || unread != nil {
		t.Fatalf("ClusterDeclarations = %+v, %v", unread, err)
	}
	if cd.Name != "lab" || cd.Flavor != "" || cd.Declarations == nil || len(cd.Declarations.Materials) != 0 {
		t.Errorf("declarations = %+v", cd)
	}
}

// TestClusterDeclarationsOfAnImageNotBuilt names the image whose directory does not exist yet,
// without an error.
func TestClusterDeclarationsOfAnImageNotBuilt(t *testing.T) {
	path := delivertest.Lab(t, "n1")
	if err := os.RemoveAll(filepath.Join(filepath.Dir(path), "images", "test-metal")); err != nil {
		t.Fatal(err)
	}
	set, fc := delivertest.Load(t, path)
	cd, unread, err := deliver.ClusterDeclarations(set, fc, false)
	if err != nil {
		t.Fatal(err)
	}
	if unread == nil || unread.Cluster != "lab" || unread.Image != "test-metal" || unread.Err != nil || cd.Declarations != nil {
		t.Errorf("unread = %+v, declarations = %+v", unread, cd.Declarations)
	}
}

// TestClusterDeclarationsOfAnUnreadableRegistry names the image of a registry that does not
// answer when lenient, and fails otherwise.
func TestClusterDeclarationsOfAnUnreadableRegistry(t *testing.T) {
	path := delivertest.Lab(t, "n1")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(data), "{directory: images/test-metal}", `{oci: "127.0.0.1:1/lab/test-metal:v1"}`, 1)
	delivertest.WriteFile(t, path, text)
	set, fc := delivertest.Load(t, path)
	_, unread, err := deliver.ClusterDeclarations(set, fc, true)
	if err != nil || unread == nil || unread.Image != "test-metal" || unread.Err == nil {
		t.Fatalf("lenient: unread = %+v, err = %v", unread, err)
	}
	if _, _, err := deliver.ClusterDeclarations(set, fc, false); err == nil || !strings.Contains(err.Error(), "MachinePool lab: the image test-metal") {
		t.Errorf("strict: err = %v", err)
	}
}
