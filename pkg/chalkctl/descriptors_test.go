package chalkctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// chalktestDescriptor is the descriptor of the test images' chalktest flavor: its commands and
// the operation greet, which calls echo on one node.
const chalktestDescriptor = `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest",
  "commands": {"names": ["chalktest", "ct"]},
  "operations": {"greet": {"help": "Echo a greeting on a node",
    "args": {"type": "object", "properties": {"text": {"type": "string", "description": "the greeting", "default": "hello"}}},
    "steps": [{"hook": "echo", "on": {"anyOf": "true"}, "args": {"message": "args.text"}, "output": {"name": "greeting", "type": "text"}}]}}}`

// withDescriptor writes the chalktest descriptor and the fixture's hooks into the test image's
// directory, and returns the descriptor's digest.
func withDescriptor(t *testing.T, ta *testApp) string {
	t.Helper()
	dir := filepath.Join(ta.dir, "images", "test-metal")
	hooks := hookTableOf(t)
	writeFile(t, filepath.Join(dir, orchestration.File), chalktestDescriptor)
	writeFile(t, filepath.Join(dir, hook.TableFile), hooks)
	return orchestration.Digest([]byte(chalktestDescriptor), []byte(hooks))
}

func TestCacheWritesEveryReadDescriptor(t *testing.T) {
	ta := newTestApp(t)
	ta.cacheHome = t.TempDir()
	digest := withDescriptor(t, ta)
	read := func() {
		t.Helper()
		c, err := ta.loadAt(context.Background(), ta.fleetFile)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.imageContractOf("n1"); err != nil {
			t.Fatal(err)
		}
	}
	read()
	dir := filepath.Join(ta.cacheHome, "chalkos", "descriptors", strings.Replace(digest, ":", "-", 1))
	orch, err := os.ReadFile(filepath.Join(dir, orchestration.File))
	if err != nil || string(orch) != chalktestDescriptor {
		t.Fatalf("cached orchestration.json: %v\n%s", err, orch)
	}
	if _, err := os.Stat(filepath.Join(dir, hook.TableFile)); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(filepath.Join(dir, orchestration.File))
	if err != nil {
		t.Fatal(err)
	}
	read()
	after, err := os.Stat(filepath.Join(dir, orchestration.File))
	if err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("a second read rewrote the cached descriptor: %v", err)
	}
	if b, ok := ta.descriptorCache().get(digest); !ok || b.Descriptor.Flavor != "chalktest" {
		t.Errorf("get(%s) = %v, %v", digest, b, ok)
	}
}

func TestCacheIndexesOCIImages(t *testing.T) {
	ta := newTestApp(t)
	ta.cacheHome = t.TempDir()
	digest := withDescriptor(t, ta)
	_, pinned := pushTestImage(t, filepath.Join(ta.dir, "images", "test-metal"))
	useOCIImage(t, ta, pinned)
	c, err := ta.loadAt(context.Background(), ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.imageContractOf("n1"); err != nil {
		t.Fatal(err)
	}
	_, hex, _ := strings.Cut(pinned, "@sha256:")
	data, err := os.ReadFile(filepath.Join(ta.cacheHome, "chalkos", "descriptors", "images", "sha256-"+hex))
	if err != nil || strings.TrimSpace(string(data)) != digest {
		t.Errorf("images/sha256-%s: %q, %v; want %s", hex, data, err, digest)
	}
}

func TestCacheRefusesADigestMismatch(t *testing.T) {
	ta := newTestApp(t)
	ta.cacheHome = t.TempDir()
	digest := withDescriptor(t, ta)
	cache := ta.descriptorCache()
	if err := cache.put(digest, []byte(chalktestDescriptor), []byte(hookTableOf(t))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cache.digestDir(digest), orchestration.File)
	writeFile(t, path, strings.Replace(chalktestDescriptor, "greet", "grete", 1))
	if _, ok := cache.get(digest); ok {
		t.Fatal("a descriptor that does not hash to its digest is read")
	}
	if err := cache.put(digest, []byte(chalktestDescriptor), []byte(hookTableOf(t))); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.get(digest); !ok {
		t.Error("the next put did not rewrite the descriptor")
	}
}
