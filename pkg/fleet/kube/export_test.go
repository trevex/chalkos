package kube

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/chalkos-dev/chalkos/pkg/config"
	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
	secretsourcekube "github.com/chalkos-dev/chalkos/pkg/sdk/secretsource/kube"
)

// The export of the objects an import made gives files that build every node with the same config
// version, and an import of those files gives the same objects again, the image pinned.
func TestFilesRoundTrip(t *testing.T) {
	fc := importFixture(t)
	im, err := FromCluster(fc, "chalkos", fileValues{})
	if err != nil {
		t.Fatal(err)
	}
	var objs []client.Object
	for i := range im.Secrets {
		objs = append(objs, &im.Secrets[i])
	}
	reader := fake.NewClientBuilder().WithScheme(Scheme()).WithObjects(objs...).Build()
	o := im.Objects
	digest := "sha256:" + strings.Repeat("3c", 32)
	o.Cluster.Status.Images = map[string]v1.ResolvedImage{"node-metal": {Reference: o.Cluster.Spec.Images["node-metal"].Source.OCI, Digest: digest}}
	ex, err := o.Files("lab.json", "file://values.json", secretsourcekube.New(t.Context(), reader, "chalkos"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := slices.Sorted(maps.Keys(ex.Files)), []string{"chalkos.yaml", "lab/bgp-secrets.yaml", "lab/cluster.yaml", "lab/nodes-common-time.yaml", "lab/nodes-n1.yaml", "lab/nodes-n2.yaml"}; !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}
	if len(ex.MachineConfigs) != 5 || !slices.Equal(ex.Secrets, []string{"lab-bgp-secrets"}) {
		t.Errorf("written from MachineConfigs %v and Secrets %v", ex.MachineConfigs, ex.Secrets)
	}
	// A file without Secret values keeps its text, comments too.
	if got, want := string(ex.Files["lab/cluster.yaml"]), readFile(t, "testdata/import/cluster.yaml"); got != want {
		t.Errorf("lab/cluster.yaml:\n%s\nwant:\n%s", got, want)
	}
	dir := t.TempDir()
	for p, data := range ex.Files {
		writeTestFile(t, filepath.Join(dir, p), data)
	}
	values, err := json.Marshal(ex.Values)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "lab", "values.json"), values)
	back := loadLab(t, filepath.Join(dir, "chalkos.yaml"))
	for _, n := range fc.NodeNames() {
		if got, want := nodeVersion(t, back, n, jsonValues{}), nodeVersion(t, fc, n, fileValues{}); got != want {
			t.Errorf("%s: version %s after the export, want %s", n, got, want)
		}
		if got, want := nodeVersion(t, back, n, ex), nodeVersion(t, fc, n, fileValues{}); got != want {
			t.Errorf("%s: version %s with the export's values, want %s", n, got, want)
		}
	}
	again, err := FromCluster(back, "chalkos", jsonValues{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := objectNamesOf(again), objectNamesOf(im); !slices.Equal(got, want) {
		t.Errorf("objects after the round trip %v, want %v", got, want)
	}
	if got := again.Cluster.Spec.Images["node-metal"].Source.OCI; got != "registry.example/node-metal@"+digest {
		t.Errorf("image %s, want the pinned digest", got)
	}
	if got := back.SecretsFile(); filepath.Base(got) != "lab.json" {
		t.Errorf("secrets file %s, want lab.json", got)
	}
}

// The exported Cluster names the Endpoint objects' file first and leaves out the fields only the
// controller reads.
func TestFilesEndpointsAndControllerFields(t *testing.T) {
	o := objects()
	o.Endpoints = []v1.Endpoint{endpoint("c-api", "c", "172.18.255.10")}
	o.MachinePools[0].Spec.Machines["n1"] = v1.MachineSettings{Address: "10.0.0.1", Files: ref("d"), Fingerprint: "sha256:ab"}
	o.Cluster.Status.Images = map[string]v1.ResolvedImage{"img": {Reference: "registry.example/img:v1", Digest: "sha256:" + strings.Repeat("ab", 32)}}
	ex, err := o.Files("c.age", "age://values.age", nil)
	if err != nil {
		t.Fatal(err)
	}
	text := string(ex.Files["chalkos.yaml"])
	for _, field := range []string{"paused", "fingerprint", "secretRef\": {\n        \"name\": \"c-secrets\""} {
		if strings.Contains(text, field) {
			t.Errorf("chalkos.yaml holds %s:\n%s", field, text)
		}
	}
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	spec := docs[0].Object["spec"].(map[string]any)
	if got := fmt.Sprint(spec["files"]); got != "[c/endpoints.yaml c/a.yaml c/b.yaml]" {
		t.Errorf("Cluster files %s", got)
	}
	if got := fmt.Sprint(spec["images"]); got != "map[img:map[source:map[oci:registry.example/img@sha256:"+strings.Repeat("ab", 32)+"]]]" {
		t.Errorf("images %s", got)
	}
	eps, err := config.Parse(strings.NewReader(string(ex.Files["c/endpoints.yaml"])))
	if err != nil || len(eps) != 1 || eps[0].Kind != "Endpoint" || eps[0].Name != "api" {
		t.Fatalf("c/endpoints.yaml: %v, %v", eps, err)
	}
}

// A MachineConfig the cluster does not name takes no path from one it names: the unused bgp
// would be written to c/bgp.yaml, as the used c-bgp is.
func TestFilesSkipUnusedMachineConfigs(t *testing.T) {
	o := objects()
	o.Cluster.Spec.Files = append(o.Cluster.Spec.Files, ref("c-bgp")...)
	o.MachineConfigs = append([]v1.MachineConfig{secret("bgp")}, append(o.MachineConfigs, secret("c-bgp"))...)
	o.Cluster.Status.Images = map[string]v1.ResolvedImage{"img": {Reference: "registry.example/img:v1", Digest: "sha256:" + strings.Repeat("ab", 32)}}
	ex, err := o.Files("c.age", "age://values.age", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ex.MachineConfigs, "c-bgp") || slices.Contains(ex.MachineConfigs, "bgp") || ex.Files["c/bgp.yaml"] == nil {
		t.Errorf("written from MachineConfigs %v, files %v", ex.MachineConfigs, slices.Sorted(maps.Keys(ex.Files)))
	}
}

// An image the controller has not resolved is refused.
func TestFilesNeedsPinnedImages(t *testing.T) {
	if _, err := objects().Files("c.age", "age://values.age", nil); err == nil || !strings.Contains(err.Error(), "has not resolved the image img") {
		t.Fatalf("err %v", err)
	}
}

// jsonValues resolves file://<file>#/<pointer> sources, relative to the file that names them.
type jsonValues struct{}

func (jsonValues) Value(uri, file string) (string, error) {
	rest, ok := strings.CutPrefix(uri, "file://")
	if !ok {
		return "", fmt.Errorf("jsonValues reads file:// alone, not %s", uri)
	}
	p, pointer, _ := strings.Cut(rest, "#")
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), p))
	if err != nil {
		return "", err
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return "", err
	}
	for _, tok := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		m, _ := v.(map[string]any)
		v = m[strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")]
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s names no string", uri)
	}
	return s, nil
}

func (jsonValues) Placeholder(string) bool { return false }

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// objectNamesOf are the kind/name of the objects of im, sorted.
func objectNamesOf(im Import) []string {
	var out []string
	for _, o := range im.Create() {
		out = append(out, KindOf(o)+"/"+o.GetName())
	}
	slices.Sort(out)
	return out
}
