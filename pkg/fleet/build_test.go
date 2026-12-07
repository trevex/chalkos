package fleet

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
)

// memory is a Source of config files held in memory by name, as the controller's MachineConfigs
// are. It resolves a name as written and records what declared it.
type memory struct {
	files map[string][]config.Document
	mu    sync.Mutex
	from  map[string][]string
}

func (m *memory) Resolve(from, pattern string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.from[pattern] = append(m.from[pattern], from)
	return pattern
}

func (m *memory) Expand(patterns []string) ([]string, error) {
	var out []string
	for _, p := range patterns {
		if _, ok := m.files[p]; !ok {
			return nil, fmt.Errorf("%s names no MachineConfig", p)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *memory) Read(name string) ([]config.Document, error) { return m.files[name], nil }

// parse parses YAML documents.
func parse(t *testing.T, text string) []config.Document {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

// secret is a config file of one Secret of the name.
func secret(t *testing.T, name string) []config.Document {
	return parse(t, "apiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: "+name+"}\nspec: {data: {}}\n")
}

// objects are fleet documents as the controller holds them, each in an object of its own.
func objects(t *testing.T, image string) []Located {
	t.Helper()
	var docs []Located
	for _, o := range []struct{ name, text string }{
		{"Fleet/f", fleetDoc("f", "\n  images: {img: {source: "+image+"}}\n  files: [MachineConfig/a]")},
		{"Cluster/c", clusterDoc("c", "{files: [MachineConfig/b]}")},
		{"MachinePool/p", `apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: p}
spec:
  clusterRef: {name: c}
  imageName: img
  files: [MachineConfig/c]
  machines: {n1: {files: [MachineConfig/d]}}
  nodeTemplate:
    - apiVersion: chalkos.dev/v1alpha1
      kind: Secret
      metadata: {name: "${machine.metadata.name}"}
      spec: {data: {}}
`},
		{"Machine/n2", machineDoc("n2", "p", "  files: [MachineConfig/e, MachineConfig/a]\n")},
	} {
		for _, d := range parse(t, o.text) {
			docs = append(docs, Located{File: o.name, Doc: d})
		}
	}
	return docs
}

// source holds the MachineConfigs a to e, each of one Secret of its name.
func source(t *testing.T) *memory {
	m := &memory{files: map[string][]config.Document{}, from: map[string][]string{}}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		m.files["MachineConfig/"+n] = secret(t, n)
	}
	return m
}

// TestBuild builds a set from documents and a source of config files: each node gets the files of
// the Fleet, its cluster, its pool and its own from the source, then its pool's nodeTemplate.
func TestBuild(t *testing.T) {
	src := source(t)
	s, err := Build(t.Context(), objects(t, "{directory: /srv/images/img}"), Options{Source: src})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cluster("c")
	if err != nil {
		t.Fatal(err)
	}
	for node, want := range map[string][]string{
		"n1": {"a", "b", "c", "d", "n1"},
		"n2": {"a", "b", "c", "e", "n2"},
	} {
		nc, err := c.Node(node)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range nc.Documents {
			got = append(got, d.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("documents of %s = %v, want %v", node, got, want)
		}
		if nc.ImageDir != "/srv/images/img" {
			t.Errorf("image of %s = %q", node, nc.ImageDir)
		}
	}
	for pattern, want := range map[string]string{
		"MachineConfig/a": "Fleet/f", "MachineConfig/b": "Cluster/c", "MachineConfig/c": "MachinePool/p",
		"MachineConfig/d": "MachinePool/p", "MachineConfig/e": "Machine/n2",
	} {
		if got := src.from[pattern]; !slices.Contains(got, want) {
			t.Errorf("%s resolved from %q, want %q among them", pattern, got, want)
		}
	}
	if got := c.Declaration("n2"); got != "Machine n2 (Machine/n2)" {
		t.Errorf("Declaration(n2) = %q", got)
	}
	if got := c.Declaration("n1"); got != "MachinePool p (MachinePool/p)" {
		t.Errorf("Declaration(n1) = %q", got)
	}
}

// TestBuildNamesTheNodeOfAMissingFile gives the source's error for a name it does not hold, with
// the node.
func TestBuildNamesTheNodeOfAMissingFile(t *testing.T) {
	src := source(t)
	delete(src.files, "MachineConfig/e")
	s, err := Build(t.Context(), objects(t, "{directory: /srv/images/img}"), Options{Source: src})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("c")
	if _, err := c.Node("n2"); err == nil || err.Error() != "node n2: MachineConfig/e names no MachineConfig" {
		t.Errorf("Node(n2) = %v", err)
	}
	if _, err := c.Node("n1"); err != nil {
		t.Errorf("Node(n1) = %v", err)
	}
}

// TestBuildRefusesWithoutAFleet names the documents, which have no file, when no Fleet is among
// them.
func TestBuildRefusesWithoutAFleet(t *testing.T) {
	docs := slices.DeleteFunc(objects(t, "{directory: /srv/images/img}"), func(l Located) bool { return l.Doc.Kind == KindFleet })
	if _, err := Build(t.Context(), docs, Options{Source: source(t)}); err == nil || err.Error() != "the documents hold no Fleet; fleet documents hold exactly one" {
		t.Errorf("Build = %v", err)
	}
}

// keychain is a keychain that records the registries it resolves credentials for.
type keychain struct {
	mu       sync.Mutex
	resolved []string
}

func (k *keychain) Resolve(r authn.Resource) (authn.Authenticator, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.resolved = append(k.resolved, r.RegistryStr())
	return authn.Anonymous, nil
}

// TestBuildReadsImagesWithItsKeychain reads a node's image in a registry with the credentials of
// the keychain Build was given.
func TestBuildReadsImagesWithItsKeychain(t *testing.T) {
	host := ocitest.Registry(t)
	ref := host + "/lab/img:v1"
	root := strings.Repeat("ab", 32)
	md := `{"schemaVersion": 0, "id": "chalkos", "name": "img", "platform": "metal", "rootHash": "` + root + `", "kinds": []}`
	contract := ociimage.Contract{Metadata: []byte(md), Schemas: map[string][]byte{"a.json": []byte("{}")}, Definitions: map[string][]byte{"00-esp.conf": []byte("[Partition]\n")}}
	ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal"}, contract), ref)
	kc := &keychain{}
	s, err := Build(t.Context(), objects(t, `{oci: "`+ref+`"}`), Options{Source: source(t), Keychain: kc})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("c")
	nc, err := c.Node("n1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := nc.Resolve(); err != nil || got.RootHash != root {
		t.Fatalf("Resolve = %+v, %v", got, err)
	}
	if !slices.Contains(kc.resolved, host) {
		t.Errorf("the keychain resolved %v, want %s", kc.resolved, host)
	}
}
