package kube

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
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
	if want := []string{"lab-registry", "lab-cluster", "lab-bgp-secrets", "lab-nodes-common-time", "lab-nodes-n1", "lab-nodes-n2"}; !slices.Equal(ex.MachineConfigs, want) {
		t.Errorf("written from MachineConfigs %v, want %v", ex.MachineConfigs, want)
	}
	if want := []string{"lab-registry-values", "lab-bgp-secrets-values"}; !slices.Equal(ex.Secrets, want) {
		t.Errorf("values read from Secrets %v, want %v", ex.Secrets, want)
	}
	if !strings.HasPrefix(string(ex.File), "%CHALKOS 1\n---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\n") {
		t.Errorf("chalkos.yaml starts:\n%s", ex.File[:min(len(ex.File), 200)])
	}
	if !strings.Contains(string(ex.File), `token: file://values.json#/lab-registry/registry/token`) {
		t.Errorf("chalkos.yaml names no source of the values file:\n%s", ex.File)
	}
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "chalkos.yaml"), ex.File)
	values, err := json.Marshal(ex.Values)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "values.json"), values)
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

// The exported Cluster names the MachineConfig of the Endpoint objects first and leaves out the
// fields only the controller reads; a MachineConfig the cluster does not name is not written.
func TestFilesEndpointsAndControllerFields(t *testing.T) {
	o := objects()
	o.Endpoints = []v1.Endpoint{endpoint("c-api", "c", "172.18.255.10")}
	o.MachinePools[0].Spec.Machines["n1"] = v1.MachineSettings{Address: "10.0.0.1", Configs: ref("d"), Fingerprint: "sha256:ab"}
	o.MachineConfigs = append(o.MachineConfigs, secret("unused"))
	o.Cluster.Status.Images = map[string]v1.ResolvedImage{"img": {Reference: "registry.example/img:v1", Digest: "sha256:" + strings.Repeat("ab", 32)}}
	ex, err := o.Files("c.age", "age://values.age", nil)
	if err != nil {
		t.Fatal(err)
	}
	text := string(ex.File)
	for _, field := range []string{"paused", "fingerprint", "c-secrets", "files"} {
		if strings.Contains(text, field) {
			t.Errorf("chalkos.yaml holds %s:\n%s", field, text)
		}
	}
	stripped, _, err := fleet.StripGuard(ex.File)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := config.Parse(bytes.NewReader(stripped))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, d := range docs {
		kinds = append(kinds, d.Kind+"/"+d.Name)
	}
	if want := []string{"Cluster/c", "MachinePool/p", "Machine/n2", "MachineConfig/c-endpoints", "MachineConfig/a", "MachineConfig/b",
		"MachineConfig/c", "MachineConfig/d", "MachineConfig/e"}; !slices.Equal(kinds, want) {
		t.Errorf("documents %v, want %v", kinds, want)
	}
	spec := docs[0].Object["spec"].(map[string]any)
	if got := fmt.Sprint(spec["configs"]); got != "[map[name:c-endpoints] map[name:a] map[name:b]]" {
		t.Errorf("Cluster configs %s", got)
	}
	if got := fmt.Sprint(spec["images"]); got != "map[img:map[source:map[oci:registry.example/img@sha256:"+strings.Repeat("ab", 32)+"]]]" {
		t.Errorf("images %s", got)
	}
	eps := docs[3].Object["spec"].(map[string]any)["documents"].([]any)
	if ep := config.FromObject(eps[0].(map[string]any)); len(eps) != 1 || ep.Kind != "Endpoint" || ep.Name != "api" {
		t.Fatalf("c-endpoints: %v", eps)
	}
	if slices.Contains(ex.MachineConfigs, "unused") {
		t.Errorf("written from MachineConfigs %v", ex.MachineConfigs)
	}
}

// A MachineConfig the cluster names that has the name of the Endpoint objects' MachineConfig is
// refused.
func TestFilesRefuseTheEndpointsName(t *testing.T) {
	o := objects()
	o.Endpoints = []v1.Endpoint{endpoint("c-api", "c", "172.18.255.10")}
	o.Cluster.Spec.Configs = append(o.Cluster.Spec.Configs, ref("c-endpoints")...)
	o.MachineConfigs = append(o.MachineConfigs, secret("c-endpoints"))
	o.Cluster.Status.Images = map[string]v1.ResolvedImage{"img": {Reference: "registry.example/img:v1", Digest: "sha256:" + strings.Repeat("ab", 32)}}
	if _, err := o.Files("c.age", "age://values.age", nil); err == nil || !strings.Contains(err.Error(), "names the MachineConfig c-endpoints, the name export gives") {
		t.Fatalf("err %v", err)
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

// objectNamesOf are the kind/name of the objects of im, sorted.
func objectNamesOf(im Import) []string {
	var out []string
	for _, o := range im.Create() {
		out = append(out, KindOf(o)+"/"+o.GetName())
	}
	slices.Sort(out)
	return out
}
