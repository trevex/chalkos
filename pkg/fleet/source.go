package fleet

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/config"
)

// Source reads the config files that cluster files name in files. Its methods are called from
// several goroutines at once, as Cluster.Node runs for nodes side by side, so they must be safe for
// concurrent use.
type Source interface {
	// Resolve gives a path or glob of files as written in the document held by from, in the form
	// Expand takes.
	Resolve(from, pattern string) string
	// Expand lists the files of resolved paths and globs, each naming one at least, once each in
	// the order first named.
	Expand(patterns []string) ([]string, error)
	// Read parses a file's config documents.
	Read(name string) ([]config.Document, error)
}

// fileSource reads config files from the file system, their paths relative to the file that names
// them. Its messages name paths relative to dir where they are below it.
type fileSource struct {
	dir string
}

// Resolve resolves a path or glob against the directory of the file from. The directory joins it
// escaped, so that a directory such as lab[1] stays a literal part of the glob; a glob written
// absolute stays as written.
func (f fileSource) Resolve(from, pattern string) string {
	return absolute(escapeGlob(filepath.Dir(from)), pattern)
}

// Expand lists the files of paths and globs. A glob skips the directories it matches; a path that
// names a directory alone is refused.
func (f fileSource) Expand(patterns []string) ([]string, error) {
	var files []string
	seen := map[string]bool{}
	for _, p := range patterns {
		matches, err := filepath.Glob(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rel(f.dir, p), err)
		}
		var named, dirs []string
		for _, m := range matches {
			// A glob matches a link whose target is gone as well.
			info, err := os.Stat(m)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", rel(f.dir, p), err)
			}
			if info.IsDir() {
				dirs = append(dirs, m)
				continue
			}
			named = append(named, m)
		}
		if len(named) == 0 {
			if len(dirs) > 0 {
				return nil, fmt.Errorf("%s names only the directory %s; name its files, such as %s", rel(f.dir, p), rel(f.dir, dirs[0]), filepath.Join(rel(f.dir, dirs[0]), "*.yaml"))
			}
			return nil, fmt.Errorf("%s names no file", rel(f.dir, p))
		}
		for _, n := range named {
			if !seen[n] {
				seen[n] = true
				files = append(files, n)
			}
		}
	}
	return files, nil
}

// Read parses the config file at name. It refuses a cluster file, which starts with the guard.
func (f fileSource) Read(name string) ([]config.Document, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if startsWithGuard(data) {
		return nil, fmt.Errorf("%s starts with %s, which marks cluster files; files names config files", rel(f.dir, name), guardDirective)
	}
	docs, err := config.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel(f.dir, name), err)
	}
	return docs, nil
}

// rel is a path or glob as messages name it: relative to dir where it is below it.
func rel(dir, p string) string {
	for _, d := range []string{dir, escapeGlob(dir)} {
		if r, err := filepath.Rel(d, p); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return p
}
