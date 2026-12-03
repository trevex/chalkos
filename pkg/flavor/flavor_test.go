package flavor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The file names the flavor; a missing file is a plain image; an empty file, two lines or a
// name with a slash is refused.
func TestRead(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if got, err := Read(filepath.Join(dir, "missing")); err != nil || got != None {
		t.Errorf("a missing file reads %q, %v; want a plain image", got, err)
	}
	if got, err := Read(write("k", "kubernetes\n")); err != nil || got != Kubernetes {
		t.Errorf("read %q, %v; want %q", got, err, Kubernetes)
	}
	for name, content := range map[string]string{"empty": "", "two": "kubernetes\nrouter\n", "slash": "a/b\n"} {
		if _, err := Read(write(name, content)); err == nil || !strings.Contains(err.Error(), "names no flavor") {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
	}
}
