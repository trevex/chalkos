package secretsource_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
)

// fakeResolver reads values from a map and takes vault:// sources for placeholders. It records
// each source it read, with the file it was given.
type fakeResolver struct {
	values map[string]string
	read   []string
}

func (f *fakeResolver) Value(uri, file string) (string, error) {
	f.read = append(f.read, uri+" in "+file)
	v, ok := f.values[uri]
	if !ok {
		return "", fmt.Errorf("no source %s", uri)
	}
	return v, nil
}

func (f *fakeResolver) Placeholder(uri string) bool { return strings.HasPrefix(uri, "vault://") }

const secret = "apiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: bgp}\n"

func node(t *testing.T, yaml string) *fleet.NodeConfig {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(yaml))
	if err != nil {
		t.Fatal(err)
	}
	return &fleet.NodeConfig{Name: "n1", Documents: docs}
}

func spec(t *testing.T, nc *fleet.NodeConfig) map[string]any {
	t.Helper()
	s, ok := nc.Documents[0].Object["spec"].(map[string]any)
	if !ok {
		t.Fatalf("no spec in %v", nc.Documents[0].Object)
	}
	return s
}

// TestResolveFillsDataFromSources checks that a Secret's sources become its data, read through
// the Resolver, and that the node's own documents keep their sources.
func TestResolveFillsDataFromSources(t *testing.T) {
	nc := node(t, secret+"spec: {data: {literal: keep}, sources: {password: 'k8s://ns/s#p'}}\n")
	r := &fakeResolver{values: map[string]string{"k8s://ns/s#p": "s3cret"}}
	got, encrypted, err := secretsource.Resolve(nc, r, false)
	if err != nil || encrypted != nil {
		t.Fatalf("Resolve = %v, %v", encrypted, err)
	}
	if want := map[string]any{"literal": "keep", "password": "s3cret"}; !reflect.DeepEqual(spec(t, got)["data"], want) {
		t.Errorf("data = %v, want %v", spec(t, got)["data"], want)
	}
	if _, ok := spec(t, got)["sources"]; ok {
		t.Error("the resolved Secret keeps spec.sources")
	}
	if _, ok := spec(t, nc)["sources"]; !ok {
		t.Error("Resolve changed the node's own documents")
	}
	if want := []string{"k8s://ns/s#p in "}; !slices.Equal(r.read, want) {
		t.Errorf("read = %q, want %q", r.read, want)
	}
}

// TestResolvePlaceholders checks that with placeholders a source the Resolver takes for one is
// not read: its key holds the URI, and encrypted names the keys.
func TestResolvePlaceholders(t *testing.T) {
	nc := node(t, secret+"spec: {sources: {password: 'vault://bgp#p', other: 'vault://bgp#o', plain: 'k8s://ns/s#p'}}\n")
	r := &fakeResolver{values: map[string]string{"k8s://ns/s#p": "v"}}
	got, encrypted, err := secretsource.Resolve(nc, r, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Secret bgp keys other and password"}; !slices.Equal(encrypted, want) {
		t.Errorf("encrypted = %q, want %q", encrypted, want)
	}
	data := spec(t, got)["data"].(map[string]any)
	if data["password"] != "vault://bgp#p" || data["plain"] != "v" {
		t.Errorf("data = %v", data)
	}
	if len(r.read) != 1 {
		t.Errorf("read = %q, want the k8s source alone", r.read)
	}
}

// TestResolveRefuses checks the refusals of a Secret's sources.
func TestResolveRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		spec string
		r    secretsource.Resolver
		want string
	}{
		"no resolver":         {"spec: {sources: {p: 'k8s://x'}}\n", nil, secretsource.ErrNoResolver.Error()},
		"a key twice":         {"spec: {data: {p: a}, sources: {p: 'k8s://x'}}\n", &fakeResolver{}, `Secret "bgp": key "p" is defined in both spec.data and spec.sources`},
		"sources not a map":   {"spec: {sources: [a]}\n", &fakeResolver{}, `Secret "bgp": spec.sources must map keys to provider URIs`},
		"a source not a URI":  {"spec: {sources: {p: 1}}\n", &fakeResolver{}, `Secret "bgp": source for key "p" must be a provider URI`},
		"a source that fails": {"spec: {sources: {p: 'k8s://x'}}\n", &fakeResolver{}, `Secret "bgp": resolve key "p": no source k8s://x`},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := secretsource.Resolve(node(t, secret+tc.spec), tc.r, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Resolve = %v, want %q", err, tc.want)
			}
			if tc.r == nil && !errors.Is(err, secretsource.ErrNoResolver) {
				t.Errorf("Resolve = %v, want ErrNoResolver", err)
			}
		})
	}
}

// TestResolveLeavesOtherDocuments checks that documents without sources pass unchanged, without
// a Resolver.
func TestResolveLeavesOtherDocuments(t *testing.T) {
	nc := node(t, secret+"spec: {data: {p: a}}\n---\napiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: up}\nspec: {}\n")
	got, _, err := secretsource.Resolve(nc, nil, false)
	if err != nil || !reflect.DeepEqual(got.Documents, nc.Documents) {
		t.Fatalf("Resolve = %v, %v", got, err)
	}
}
