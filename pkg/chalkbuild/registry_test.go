package chalkbuild

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/image/imagetest"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
)

// builtImage is an image directory of a test image, as nix build makes it.
func builtImage(t *testing.T) string {
	t.Helper()
	built := filepath.Join(t.TempDir(), "built")
	imagetest.WriteDir(t, built, imagetest.Image{Name: "test-metal", Platform: "metal", Seed: "a"})
	imagetest.WriteDefinitions(t, built)
	return built
}

// TestPull pulls an image by tag into an image directory and prints the digest it resolved the
// tag to, then again, which leaves the directory as it is and says so.
func TestPull(t *testing.T) {
	ref := ocitest.Registry(t) + "/lab/test-metal:v1"
	pinned := ocitest.PushDirectory(t, builtImage(t), ref)
	out := filepath.Join(t.TempDir(), "images", "pulled")

	if status, stdout, stderr := run("pull", ref, out); status != 0 || stdout != "pulled "+ref+" as "+pinned+" into "+out+"\n" {
		t.Fatalf("pull = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if _, closeImage, err := ociimage.FromDirectory(context.Background(), out); err != nil {
		t.Errorf("the pulled directory: %v", err)
	} else {
		closeImage()
	}
	if status, stdout, stderr := run("pull", pinned, out); status != 0 || stdout != out+" holds "+pinned+" already; nothing pulled\n" {
		t.Errorf("pull again = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

// writeCA writes the certificate of a new CA as PEM into dir and returns its path.
func writeCA(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "other-ca.pem")
	if err := os.WriteFile(path, []byte(ocitest.CA(t).Certificate), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestPushAndPullWithClientCertificate pushes a layout to a registry of a private CA that answers
// only clients of that CA, verifying it by --ca and presenting the certificate of --client-file,
// and pulls it back as a layout and as an image directory. Without the client file, or with
// another CA, push and pull fail. The client file's cluster CA verifies the registry without
// --ca, as for a cluster's own registry.
func TestPushAndPullWithClientCertificate(t *testing.T) {
	dir := t.TempDir()
	ca, caFile, clientFile := ocitest.ClusterCAFiles(t, dir)
	host, _, clients := ocitest.TLSRegistry(t, ca, ocitest.Registry(t))
	otherCA := writeCA(t, dir)
	layout := filepath.Join(dir, "oci")
	d := ocitest.Layout(t, builtImage(t), layout)
	ref := host + "/ghcr.io/example/test-metal:v1"
	pinned := host + "/ghcr.io/example/test-metal@" + d.String()

	if status, stdout, stderr := run("push", "--ca", caFile, "--client-file", clientFile, layout, ref); status != 0 || stdout != pinned+"\n" {
		t.Fatalf("push = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if _, ok := clients.Load("admin"); !ok {
		t.Error("the registry saw no client certificate of admin")
	}
	pulledLayout := filepath.Join(dir, "pulled-oci")
	if status, stdout, stderr := run("pull", "--layout", "--ca", caFile, "--client-file", clientFile, ref, pulledLayout); status != 0 || stdout != "pulled "+ref+" as "+pinned+" into "+pulledLayout+"\n" {
		t.Errorf("pull --layout = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	pulled := filepath.Join(dir, "pulled")
	if status, _, stderr := run("pull", "--ca", caFile, "--client-file", clientFile, pinned, pulled); status != 0 {
		t.Errorf("pull = %d, stderr %q", status, stderr)
	}

	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"without a client file": {[]string{"--ca", caFile}, "certificate required"},
		"with another CA":       {[]string{"--ca", otherCA, "--client-file", clientFile}, "certificate signed by unknown authority"},
	} {
		t.Run(name, func(t *testing.T) {
			if status, _, stderr := run(append(append([]string{"push"}, tc.args...), layout, host+"/ghcr.io/example/test-metal:v2")...); status != 1 || !strings.Contains(stderr, tc.want) {
				t.Errorf("push = %d, stderr %q; want %q", status, stderr, tc.want)
			}
			out := filepath.Join(t.TempDir(), "pulled")
			if status, _, stderr := run(append(append([]string{"pull"}, tc.args...), ref, out)...); status != 1 || !strings.Contains(stderr, tc.want) {
				t.Errorf("pull = %d, stderr %q; want %q", status, stderr, tc.want)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Errorf("a failed pull left %s: %v", out, err)
			}
		})
	}

	t.Run("by the client file's cluster CA", func(t *testing.T) {
		clients.Clear()
		ref := host + "/ghcr.io/example/test-metal:v3"
		pinned := host + "/ghcr.io/example/test-metal@" + d.String()
		if status, stdout, stderr := run("push", "--client-file", clientFile, layout, ref); status != 0 || stdout != pinned+"\n" {
			t.Fatalf("push = %d, stdout %q, stderr %q", status, stdout, stderr)
		}
		if _, ok := clients.Load("admin"); !ok {
			t.Error("the registry saw no client certificate of admin")
		}
		out := filepath.Join(t.TempDir(), "pulled")
		if status, stdout, stderr := run("pull", "--client-file", clientFile, ref, out); status != 0 || stdout != "pulled "+ref+" as "+pinned+" into "+out+"\n" {
			t.Errorf("pull = %d, stdout %q, stderr %q", status, stdout, stderr)
		}
	})
}

// TestRegistryRefusesBadFiles names the flag of a CA file without certificates and of a client
// file that does not exist.
func TestRegistryRefusesBadFiles(t *testing.T) {
	dir := t.TempDir()
	notPEM := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(notPEM, []byte("no certificate"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		reg  Registry
		want string
	}{
		"a CA file without certificates": {Registry{CA: notPEM}, "--ca " + notPEM},
		"a missing client file":          {Registry{ClientFile: filepath.Join(dir, "missing.json")}, "--client-file"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := tc.reg.Source("registry.example/lab/node:v1"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Source = %v, want an error naming %q", err, tc.want)
			}
		})
	}
}
