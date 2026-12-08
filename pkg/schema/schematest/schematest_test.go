package schematest_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/schema/schematest"
)

// The fixtures come with the package, so a test of another module, which has no copy of them,
// gets them too.
func TestFixturesOutsideTheModule(t *testing.T) {
	t.Chdir(t.TempDir())
	files := schematest.Files(t, schematest.Builtin, schematest.Networkd, schematest.Image)
	for _, name := range []string{"chalkos.dev_v1alpha1_Host.json", "networkd.chalkos.dev_v1alpha1_Network.json", "demo.example.org_v1alpha1_Demo.json"} {
		if len(files[name]) == 0 {
			t.Errorf("no %s among %d files", name, len(files))
		}
	}
	schematest.Load(t, schematest.Builtin, schematest.Networkd, schematest.Image)
	dst := filepath.Join(t.TempDir(), "schemas")
	schematest.Copy(t, dst, schematest.Builtin)
	if _, err := os.Stat(filepath.Join(dst, "chalkos.dev_v1alpha1_Host.json")); err != nil {
		t.Error(err)
	}
	demo, err := os.ReadFile(schematest.Path(t, filepath.Join(schematest.Image, "demo.example.org_v1alpha1_Demo.json")))
	if err != nil || string(demo) != string(files["demo.example.org_v1alpha1_Demo.json"]) {
		t.Errorf("Path's Demo schema = %q, %v", demo, err)
	}
}
