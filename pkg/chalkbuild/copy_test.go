package chalkbuild

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
)

// parse is the reference s.
func parse(t *testing.T, s string) name.Reference {
	t.Helper()
	r, err := name.ParseReference(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// rawManifest is a manifest as a registry stores it: its bytes and its media type.
type rawManifest struct {
	raw       []byte
	mediaType types.MediaType
}

func (m rawManifest) RawManifest() ([]byte, error)        { return m.raw, nil }
func (m rawManifest) MediaType() (types.MediaType, error) { return m.mediaType, nil }

// manifestList pushes two Docker images, for linux/amd64 and linux/arm64, to repo on the registry
// host and a Docker manifest list of them, written with an indentation go-containerregistry
// would not write, by tag. It returns the list's bytes and digest and the images' digests.
func manifestList(t *testing.T, host, repo, tag string) (raw []byte, digest v1.Hash, children []v1.Hash) {
	t.Helper()
	var entries []string
	for _, arch := range []string{"amd64", "arm64"} {
		img, err := random.Image(64, 2)
		if err != nil {
			t.Fatal(err)
		}
		d, err := img.Digest()
		if err != nil {
			t.Fatal(err)
		}
		size, err := img.Size()
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.Write(parse(t, host+"/"+repo+"@"+d.String()), img); err != nil {
			t.Fatal(err)
		}
		children = append(children, d)
		entries = append(entries, fmt.Sprintf(`      {
         "mediaType": %q,
         "size": %d,
         "digest": %q,
         "platform": {"architecture": %q, "os": "linux"}
      }`, types.DockerManifestSchema2, size, d, arch))
	}
	raw = fmt.Appendf(nil, "{\n   \"schemaVersion\": 2,\n   \"mediaType\": %q,\n   \"manifests\": [\n%s\n   ]\n}", types.DockerManifestList, strings.Join(entries, ",\n"))
	if err := remote.Put(parse(t, host+"/"+repo+":"+tag), rawManifest{raw, types.DockerManifestList}); err != nil {
		t.Fatal(err)
	}
	digest, _, err := v1.SHA256(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return raw, digest, children
}

// checkList checks that ref names the manifest list of raw on its registry, with its bytes and
// media type, and that the registry holds each child under the list's repository as a Docker
// image.
func checkList(t *testing.T, ref string, raw []byte, children []v1.Hash) {
	t.Helper()
	r := parse(t, ref)
	desc, err := remote.Get(r)
	if err != nil {
		t.Fatalf("get %s: %v", ref, err)
	}
	if desc.MediaType != types.DockerManifestList || !bytes.Equal(desc.Manifest, raw) {
		t.Errorf("%s is a %s of %q, want the Docker manifest list %q", ref, desc.MediaType, desc.Manifest, raw)
	}
	repo := r.Context()
	for _, d := range children {
		child, err := remote.Get(repo.Digest(d.String()))
		if err != nil {
			t.Errorf("get the child %s: %v", d, err)
		} else if child.MediaType != types.DockerManifestSchema2 {
			t.Errorf("the child %s is a %s, want %s", d, child.MediaType, types.DockerManifestSchema2)
		}
	}
}

// TestCopyManifestList copies a Docker manifest list of two platforms from a registry into a
// directory and from there to another registry, where the list and its images keep their bytes,
// media types and digests. Each copy again finds the image there already.
func TestCopyManifestList(t *testing.T) {
	src, dst := ocitest.Registry(t), ocitest.Registry(t)
	raw, digest, children := manifestList(t, src, "k8s/kube-apiserver", "v1.37.3")
	ref := src + "/k8s/kube-apiserver:v1.37.3@" + digest.String()
	dir := filepath.Join(t.TempDir(), "images", "containers")

	if status, stdout, stderr := run("copy", "--to", dir, ref); status != 0 || stdout != "copied "+ref+" to "+dir+"\n" {
		t.Fatalf("copy to the directory = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	idx, err := layout.ImageIndexFromPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	im, err := idx.IndexManifest()
	if err != nil {
		t.Fatal(err)
	}
	if len(im.Manifests) != 1 {
		t.Fatalf("index.json holds %d entries, want 1", len(im.Manifests))
	}
	if d := im.Manifests[0]; d.MediaType != types.DockerManifestList || d.Digest != digest || d.Annotations[nameAnnotation] != src+"/k8s/kube-apiserver:v1.37.3" || d.Annotations[tagAnnotation] != "v1.37.3" {
		t.Errorf("index.json's entry = %+v", d)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "blobs", "sha256", digest.Hex)); err != nil || !bytes.Equal(got, raw) {
		t.Errorf("the list's blob = %q, %v; want %q", got, err, raw)
	}
	if status, stdout, stderr := run("copy", "--to", dir, ref); status != 0 || stdout != dir+" holds "+ref+" already\n" {
		t.Errorf("copy to the directory again = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	// The directory serves the list under the name of the registry the cluster files pin.
	pinned := "registry.k8s.io/kube-apiserver:v1.37.3@" + digest.String()
	if status, stdout, stderr := run("copy", "--from", dir, "--to", dst, pinned); status != 0 || stdout != "copied "+pinned+" to "+dst+"\n" {
		t.Fatalf("copy to the registry = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	checkList(t, dst+"/registry.k8s.io/kube-apiserver:v1.37.3", raw, children)
	if status, stdout, stderr := run("copy", "--from", dir, "--to", dst, pinned); status != 0 || stdout != dst+" holds "+pinned+" already\n" {
		t.Errorf("copy to the registry again = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

// TestCopyToIPv6Registries copies from a directory to two registries at IPv6 literals over TLS,
// verified by --ca and presenting the certificate of --client-file, with the references of a
// --refs file, one by digest alone.
func TestCopyToIPv6Registries(t *testing.T) {
	dir := t.TempDir()
	src := ocitest.Registry(t)
	raw, digest, children := manifestList(t, src, "k8s/pause", "3.10")
	images := filepath.Join(dir, "images")
	if status, _, stderr := run("copy", "--to", images, src+"/k8s/pause@"+digest.String()); status != 0 {
		t.Fatalf("copy to the directory = %d, stderr %q", status, stderr)
	}
	ca, caFile, clientFile := ocitest.ClusterCAFiles(t, dir)
	backend1, backend2 := ocitest.Registry(t), ocitest.Registry(t)
	host1, _, clients1 := ocitest.TLSRegistryOn(t, ca, backend1, "[::1]:0")
	host2, _, clients2 := ocitest.TLSRegistryOn(t, ca, backend2, "[::1]:0")
	if !strings.HasPrefix(host1, "[::1]:") {
		t.Fatalf("the registry's host is %s, not at an IPv6 literal", host1)
	}
	tagged, byDigest := "registry.k8s.io/pause:3.10@"+digest.String(), "registry.k8s.io/pause@"+digest.String()
	refs := filepath.Join(dir, "refs.txt")
	if err := os.WriteFile(refs, []byte("# the pod sandbox\n"+tagged+"\n\n"+byDigest+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr := run("copy", "--from", images, "--refs", refs, "--ca", caFile, "--client-file", clientFile, "--to", host1, "--to", host2)
	want := "copied " + tagged + " to " + host1 + "\ncopied " + tagged + " to " + host2 + "\n" +
		host1 + " holds " + byDigest + " already\n" + host2 + " holds " + byDigest + " already\n"
	if status != 0 || stdout != want {
		t.Fatalf("copy = %d, stdout %q, stderr %q; want stdout %q", status, stdout, stderr, want)
	}
	for _, backend := range []string{backend1, backend2} {
		checkList(t, backend+"/registry.k8s.io/pause:3.10", raw, children)
	}
	for _, clients := range []interface{ Load(any) (any, bool) }{clients1, clients2} {
		if _, ok := clients.Load("admin"); !ok {
			t.Error("a registry saw no client certificate of admin")
		}
	}

	// Without the client file the registry answers nothing, and copy says which copies failed.
	status, _, stderr = run("copy", "--from", images, "--ca", caFile, "--to", host1, "--to", host2, tagged)
	if status != 1 || !strings.Contains(stderr, "certificate required") || !strings.Contains(stderr, "2 of 2 copies failed") {
		t.Errorf("copy without a client file = %d, stderr %q", status, stderr)
	}
}

// TestCopyRefusesTags refuses a reference without a digest, copies the others and fails, and
// with --allow-tags copies what the tag names and prints its digest.
func TestCopyRefusesTags(t *testing.T) {
	src := ocitest.Registry(t)
	_, digest, _ := manifestList(t, src, "library/busybox", "1.37.0")
	dir := filepath.Join(t.TempDir(), "images")
	tag := src + "/library/busybox:1.37.0"

	status, stdout, stderr := run("copy", "--to", dir, tag, tag+"@"+digest.String())
	if status != 1 || stdout != "copied "+tag+"@"+digest.String()+" to "+dir+"\n" || !strings.Contains(stderr, tag+" names no digest") || !strings.Contains(stderr, "1 of 2 copies failed") {
		t.Errorf("copy of a tag = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	status, stdout, stderr = run("copy", "--allow-tags", "--to", dir, tag)
	if want := "resolved " + tag + " to " + tag + "@" + digest.String() + "\n" + dir + " holds " + tag + "@" + digest.String() + " already\n"; status != 0 || stdout != want {
		t.Errorf("copy --allow-tags = %d, stdout %q, stderr %q; want %q", status, stdout, stderr, want)
	}
}

// TestCopyArguments refuses a copy without references or without --to as a usage error.
func TestCopyArguments(t *testing.T) {
	for name, args := range map[string][]string{
		"no reference": {"copy", "--to", "images"},
		"no --to":      {"copy", "registry.k8s.io/pause:3.10@sha256:" + strings.Repeat("0", 64)},
	} {
		t.Run(name, func(t *testing.T) {
			if status, _, stderr := run(args...); status != 2 {
				t.Errorf("copy = %d, stderr %q", status, stderr)
			}
		})
	}
}

// TestDestinations tells registry hosts from directories, and maps references below a registry
// host as a cluster registry serves them.
func TestDestinations(t *testing.T) {
	for to, want := range map[string]bool{
		"[fdc8:a1b2:c3d4:ff::11]:5000": true,
		"192.168.1.11:5000":            true,
		"registry.lan":                 true,
		"localhost":                    true,
		"images/containers":            false,
		"images":                       false,
		"./registry.lan":               false,
	} {
		if got := isRegistry(to); got != want {
			t.Errorf("isRegistry(%q) = %v, want %v", to, got, want)
		}
	}
	for ref, want := range map[string]string{
		"docker.io/library/busybox:1.37.0@sha256:" + strings.Repeat("a", 64):   "[::1]:5000/docker.io/library/busybox:1.37.0",
		"registry.k8s.io/pause@sha256:" + strings.Repeat("b", 64):              "[::1]:5000/registry.k8s.io/pause@sha256:" + strings.Repeat("b", 64),
		"ghcr.io/flannel-io/flannel:v0.27.0@sha256:" + strings.Repeat("c", 64): "[::1]:5000/ghcr.io/flannel-io/flannel:v0.27.0",
	} {
		r, err := parseImageRef(ref)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := r.on("[::1]:5000"); err != nil || got.String() != want {
			t.Errorf("%s on [::1]:5000 = %v, %v; want %s", ref, got, err, want)
		}
	}
}
