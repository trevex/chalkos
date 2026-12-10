package ociimage_test

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/chalkos-dev/chalkos/pkg/image/imagetest"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
)

// TestPushAndRead pushes an image directory's layout and reads it back by tag: pinned to the
// manifest's digest, with its header, contract and metadata.
func TestPushAndRead(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	root := imagetest.WriteDir(t, in, nodeImage)
	out := filepath.Join(dir, "out")
	d := ocitest.Layout(t, in, out)
	img, err := ociimage.ReadLayout(out)
	if err != nil {
		t.Fatal(err)
	}
	host := ocitest.Registry(t)
	pinned, err := ociimage.Push(ctx, img, host+"/chalkos/node-metal:v1", ocitest.Source(t, host+"/chalkos/node-metal:v1"))
	if want := host + "/chalkos/node-metal@" + d.String(); err != nil || pinned != want {
		t.Fatalf("Push = %s, %v; want %s", pinned, err, want)
	}
	a, err := ociimage.Read(ctx, host+"/chalkos/node-metal:v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.Reference != pinned || a.Header.RootHash != hex.EncodeToString(root) || a.Metadata.Name != "node-metal" || a.Metadata.Tag != "v1" {
		t.Errorf("Read = %+v", a)
	}
	if want, _ := ociimage.ReadContractDir(in); !reflect.DeepEqual(a.Contract, want) {
		t.Errorf("contract = %+v, want %+v", a.Contract, want)
	}
	storeLayer, err := ociimage.Layer(img, ociimage.StoreType)
	if err != nil {
		t.Fatal(err)
	}
	wantDigest, err := storeLayer.Digest()
	if err != nil {
		t.Fatal(err)
	}
	wantSize, err := storeLayer.Size()
	if err != nil {
		t.Fatal(err)
	}
	desc, err := a.Descriptor(ociimage.StoreType)
	if err != nil || desc.Digest != wantDigest || desc.Size != wantSize {
		t.Errorf("Descriptor(StoreType) = %+v, %v; want digest %s, size %d", desc, err, wantDigest, wantSize)
	}
}

// TestReadRefuses refuses a reference without a tag, a container image, an index, an unknown
// repository, and an image whose contract's metadata.json names another root hash than its
// header.
func TestReadRefuses(t *testing.T) {
	ctx := context.Background()
	host := ocitest.Registry(t)
	ctr, _ := random.Image(64, 1)
	ctrRef, err := name.ParseReference(host + "/other/ctr:v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ctrRef, ctr); err != nil {
		t.Fatal(err)
	}
	idx, _ := random.Index(64, 1, 1)
	idxRef, err := name.ParseReference(host + "/other/idx:v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.WriteIndex(idxRef, idx); err != nil {
		t.Fatal(err)
	}
	c := ocitest.Contract()
	c.Metadata = metadataOf(strings.Repeat("ab", 32))
	other := ocitest.Header()
	other.RootHash = strings.Repeat("cd", 32)
	ocitest.Push(t, ocitest.Image(t, other, c), host+"/chalkos/other:v1")
	for ref, want := range map[string]string{
		host + "/other/ctr":        "no image reference with a registry and a tag or digest",
		host + "/other/ctr:v1":     "it is no chalkos image",
		host + "/other/idx:v1":     "not an image manifest",
		host + "/other/none:v1":    "NAME_UNKNOWN",
		host + "/chalkos/other:v1": `the contract layer's metadata.json names the root hash "abab`,
	} {
		if _, err := ociimage.Read(ctx, ref, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Read(%s) = %v, want %q", ref, err, want)
		}
	}
}

// TestReadRefusesASwappedManifest refuses a manifest whose bytes do not match the pinned digest.
func TestReadRefusesASwappedManifest(t *testing.T) {
	c := ocitest.Contract()
	other := ocitest.Header()
	other.RootHash = strings.Repeat("cd", 32)
	host, digestA := swappingRegistry(t, ocitest.Image(t, ocitest.Header(), c), ocitest.Image(t, other, c))
	pinnedRef := host + "/chalkos/x@" + digestA.String()
	if _, err := ociimage.Read(context.Background(), pinnedRef, nil); err == nil || !strings.Contains(err.Error(), "does not match requested digest") {
		t.Errorf("Read(%s) = %v, want a digest mismatch", pinnedRef, err)
	}
}

// TestReadThroughMirrors reads an image's contract by tag from the first mirror that serves it,
// after one that answers 404, below the API root the endpoint names, and reports it under the
// reference's own repository.
func TestReadThroughMirrors(t *testing.T) {
	host := ocitest.Registry(t)
	c := ocitest.Contract()
	c.Metadata = metadataOf(ocitest.Header().RootHash)
	pinned := ocitest.Push(t, ocitest.Image(t, ocitest.Header(), c), host+"/ghcr.io/example/node-metal:v3")
	_, digest, _ := strings.Cut(pinned, "@")
	empty := ocitest.Registry(t)
	a, err := ociimage.Read(t.Context(), "ghcr.io/example/node-metal:v3", []ociimage.Source{
		{Endpoint: "http://" + empty, Auth: authn.Anonymous, Insecure: true},
		{Endpoint: "http://" + host + "/v2/ghcr.io", Auth: authn.Anonymous, Insecure: true},
		{Auth: authn.Anonymous}, // ghcr.io, never reached
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "ghcr.io/example/node-metal@" + digest; a.Reference != want || a.Header != ocitest.Header() {
		t.Errorf("Read = %s, %+v; want %s", a.Reference, a.Header, want)
	}
}

// TestReadNamesTheSourcesPassedOver fails at the last source and names each mirror before it,
// and fails at once at an image a source serves but that is no chalkos image.
func TestReadNamesTheSourcesPassedOver(t *testing.T) {
	empty, other := ocitest.Registry(t), ocitest.Registry(t)
	ctr, _ := random.Image(64, 1)
	ctrRef, err := name.ParseReference(other + "/x/node-metal:v3")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ctrRef, ctr); err != nil {
		t.Fatal(err)
	}
	ref := "registry.invalid/x/node-metal:v3"
	_, err = ociimage.Read(t.Context(), ref, []ociimage.Source{
		{Endpoint: "http://" + empty, Auth: authn.Anonymous, Insecure: true},
		{Auth: authn.Anonymous},
	})
	if err == nil || !strings.Contains(err.Error(), "lookup registry.invalid") || !strings.Contains(err.Error(), ", after the mirror http://"+empty+": ") ||
		!strings.Contains(err.Error(), "NAME_UNKNOWN") {
		t.Errorf("Read = %v", err)
	}
	_, err = ociimage.Read(t.Context(), ref, []ociimage.Source{
		{Endpoint: "http://" + other, Auth: authn.Anonymous, Insecure: true},
		{Endpoint: "http://" + empty, Auth: authn.Anonymous, Insecure: true},
	})
	if err == nil || !strings.Contains(err.Error(), ref+": it is no chalkos image") || strings.Contains(err.Error(), empty) {
		t.Errorf("Read = %v, want it to stop at the container image", err)
	}
}
