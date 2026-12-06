package chalkctl

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
)

// descriptorCache keeps the descriptors chalkctl read, by digest, so help and completion know a
// fleet's flavor commands without reading its images again: offline, or with a registry down.
// Each descriptor's directory holds its orchestration.json and hooks.json; images/ maps an image
// to the digest of its descriptor. A cache without a directory keeps nothing.
type descriptorCache struct{ dir string }

// descriptorCache is the cache under $XDG_CACHE_HOME, else ~/.cache: chalkos/descriptors.
func (a *app) descriptorCache() descriptorCache {
	if a.cacheHome == "" {
		return descriptorCache{}
	}
	return descriptorCache{dir: filepath.Join(a.cacheHome, "chalkos", "descriptors")}
}

// digestDir is the directory of a descriptor's digest, as sha256-<hex>.
func (c descriptorCache) digestDir(digest string) string {
	return filepath.Join(c.dir, strings.ReplaceAll(digest, ":", "-"))
}

// put keeps a descriptor's files under its digest, once.
func (c descriptorCache) put(digest string, orch, hooks []byte) error {
	if c.dir == "" || digest == "" {
		return nil
	}
	if _, ok := c.get(digest); ok {
		return nil
	}
	dir := c.digestDir(digest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, data := range map[string][]byte{orchestration.File: orch, hook.TableFile: hooks} {
		if err := atomicfile.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// get is the descriptor of the digest, false when the cache lacks it or its files do not hash to
// the digest.
func (c descriptorCache) get(digest string) (*orchestration.Bundle, bool) {
	if c.dir == "" || digest == "" {
		return nil, false
	}
	dir := c.digestDir(digest)
	orch, err := readOptional(filepath.Join(dir, orchestration.File))
	if err != nil {
		return nil, false
	}
	hooks, err := readOptional(filepath.Join(dir, hook.TableFile))
	if err != nil || orchestration.Digest(orch, hooks) != digest {
		return nil, false
	}
	b, err := orchestration.Load(orch, hooks)
	return b, err == nil && b != nil
}

// putImage records the digest of the descriptor of the image key names.
func (c descriptorCache) putImage(key, digest string) error {
	if c.dir == "" || digest == "" {
		return nil
	}
	if old, ok := c.image(key); ok && old == digest {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(c.dir, "images"), 0o755); err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(c.dir, "images", key), []byte(digest+"\n"), 0o644)
}

// image is the digest of the descriptor of the image key names, as putImage recorded it.
func (c descriptorCache) image(key string) (string, bool) {
	if c.dir == "" {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(c.dir, "images", key))
	if err != nil {
		return "", false
	}
	digest := strings.TrimSpace(string(data))
	return digest, digest != ""
}

// remember keeps the descriptor of the contract of the image src names, or that it has none.
func (c descriptorCache) remember(src fleet.ImageSource, ct sdk.Contract) {
	if ct.DescriptorDigest == "" {
		_ = c.putImage(imageKey(src), noDescriptor)
		return
	}
	// The cache only saves reading images again; a cache that cannot be written is no error.
	if c.put(ct.DescriptorDigest, ct.Orchestration, ct.Hooks) == nil {
		_ = c.putImage(imageKey(src), ct.DescriptorDigest)
	}
}

// imageKey is the name of the image src names in the cache's images/: sha256-<hex> of the digest
// an OCI reference pins, else ref- or dir- and the SHA-256 of the reference or the directory.
func imageKey(src fleet.ImageSource) string {
	if src.OCI != "" {
		if _, digest, ok := strings.Cut(src.OCI, "@sha256:"); ok {
			return "sha256-" + digest
		}
		return "ref-" + hexSum(src.OCI)
	}
	return "dir-" + hexSum(src.Directory)
}

// hexSum is the SHA-256 of s in hex.
func hexSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// readOptional reads a file, nil when it does not exist.
func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}
