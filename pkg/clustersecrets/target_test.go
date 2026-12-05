package clustersecrets_test

import (
	"slices"
	"testing"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
)

func TestParseTarget(t *testing.T) {
	for _, tc := range []struct {
		arg      string
		clusters []string
		want     clustersecrets.Target
		err      string
	}{
		{arg: "os-ca", clusters: []string{"edge", "lab"}, want: clustersecrets.Target{Name: "os-ca"}},
		{arg: "lab/node-ca", clusters: []string{"edge", "lab"}, want: clustersecrets.Target{Cluster: "lab", Name: "node-ca"}},
		{arg: "lab/cas", clusters: []string{"lab"}, want: clustersecrets.Target{Cluster: "lab", Name: "cas"}},
		{arg: "cas", clusters: []string{"lab"}, want: clustersecrets.Target{Cluster: "lab", Name: "cas"}},
		{arg: "cas", clusters: []string{"edge", "lab"}, err: "the fleet has the clusters edge and lab; name the target as <cluster>/cas"},
		{arg: "lab/os-ca", clusters: []string{"lab"}, err: "os-ca is the fleet's; name it without a cluster"},
		{arg: "/cas", clusters: []string{"lab"}, err: `"/cas" is no target; name one as os-ca or <cluster>/<material or group>`},
		{arg: "lab/", clusters: []string{"lab"}, err: `"lab/" is no target; name one as os-ca or <cluster>/<material or group>`},
		{arg: "x/cas", clusters: []string{"lab"}, err: "no cluster x in the fleet documents (they have: lab)"},
		{arg: "", clusters: []string{"lab"}, err: "no target; name one as os-ca or <cluster>/<material or group>"},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			got, err := clustersecrets.ParseTarget(tc.arg, tc.clusters)
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("ParseTarget(%q) = %v, %v; want the error %q", tc.arg, got, err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseTarget(%q) = %v, %v; want %v", tc.arg, got, err, tc.want)
			}
		})
	}
}

func TestTargetMaterials(t *testing.T) {
	d := secretstest.KubernetesDeclarations()
	for _, tc := range []struct {
		name string
		want []string
		err  string
	}{
		{name: "cas", want: []string{"ca", "etcdCA", "frontProxyCA", "kubeletServingCA"}},
		{name: "serviceAccountKey", want: []string{"serviceAccountKey"}},
		{name: "node-ca"},
		{name: "kubeletClient", err: "kubeletClient is a leaf, issued per node; rotate cas, the group of ca, which issues it"},
		{name: "ca", err: "ca rotates with its group cas; rotate lab/cas"},
		{name: "", err: "no target of cluster lab named"},
		{name: "nope", err: "cluster lab declares no material or group nope (it has: cas, encryptionKey, serviceAccountKey)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := clustersecrets.Target{Cluster: "lab", Name: tc.name}
			got, err := target.Materials(d)
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("Materials = %v, %v; want the error %q", got, err, tc.err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("Materials = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
	if !(clustersecrets.Target{Cluster: "lab", Name: "node-ca"}).IsNodeCA() {
		t.Error("lab/node-ca is not the node CA")
	}
}

func TestTargetString(t *testing.T) {
	if got := (clustersecrets.Target{Name: "os-ca"}).String(); got != "os-ca" {
		t.Errorf("os-ca reads %q", got)
	}
	if got := (clustersecrets.Target{Cluster: "lab", Name: "cas"}).String(); got != "lab/cas" {
		t.Errorf("lab/cas reads %q", got)
	}
}
