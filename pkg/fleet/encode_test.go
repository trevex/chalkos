package fleet

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestEncodeRoundTrip writes cluster files that read back as the same: the same clusters,
// nodes, and documents of each node.
func TestEncodeRoundTrip(t *testing.T) {
	dir := smallest(t)
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cluster("cluster")
	if err != nil {
		t.Fatal(err)
	}
	data, err := Encode(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "again.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := Load(t.Context(), filepath.Join(dir, "again.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again.ClusterNames(), s.ClusterNames()) {
		t.Fatalf("clusters %v, want %v", again.ClusterNames(), s.ClusterNames())
	}
	{
		c2, err := again.Cluster(c.Name())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(c2.NodeNames(), c.NodeNames()) {
			t.Fatalf("nodes %v, want %v", c2.NodeNames(), c.NodeNames())
		}
		for _, n := range c.NodeNames() {
			want, err := c.Node(n)
			if err != nil {
				t.Fatal(err)
			}
			got, err := c2.Node(n)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Documents, want.Documents) || got.ImageDir != want.ImageDir {
				t.Errorf("node %s reads back as %+v, want %+v", n, got, want)
			}
		}
	}
}

// TestEncodeWritesMachineConfigs writes the MachineConfigs the cluster names, once each, the
// relative sources of their Secret documents absolute, so the files read the same elsewhere.
func TestEncodeWritesMachineConfigs(t *testing.T) {
	dir := smallest(t)
	write(t, dir, "chalkos.yaml", strings.Replace(smallestCluster, "  files: [cluster/*.yaml]\n", "  configs: [{name: registry}]\n  files: [cluster/*.yaml]\n", 1)+`---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachineConfig
metadata: {name: registry}
spec:
  documents:
    - apiVersion: chalkos.dev/v1alpha1
      kind: Secret
      metadata: {name: registry}
      spec:
        sources: {token: "age://values.age#/registry/token", other: "file:///etc/token", kube: "kubernetes://x/y"}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachineConfig
metadata: {name: unused}
spec:
  documents: [{apiVersion: chalkos.dev/v1alpha1, kind: Host, metadata: {name: default}}]
`)
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("cluster")
	data, err := Encode(c)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "lab.yaml")
	if err := os.WriteFile(elsewhere, data, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := Load(t.Context(), elsewhere, Options{})
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := again.Cluster("cluster")
	if mc := c2.MachineConfig("unused"); mc != nil {
		t.Error("Encode wrote a MachineConfig the cluster does not name")
	}
	mc := c2.MachineConfig("registry")
	if mc == nil {
		t.Fatal("Encode wrote no MachineConfig registry")
	}
	sources := mc.Documents[0].Object["spec"].(map[string]any)["sources"].(map[string]any)
	want := map[string]any{"token": "age://" + filepath.Join(dir, "values.age") + "#/registry/token", "other": "file:///etc/token", "kube": "kubernetes://x/y"}
	if !reflect.DeepEqual(sources, want) {
		t.Errorf("sources %v, want %v", sources, want)
	}
}
