package chalkctl

import (
	"context"
	"crypto/x509"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
)

// TestValidateReadsThroughTheClusterRegistry validates a cluster whose image is reachable only
// through a TLS mirror that answers a certificate of the cluster's CA alone: validate verifies it by
// the cluster CA of the context's client file and presents its certificate. Without a client file it
// reads with the keychain alone and cannot verify the mirror.
func TestValidateReadsThroughTheClusterRegistry(t *testing.T) {
	ta := newTestApp(t)
	plain := ocitest.Registry(t)
	mirror, _, clients := ocitest.TLSRegistry(t, ta.secrets.CA.Current.CertKey(), plain)
	ref := "registry.invalid/lab/test-metal:v1"
	pushTo(t, filepath.Join(ta.dir, "images", "test-metal"), plain+"/"+ref)
	useOCIImage(t, ta, ref)
	writeFile(t, filepath.Join(ta.dir, "registry.yaml"), `apiVersion: oci.chalkos.dev/v1alpha1
kind: Mirror
metadata: {name: origin}
spec: {registry: registry.invalid, endpoints: ["https://`+mirror+`/v2/registry.invalid"]}
---
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: cluster-registry}
spec: {host: "`+mirror+`", ca: cluster, clientCertificate: cluster}
`)
	bob := filepath.Join(ta.dir, "bob.json")
	if err := ta.run(context.Background(), []string{"client", "new", "--name", "bob", "--role", "reader", "--out", bob}); err != nil {
		t.Fatal(err)
	}
	ta.setContext(t, "lab", contexts.Context{Client: bob})
	if err := ta.run(context.Background(), []string{"validate", "--file", ta.fleetFile}); err != nil {
		t.Fatalf("%v\n%s", err, ta.stdout)
	}
	if want := "n1: valid for the image test-metal at registry.invalid/lab/test-metal@sha256:"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout = %q, want %q", ta.stdout, want)
	}
	if _, ok := clients.Load("bob"); !ok {
		t.Error("validate did not present the client file's certificate to the mirror")
	}

	ta.setContext(t, "lab", contexts.Context{})
	ta.stdout.Reset()
	err := ta.run(context.Background(), []string{"validate", "--file", ta.fleetFile})
	if err == nil || !strings.Contains(err.Error(), "after the mirror https://"+mirror+"/v2/registry.invalid: ") ||
		!strings.Contains(err.Error(), "certificate signed by unknown authority") {
		t.Errorf("validate without a client file = %v", err)
	}
}

// TestRegistryReaderOfTheSecretsFile reads as the admin certificate chalkctl issues from the
// secrets file of a command that takes --secrets, verifying by the secrets' cluster CAs.
func TestRegistryReaderOfTheSecretsFile(t *testing.T) {
	ta := newTestApp(t)
	cmd, _, err := newCommand(ta.app).Find([]string{"upgrade"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set("secrets", filepath.Join(ta.dir, "secrets.json")); err != nil {
		t.Fatal(err)
	}
	r, err := ta.app.registryReader(t.Context(), cmd)
	if err != nil || r.Keychain == nil || r.ClusterCAs == nil || r.Certificate == nil {
		t.Fatalf("registryReader = %+v, %v", r, err)
	}
	cert, err := r.Certificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: r.ClusterCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil || leaf.Subject.CommonName != "chalkctl" {
		t.Errorf("the certificate of %s: %v", leaf.Subject, err)
	}
}
