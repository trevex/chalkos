package materials_test

import (
	"slices"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// Without a flavor that declares roles, For cuts by the roles of the image's descriptor: a node it
// makes a coordinator gets the coordinators' share, the others the rest.
func TestForCutsByTheDescriptorsRoles(t *testing.T) {
	table := simnode.Table(t, secretstest.Flavor)
	b, err := orchestration.Load([]byte(`{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest",
		"roles": {"coordinator": "node.name.startsWith('cp')", "storage": "node.name == 'w1'"}}`), table)
	if err != nil {
		t.Fatal(err)
	}
	comp, err := orchestration.Compile(b)
	if err != nil {
		t.Fatal(err)
	}
	if r := sdkmaterials.DescriptorRole(comp, "cp1", nil); !r.Coordinator || !slices.Equal(r.Names, []string{"coordinator"}) {
		t.Errorf("cp1's role = %+v", r)
	}
	if r := sdkmaterials.DescriptorRole(comp, "w1", nil); r.Coordinator || !slices.Equal(r.Names, []string{"storage"}) {
		t.Errorf("w1's role = %+v", r)
	}
	now := time.Now()
	s := secretstest.Cluster(t, "lab", now)
	for node, want := range map[string][]string{
		"cp1": {"ca", "encryptionKey", "nodeIssuer", "proxyCA", "servingCA", "storeCA", "tokenKey"},
		"w1":  {"ca", "client", "servingCA"},
	} {
		got, err := sdkmaterials.For(nil, comp, s, secretstest.Declarations(), node, nil, now)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(names(got), want) {
			t.Errorf("For %s = %q, want %q", node, names(got), want)
		}
	}
}

// A node that holds no materials holds a cut that gives it none, as a node installed with an image
// that declares no materials does; it lacks a cut that gives it some.
func TestCurrentWithoutMaterials(t *testing.T) {
	empty := &nodev1.Materials{Cluster: "lab"}
	if !sdkmaterials.Current(nil, empty) {
		t.Error("a node without materials does not hold an empty cut")
	}
	if sdkmaterials.Current(nil, &nodev1.Materials{Cluster: "lab", Materials: []*nodev1.Material{{Name: "ca", Type: "x509-ca"}}}) {
		t.Error("a node without materials holds a cut that gives it some")
	}
	if sdkmaterials.Current(&nodev1.MaterialsStatus{Cluster: "other"}, empty) {
		t.Error("a node that holds another cluster's materials holds an empty cut")
	}
}
