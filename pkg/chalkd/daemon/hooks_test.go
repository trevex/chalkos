package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An image without hooks.json has no table; one whose table does not parse stops chalkd.
func TestLoadHookTable(t *testing.T) {
	dir := t.TempDir()
	if table, err := loadHookTable(filepath.Join(dir, "hooks.json")); table != nil || err != nil {
		t.Errorf("without a table: %v, %v", table, err)
	}
	path := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(path, []byte(`{"apiVersion": "hooks.chalkos.dev/v2"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadHookTable(path); err == nil || !strings.Contains(err.Error(), "this chalkd reads hooks.chalkos.dev/v1") {
		t.Errorf("a table of another version: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"apiVersion": "hooks.chalkos.dev/v1", "flavor": "acmedb", "hooks": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if table, err := loadHookTable(path); err != nil || table.Flavor != "acmedb" {
		t.Errorf("a table: %v, %v", table, err)
	}
}
