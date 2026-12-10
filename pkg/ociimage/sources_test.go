package ociimage_test

import (
	"crypto/tls"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// registries are the Registry and Mirror documents of text, with the passwords of its Secrets.
func registries(t *testing.T, text string) config.Registries {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	regs, err := config.RegistriesOf(docs, config.Documents(docs).Secrets().Lookup)
	if err != nil {
		t.Fatal(err)
	}
	return regs
}

// sourcesEqual compares sources field by field: Certificate by whether it is set, as funcs never
// compare equal, and RootCAs by their certificates.
func sourcesEqual(a, b []ociimage.Source) bool {
	return len(a) == len(b) && func() bool {
		for i := range a {
			x, y := a[i], b[i]
			if (x.Certificate == nil) != (y.Certificate == nil) || (x.RootCAs == nil) != (y.RootCAs == nil) ||
				x.RootCAs != nil && !x.RootCAs.Equal(y.RootCAs) {
				return false
			}
			x.Certificate, y.Certificate, x.RootCAs, y.RootCAs = nil, nil, nil, nil
			if !reflect.DeepEqual(x, y) {
				return false
			}
		}
		return true
	}()
}

// TestRegistrySources sends a read or a pull through each endpoint of the Mirror of the
// reference's registry, in order, then to the registry, each with the credentials and insecure
// flag of the Registry of its own host, found by any name of it; a registry without a Mirror is
// read alone, anonymously and over HTTPS without a Registry. A reference by tag has the same
// sources.
func TestRegistrySources(t *testing.T) {
	regs := registries(t, `apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: hub}
spec: {host: Docker.IO, insecure: true, username: ci-bot, password: {secretRef: {name: hub, key: token}}}
---
apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: hub}
spec: {data: {token: s3cret}}
---
apiVersion: oci.chalkos.dev/v1alpha1
kind: Mirror
metadata: {name: hub}
spec: {registry: index.docker.io, endpoints: ["https://mirror.example/cache", "http://10.0.0.5:5000"]}
---
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: lan}
spec: {host: "10.0.0.5:5000", insecure: true}
`)
	digest := "@sha256:" + strings.Repeat("ab", 32)
	hub := []ociimage.Source{
		{Endpoint: "https://mirror.example/cache", Auth: authn.Anonymous},
		{Endpoint: "http://10.0.0.5:5000", Auth: authn.Anonymous, Insecure: true},
		{Auth: &authn.Basic{Username: "ci-bot", Password: "s3cret"}, Insecure: true},
	}
	for ref, want := range map[string][]ociimage.Source{
		"docker.io/library/chalkos" + digest:       hub,
		"index.docker.io/library/chalkos" + digest: hub,
		"docker.io/library/chalkos:v1":             hub,
		"docker.io:5000/library/chalkos" + digest:  {{Auth: authn.Anonymous}},
		"ghcr.io/library/chalkos" + digest:         {{Auth: authn.Anonymous}},
	} {
		if got, err := ociimage.RegistrySources(ref, regs, ociimage.Reader{}); err != nil || !sourcesEqual(got, want) {
			t.Errorf("%s: %+v, %v; want %+v", ref, got, err, want)
		}
	}
	if _, err := ociimage.RegistrySources("library/chalkos:v1", regs, ociimage.Reader{}); err == nil {
		t.Error("a reference without a registry has sources")
	}
}

// TestRegistrySourcesTLS verifies a host with ca: cluster by the reader's cluster CAs, and one with
// a PEM ca by those certificates, and presents the reader's certificate to a host with
// clientCertificate: cluster alone.
func TestRegistrySourcesTLS(t *testing.T) {
	cluster, other := ocitest.CA(t), ocitest.CA(t)
	clusterPool, err := pki.BundlePool(cluster.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	otherPool, err := pki.BundlePool(other.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	cert := ocitest.ClientCertificate(t, cluster)
	reader := ociimage.Reader{ClusterCAs: clusterPool, Certificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return cert, nil }}
	regs := registries(t, `apiVersion: oci.chalkos.dev/v1alpha1
kind: Mirror
metadata: {name: ghcr}
spec: {registry: ghcr.io, endpoints: ["https://[fd00::11]:5000/v2/ghcr.io"]}
---
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: cp1}
spec: {host: "[fd00::11]:5000", ca: cluster, clientCertificate: cluster}
---
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: ghcr}
spec:
  host: ghcr.io
  ca: |
    `+strings.ReplaceAll(strings.TrimSpace(other.Certificate), "\n", "\n    ")+"\n")
	want := []ociimage.Source{
		{Endpoint: "https://[fd00::11]:5000/v2/ghcr.io", Auth: authn.Anonymous, RootCAs: clusterPool, Certificate: reader.Certificate},
		{Auth: authn.Anonymous, RootCAs: otherPool},
	}
	got, err := ociimage.RegistrySources("ghcr.io/example/node-metal:v3", regs, reader)
	if err != nil || !sourcesEqual(got, want) {
		t.Errorf("sources = %+v, %v; want %+v", got, err, want)
	}
	// A reader without cluster CAs verifies a host with ca: cluster by none.
	got, err = ociimage.RegistrySources("ghcr.io/example/node-metal:v3", regs, ociimage.Reader{})
	if err != nil || got[0].RootCAs == nil || got[0].Certificate != nil {
		t.Errorf("without a reader's CAs: %+v, %v", got, err)
	}
}

// keychain resolves every registry to a user named after it.
type keychain struct{}

func (keychain) Resolve(r authn.Resource) (authn.Authenticator, error) {
	return &authn.Basic{Username: r.RegistryStr()}, nil
}

// TestRegistrySourcesKeychain authenticates with the reader's keychain to a host without a
// Registry and to one whose password the reader does not hold, and anonymously without a keychain.
func TestRegistrySourcesKeychain(t *testing.T) {
	docs, err := config.Parse(strings.NewReader(`apiVersion: oci.chalkos.dev/v1alpha1
kind: Mirror
metadata: {name: ghcr}
spec: {registry: ghcr.io, endpoints: ["https://mirror.example"]}
---
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: mirror}
spec: {host: mirror.example, username: ci-bot, password: {secretRef: {name: mirror, key: token}}}
`))
	if err != nil {
		t.Fatal(err)
	}
	regs, err := config.RegistriesOf(docs, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		kc   authn.Keychain
		want []ociimage.Source
	}{
		"with a keychain": {keychain{}, []ociimage.Source{
			{Endpoint: "https://mirror.example", Auth: &authn.Basic{Username: "mirror.example"}},
			{Auth: &authn.Basic{Username: "ghcr.io"}},
		}},
		"without one": {nil, []ociimage.Source{{Endpoint: "https://mirror.example", Auth: authn.Anonymous}, {Auth: authn.Anonymous}}},
	} {
		if got, err := ociimage.RegistrySources("ghcr.io/example/node-metal:v3", regs, ociimage.Reader{Keychain: c.kc}); err != nil || !sourcesEqual(got, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, c.want)
		}
	}
}
