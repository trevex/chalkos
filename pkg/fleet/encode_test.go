package fleet

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
