// Package schematest loads fixture schemas in tests. The fixtures are embedded, so the tests of
// any module that imports chalkos can use them.
package schematest

import (
	"embed"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/schema"
)

//go:embed fixtures
var fixtures embed.FS

// The fixture schema directories, relative to the package's fixtures directory.
const (
	// Builtin holds the schemas of the built-in kinds.
	Builtin = "builtin"
	// Networkd holds those of networkd's Network and NetDev.
	Networkd = "networkd"
	// Image holds that of the Demo extension kind, whose token is a secretRef.
	Image = "image/schemas"
)

// Path is the path of a copy of rel, a fixture file or directory, in a temporary directory.
func Path(t testing.TB, rel string) string {
	t.Helper()
	src := path.Join("fixtures", filepath.ToSlash(rel))
	dst := filepath.Join(t.TempDir(), path.Base(src))
	if err := copyFixture(src, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

// copyFixture writes the fixture file or directory src to dst.
func copyFixture(src, dst string) error {
	info, err := fs.Stat(fixtures, src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		sub, err := fs.Sub(fixtures, src)
		if err != nil {
			return err
		}
		return os.CopyFS(dst, sub)
	}
	data, err := fixtures.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

// Files are the .json files of the fixture directories by name, as an image's schemas/ holds
// them.
func Files(t testing.TB, dirs ...string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, dir := range dirs {
		dir = path.Join("fixtures", dir)
		entries, err := fixtures.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			data, err := fixtures.ReadFile(path.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			files[e.Name()] = data
		}
	}
	return files
}

// Load compiles the schemas of the fixture directories.
func Load(t testing.TB, dirs ...string) *schema.Schemas {
	t.Helper()
	s, err := schema.LoadFiles(Files(t, dirs...))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Copy writes the schemas of the fixture directories into dst.
func Copy(t testing.TB, dst string, dirs ...string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range Files(t, dirs...) {
		if err := os.WriteFile(filepath.Join(dst, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
