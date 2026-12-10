package fleet

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
)

// parse parses YAML documents.
func parse(t *testing.T, text string) []config.Document {
	t.Helper()
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

// machineConfig is a MachineConfig of one Secret of its name, and extra documents.
func machineConfig(name string, extra ...string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachineConfig\nmetadata: {name: " + name + "}\nspec:\n  documents:\n" +
		"    - {apiVersion: chalkos.dev/v1alpha1, kind: Secret, metadata: {name: " + name + "}, spec: {data: {}}}\n" + strings.Join(extra, "")
}

// objects are cluster documents as the controller holds them, each in an object of its own, with
// the MachineConfigs a to e, each of one Secret of its name.
func objects(t *testing.T, image string) []Located {
	t.Helper()
	var docs []Located
	for _, o := range []struct{ name, text string }{
		{"Cluster/c", clusterDoc("c", "\n  images: {img: {source: "+image+"}}\n  configs: [{name: a}, {name: b}]")},
		{"MachinePool/p", `apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: p}
spec:
  clusterRef: {name: c}
  imageName: img
  configs: [{name: c}]
  machines: {n1: {configs: [{name: d}]}}
  nodeTemplate:
    - apiVersion: chalkos.dev/v1alpha1
      kind: Secret
      metadata: {name: "${machine.metadata.name}"}
      spec: {data: {}}
`},
		{"Machine/n2", machineDoc("n2", "c", "p", "  configs: [{name: e}, {name: a}]\n")},
		{"MachineConfig/a", machineConfig("a")}, {"MachineConfig/b", machineConfig("b")}, {"MachineConfig/c", machineConfig("c")},
		{"MachineConfig/d", machineConfig("d")}, {"MachineConfig/e", machineConfig("e")},
	} {
		for _, d := range parse(t, o.text) {
			docs = append(docs, Located{From: o.name, Doc: d})
		}
	}
	return docs
}

// image is the source of an image in a registry, which Read reads only when a node's image is
// resolved.
const image = `{oci: "registry.example/lab/img:v1"}`

// TestRead reads documents with their MachineConfigs: each node gets the Endpoint documents, then
// the MachineConfigs of its cluster, its pool and its own, then its pool's nodeTemplate. A
// MachineConfig named twice counts once.
func TestRead(t *testing.T) {
	endpoint := parse(t, "apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: api}\nspec: {addresses: [10.0.0.1]}\n")
	s, err := Read(t.Context(), objects(t, image), Options{Endpoints: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cluster("c")
	if err != nil {
		t.Fatal(err)
	}
	for node, want := range map[string][]string{
		"n1": {"api", "a", "b", "c", "d", "n1"},
		"n2": {"api", "a", "b", "c", "e", "n2"},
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
		if nc.ImageOCI != "registry.example/lab/img:v1" || nc.ImageDir != "" {
			t.Errorf("image of %s = %q, %q", node, nc.ImageOCI, nc.ImageDir)
		}
	}
	nc, _ := c.Node("n2")
	if got := nc.DocumentPath(config.ID{APIVersion: config.CoreAPI, Kind: "Secret", Name: "e"}); got != "MachineConfig/e" {
		t.Errorf("DocumentPath of Secret e = %q, want the object that holds it", got)
	}
	if got := c.Declaration("n2"); got != "Machine n2 (Machine/n2)" {
		t.Errorf("Declaration(n2) = %q", got)
	}
	if got := c.Declaration("n1"); got != "MachinePool p (MachinePool/p)" {
		t.Errorf("Declaration(n1) = %q", got)
	}
}

// TestReadNamesAMissingMachineConfig refuses configs that name a MachineConfig the documents do
// not hold, naming the field.
func TestReadNamesAMissingMachineConfig(t *testing.T) {
	docs := slices.DeleteFunc(objects(t, image), func(l Located) bool { return l.From == "MachineConfig/e" })
	if _, err := Read(t.Context(), docs, Options{}); err == nil || err.Error() != "Machine/n2: Machine n2: configs[0] names the MachineConfig e, which does not exist" {
		t.Errorf("Read = %v", err)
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

// TestReadReadsImagesWithItsKeychain reads a node's image in a registry with the credentials of
// the keychain of the Registry reader Read was given.
func TestReadReadsImagesWithItsKeychain(t *testing.T) {
	host := ocitest.Registry(t)
	ref := host + "/lab/img:v1"
	root := strings.Repeat("ab", 32)
	md := `{"schemaVersion": 0, "id": "chalkos", "name": "img", "platform": "metal", "rootHash": "` + root + `", "kinds": []}`
	contract := ociimage.Contract{Metadata: []byte(md), Schemas: map[string][]byte{"a.json": []byte("{}")}, Definitions: map[string][]byte{"00-esp.conf": []byte("[Partition]\n")}}
	ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal"}, contract), ref)
	kc := &keychain{}
	docs := objects(t, `{oci: "`+ref+`"}`)
	for i, l := range docs {
		if l.From == "MachineConfig/a" {
			docs[i].Doc = parse(t, machineConfig("a", "    - "+strings.ReplaceAll(strings.TrimSpace(insecureRegistry(host)), "\n", "\n      ")+"\n"))[0]
		}
	}
	s, err := Read(t.Context(), docs, Options{Registry: func() (ociimage.Reader, error) { return ociimage.Reader{Keychain: kc}, nil }})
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

// TestReadRefuses refuses what only the file system holds: config files, an image of a directory
// and a secrets file.
func TestReadRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		image          string
		secrets, files bool
		want           string
	}{
		"config files": {image: image, files: true,
			want: "Cluster/c: Cluster c: spec.files names config files, which chalkctl reads; the chalkos controller reads the MachineConfigs that configs names"},
		"an image of a directory": {image: "{directory: images/img}",
			want: "Cluster/c: Cluster c: the image img names a directory as its source; the chalkos controller reads images from registries, so name its oci reference"},
		"a secrets file": {image: image, secrets: true,
			want: "Cluster/c: Cluster c: spec.secrets.file names a file; the chalkos controller reads secrets from secretRef"},
	} {
		t.Run(name, func(t *testing.T) {
			docs := objects(t, tc.image)
			spec := docs[0].Doc.Object["spec"].(map[string]any)
			if tc.secrets {
				spec["secrets"] = map[string]any{"file": map[string]any{"path": "secrets.age"}}
			}
			if tc.files {
				spec["files"] = []any{"cluster/*.yaml"}
			}
			if _, err := Read(t.Context(), docs, Options{}); err == nil || err.Error() != tc.want {
				t.Errorf("Build = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestBuildNodesConcurrently builds the nodes' configs side by side, as chalkctl does; -race
// checks the documents' reads.
func TestBuildNodesConcurrently(t *testing.T) {
	s, err := Read(t.Context(), objects(t, image), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("c")
	var wg sync.WaitGroup
	for range 4 {
		for _, node := range []string{"n1", "n2"} {
			wg.Go(func() {
				if _, err := c.Node(node); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
}
