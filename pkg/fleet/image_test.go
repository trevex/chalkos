package fleet

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
)

// imagesCluster is cluster files whose pools name each image: an image directory relative to
// the Cluster's file, one above it, and one absolute.
const imagesCluster = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: homelab}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
    node-gpu: {source: {directory: ../builds/./node-gpu}}
    node-kvm: {source: {directory: /srv/images/../images/node-kvm}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: kvm}
spec: {clusterRef: {name: homelab}, imageName: node-kvm, machines: {cp1: {}}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: gpu}
spec: {clusterRef: {name: homelab}, imageName: node-gpu, machines: {w1: {}, w2: {}}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: metal}
spec: {clusterRef: {name: homelab}, imageName: node-metal, machines: {w3: {}}}
`

// TestImage gives a node its pool's image, with the directory its Cluster names for it: a relative
// one against the Cluster's directory, an absolute one as written.
func TestImage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lab")
	write(t, dir, "chalkos.yaml", imagesCluster)
	c := homelabCluster(t, dir)
	for node, want := range map[string]struct{ name, dir string }{
		"cp1": {"node-kvm", "/srv/images/node-kvm"},
		"w1":  {"node-gpu", filepath.Join(filepath.Dir(dir), "builds", "node-gpu")},
		"w2":  {"node-gpu", filepath.Join(filepath.Dir(dir), "builds", "node-gpu")},
		"w3":  {"node-metal", filepath.Join(dir, "images", "node-metal")},
	} {
		nc, err := c.Node(node)
		if err != nil || nc.ImageName != want.name || nc.ImageDir != want.dir || nc.ImageOCI != "" {
			t.Errorf("image of %s = %+v, %v; want %s, %s", node, nc, err, want.name, want.dir)
		}
	}
}

// TestLoadRefusesImages refuses an image without a source, of two sources, of a reference that
// names no registry or no tag, and of a name in caps.
func TestLoadRefusesImages(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"an image without a directory": {"node-metal: {source: {directory: images/node-metal}}", "node-metal: {source: {}}",
			"directory"},
		"an image of two sources": {"node-metal: {source: {directory: images/node-metal}}", "node-metal: {source: {directory: images/node-metal, oci: registry.example/lab/node-metal:v1}}",
			"the image node-metal names both directory and oci as its source; name exactly one"},
		"an OCI reference without a tag": {"node-metal: {source: {directory: images/node-metal}}", "node-metal: {source: {oci: registry.example/lab/node-metal}}",
			"is no image reference with a registry and a tag or digest"},
		"an OCI reference without a registry": {"node-metal: {source: {directory: images/node-metal}}", "node-metal: {source: {oci: \"lab/node-metal:v1\"}}",
			"is no image reference with a registry and a tag or digest"},
		"an image name in caps": {"    node-metal: {source:", "    Node-metal: {source:", "Node-metal"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if !strings.Contains(imagesCluster, tc.old) {
				t.Fatalf("the documents hold no %q", tc.old)
			}
			write(t, dir, "chalkos.yaml", strings.Replace(imagesCluster, tc.old, tc.new, 1))
			if _, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load = %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

// insecureRegistry is a Registry document that lets a node reach host, a registry of ocitest, over
// plain HTTP.
func insecureRegistry(host string) string {
	return "apiVersion: oci.chalkos.dev/v1alpha1\nkind: Registry\nmetadata: {name: lab}\nspec: {host: \"" + host + "\", insecure: true}\n"
}

// ociCluster is imagesCluster with the image node-metal at ref, on the nodes w3 and w4, whose
// config holds the documents of registries.yaml, which it writes into dir.
func ociCluster(t *testing.T, dir, ref, registries string) {
	t.Helper()
	docs := strings.Replace(imagesCluster, "node-metal: {source: {directory: images/node-metal}}", `node-metal: {source: {oci: "`+ref+`"}}`, 1)
	docs = strings.Replace(docs, "machines: {w3: {}}", "machines: {w3: {}, w4: {}}", 1)
	docs = strings.Replace(docs, "spec:\n  images:", "spec:\n  files: [registries.yaml]\n  images:", 1)
	write(t, dir, "chalkos.yaml", docs)
	write(t, dir, "registries.yaml", registries)
}

// TestOCIImageReadOnce reads an image in a registry once for all the nodes that run it: the first
// resolves its tag to its manifest's digest, and the others take what it read.
func TestOCIImageReadOnce(t *testing.T) {
	host, manifests := ocitest.CountingRegistry(t)
	ref := host + "/lab/node-metal:v1"
	root := strings.Repeat("ab", 32)
	md := `{"schemaVersion": 0, "id": "chalkos", "name": "node-metal", "platform": "metal", "rootHash": "` + root + `", "kinds": []}`
	c := ociimage.Contract{Metadata: []byte(md), Schemas: map[string][]byte{"a.json": []byte("{}")}, Definitions: map[string][]byte{"00-esp.conf": []byte("[Partition]\n")}}
	pinned := ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal"}, c), ref)
	manifests.Store(0)
	dir := t.TempDir()
	ociCluster(t, dir, ref, insecureRegistry(host))
	loaded := homelabCluster(t, dir)
	for _, node := range []string{"w3", "w4"} {
		nc, err := loaded.Node(node)
		if err != nil {
			t.Fatal(err)
		}
		if nc.ImageOCI != ref || nc.ImageDir != "" {
			t.Errorf("%s runs %q from %q", node, nc.ImageOCI, nc.ImageDir)
		}
		got, err := nc.Resolve()
		if err != nil || got.Platform != "metal" || got.Name != "node-metal" || got.RootHash != root {
			t.Errorf("Resolve(%s) = %+v, %v", node, got, err)
		}
		if a, err := nc.Artifact(); err != nil || a.Reference != pinned {
			t.Errorf("Artifact(%s) = %+v, %v; want %s", node, a, err, pinned)
		}
	}
	if n := manifests.Load(); n != 1 {
		t.Errorf("the registry answered %d manifest requests, want 1", n)
	}
}

// TestOCIImageReadFromSources reads an image through the sources Options.Sources gives, in place
// of the documents': the registry is reached over plain HTTP, which no Registry document allows.
func TestOCIImageReadFromSources(t *testing.T) {
	host := ocitest.Registry(t)
	ref := host + "/lab/node-metal:v1"
	root := strings.Repeat("ab", 32)
	md := `{"schemaVersion": 0, "id": "chalkos", "name": "node-metal", "platform": "metal", "rootHash": "` + root + `", "kinds": []}`
	c := ociimage.Contract{Metadata: []byte(md), Schemas: map[string][]byte{"a.json": []byte("{}")}, Definitions: map[string][]byte{"00-esp.conf": []byte("[Partition]\n")}}
	pinned := ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal"}, c), ref)
	dir := t.TempDir()
	ociCluster(t, dir, ref, "")
	for name, opts := range map[string]Options{
		"the documents": {},
		"the sources":   {Sources: func(ref string) ([]ociimage.Source, error) { return []ociimage.Source{ocitest.Source(t, ref)}, nil }},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), opts)
			if err != nil {
				t.Fatal(err)
			}
			loaded, _ := s.Cluster("homelab")
			nc, err := loaded.Node("w3")
			if err != nil {
				t.Fatal(err)
			}
			a, err := nc.Artifact()
			if opts.Sources == nil {
				if err == nil || !strings.Contains(err.Error(), "plain HTTP") {
					t.Errorf("Artifact = %v, want plain HTTP refused", err)
				}
				return
			}
			if err != nil || a.Reference != pinned {
				t.Errorf("Artifact = %+v, %v; want %s", a, err, pinned)
			}
		})
	}
}

// TestOCIImageReadFailsOnce reads a reference the registry does not have once for all the nodes
// that run it, and gives each the error.
func TestOCIImageReadFailsOnce(t *testing.T) {
	host, manifests := ocitest.CountingRegistry(t)
	ref := host + "/lab/node-metal:v1"
	dir := t.TempDir()
	ociCluster(t, dir, ref, insecureRegistry(host))
	loaded := homelabCluster(t, dir)
	for _, node := range []string{"w3", "w4"} {
		nc, err := loaded.Node(node)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := nc.Resolve(); err == nil || !strings.Contains(err.Error(), "the image node-metal of node "+node+": ") {
			t.Errorf("Resolve(%s) = %v", node, err)
		}
	}
	if n := manifests.Load(); n != 1 {
		t.Errorf("the registry answered %d manifest requests, want 1", n)
	}
}

// stalledRegistry accepts connections and never answers them, until the test ends, and returns
// its host.
func stalledRegistry(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	conns := make(chan net.Conn, 16)
	t.Cleanup(func() {
		l.Close()
		for {
			select {
			case c := <-conns:
				c.Close()
			default:
				return
			}
		}
	})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			select {
			case conns <- c:
			default:
				c.Close()
			}
		}
	}()
	return l.Addr().String()
}

// TestOCIImageReadEnds ends a read of a registry that never answers when the command's context
// ends, and else after the read timeout.
func TestOCIImageReadEnds(t *testing.T) {
	for name, cancelled := range map[string]bool{"cancelled": true, "timed out": false} {
		t.Run(name, func(t *testing.T) {
			ref := stalledRegistry(t) + "/lab/node-metal:v1"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := &Documents{ctx: ctx}
			if cancelled {
				time.AfterFunc(100*time.Millisecond, cancel)
			} else {
				defer func(d time.Duration) { readTimeout = d }(readTimeout)
				readTimeout = 100 * time.Millisecond
			}
			done := make(chan error, 1)
			go func() {
				_, err := s.artifact(ref, nil)
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("Artifact read an image from a registry that never answers")
				}
				if !cancelled && !strings.Contains(err.Error(), "did not answer within 100ms") {
					t.Errorf("Artifact = %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Artifact still waits for a registry that never answers")
			}
		})
	}
}
