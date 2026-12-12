package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cmdline")
	if exists(path) {
		t.Fatal("a missing marker counts")
	}
	if err := os.WriteFile(path, []byte("usrhash=ab\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !exists(path) {
		t.Error("the marker does not count")
	}
}
