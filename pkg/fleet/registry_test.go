package fleet

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
)

// mirrored pushes a small chalkos image to a registry of ocitest below registry.invalid, as a
// mirror holds it, and returns the registry's host and the image's canonical reference by tag and by digest.
func mirrored(t *testing.T) (host, ref, pinned string) {
	t.Helper()
	host = ocitest.Registry(t)
	root := strings.Repeat("ab", 32)
	md := `{"schemaVersion": 0, "id": "chalkos", "name": "node-metal", "platform": "metal", "rootHash": "` + root + `", "kinds": []}`
	c := ociimage.Contract{Metadata: []byte(md), Schemas: map[string][]byte{"a.json": []byte("{}")}, Definitions: map[string][]byte{"00-esp.conf": []byte("[Partition]\n")}}
	at := ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal"}, c), host+"/registry.invalid/lab/node-metal:v1")
	_, digest, _ := strings.Cut(at, "@")
	return host, "registry.invalid/lab/node-metal:v1", "registry.invalid/lab/node-metal@" + digest
}

// mirrorOf is a Mirror of registry.invalid at host's API root for it, and the Registry that lets a node
// reach host over plain HTTP.
func mirrorOf(host string) string {
	return "apiVersion: oci.chalkos.dev/v1alpha1\nkind: Mirror\nmetadata: {name: origin}\nspec: {registry: registry.invalid, endpoints: [\"http://" + host + "/v2/registry.invalid\"]}\n---\n" + insecureRegistry(host)
}

// countingReader is a Registry reader that counts its calls and reads with the keychain alone.
func countingReader(calls *atomic.Int64, err error) func() (ociimage.Reader, error) {
	return func() (ociimage.Reader, error) {
		calls.Add(1)
		return ociimage.Reader{Keychain: authn.DefaultKeychain}, err
	}
}

// TestNodeArtifactReadsThroughTheNodesMirror reads the image of a node whose config holds a Mirror
// of the image's registry from the mirror, reports it under its own registry, and calls the
// Registry reader once for two nodes.
func TestNodeArtifactReadsThroughTheNodesMirror(t *testing.T) {
	host, ref, pinned := mirrored(t)
	dir := t.TempDir()
	ociCluster(t, dir, ref, mirrorOf(host))
	var calls atomic.Int64
	docs, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{Registry: countingReader(&calls, nil)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := docs.Cluster("homelab")
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"w3", "w4"} {
		nc, err := c.Node(node)
		if err != nil {
			t.Fatal(err)
		}
		if a, err := nc.Artifact(); err != nil || a.Reference != pinned {
			t.Errorf("Artifact(%s) = %+v, %v; want %s", node, a, err, pinned)
		}
		sources, err := nc.RegistrySources(pinned)
		if err != nil || len(sources) != 2 || sources[0].Endpoint != "http://"+host+"/v2/registry.invalid" || !sources[0].Insecure || sources[1].Endpoint != "" {
			t.Errorf("RegistrySources(%s) = %+v, %v; want the mirror, then registry.invalid", node, sources, err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("the Registry reader was called %d times, want once", n)
	}
}

// TestClusterArtifactUsesTheFirstNodeOfTheImage reads a cluster-level image through the Mirror of
// the first node, by name, that runs it, and through the registry alone when no node runs it.
func TestClusterArtifactUsesTheFirstNodeOfTheImage(t *testing.T) {
	host, ref, pinned := mirrored(t)
	dir := t.TempDir()
	ociCluster(t, dir, ref, "")
	// Only w3 gets the mirror; w4, last by name, reaches registry.invalid alone.
	cluster, err := os.ReadFile(filepath.Join(dir, "chalkos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "chalkos.yaml", strings.Replace(string(cluster), "machines: {w3: {}, w4: {}}", "machines: {w3: {files: [w3.yaml]}, w4: {}}", 1))
	write(t, dir, "w3.yaml", mirrorOf(host))
	docs, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := docs.Cluster("homelab")
	if err != nil {
		t.Fatal(err)
	}
	if a, err := c.Artifact(ref); err != nil || a.Reference != pinned {
		t.Errorf("Artifact(%s) = %+v, %v; want %s", ref, a, err, pinned)
	}
	other := "registry.invalid/lab/node-gpu:v1"
	if _, err := c.Artifact(other); err == nil || !strings.Contains(err.Error(), "lookup registry.invalid") || strings.Contains(err.Error(), host) {
		t.Errorf("Artifact(%s) = %v, want an error of registry.invalid alone", other, err)
	}
}

// TestRegistryReaderErrorFallsBack reads an image when the Registry reader fails to load, with the
// default keychain, and names the reader's error when a read fails too.
func TestRegistryReaderErrorFallsBack(t *testing.T) {
	host, ref, pinned := mirrored(t)
	dir := t.TempDir()
	ociCluster(t, dir, ref, mirrorOf(host))
	var calls atomic.Int64
	docs, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{Registry: countingReader(&calls, errors.New("no secrets file"))})
	if err != nil {
		t.Fatal(err)
	}
	c, err := docs.Cluster("homelab")
	if err != nil {
		t.Fatal(err)
	}
	if a, err := c.Artifact(ref); err != nil || a.Reference != pinned {
		t.Errorf("Artifact(%s) = %+v, %v; want %s", ref, a, err, pinned)
	}
	missing := "registry.invalid/lab/node-metal:v2"
	if _, err := c.Artifact(missing); err == nil || !strings.Contains(err.Error(), "(the credentials for registries did not load: no secrets file)") {
		t.Errorf("Artifact(%s) = %v, want the reader's error named", missing, err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("the Registry reader was called %d times, want once", n)
	}
}
