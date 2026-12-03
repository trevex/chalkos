package chalkctl

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/fleet"
)

// twoClusters is fleet documents of two clusters: edge, of the router flavor, with the node
// router, and lab, of the Kubernetes flavor and depending on edge, with node1 and node2.
const twoClusters = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: site}
spec:
  images:
    router-metal: {source: {directory: images/router-metal}}
    node-metal: {source: {directory: images/node-metal}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec: {flavor: kubernetes, dependsOn: [{name: edge}], files: [cluster.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: edge}
spec: {flavor: router}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: StaticMachinePool
metadata: {name: edge}
spec:
  clusterRef: {name: edge}
  imageName: router-metal
  nodes:
    router: {address: 10.0.0.1}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: StaticMachinePool
metadata: {name: lab}
spec:
  clusterRef: {name: lab}
  imageName: node-metal
  nodes:
    node1: {address: 10.0.0.11, files: [nodes/n1.yaml]}
    node2: {address: 10.0.0.12, files: [nodes/n1.yaml]}
`

// writeTwoClusters writes twoClusters into dir with the files of lab's nodes and returns the
// path of the fleet documents.
func writeTwoClusters(t *testing.T, dir string, docs string) string {
	t.Helper()
	writeFile(t, filepath.Join(dir, "cluster.yaml"), testClusterYAML)
	writeFile(t, filepath.Join(dir, "nodes", "n1.yaml"), strings.Join([]string{n1SystemDisk, n1Network}, "---\n"))
	writeFile(t, filepath.Join(dir, "chalkos.yaml"), docs)
	return filepath.Join(dir, "chalkos.yaml")
}

func TestChooseCluster(t *testing.T) {
	path := writeTwoClusters(t, t.TempDir(), twoClusters)
	set, err := fleet.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		f     flavor.ClusterFlags
		nodes []string
		want  string
		err   string
	}{
		{name: "--cluster", f: flavor.ClusterFlags{Cluster: "lab"}, want: "lab"},
		{name: "a node", nodes: []string{"node1"}, want: "lab"},
		{name: "nodes of two clusters", nodes: []string{"router", "node1"},
			err: "router and node1 are nodes of the clusters edge and lab; name the nodes of one cluster, or pass --cluster"},
		{name: "none of two", err: "the fleet has the clusters edge and lab; name one with --cluster"},
		{name: "a flavor", f: flavor.ClusterFlags{Flavor: "kubernetes"}, want: "lab"},
		{name: "--cluster and a node of another", f: flavor.ClusterFlags{Cluster: "lab"}, nodes: []string{"router"},
			err: "router is a node of cluster edge, not of lab"},
		{name: "an unknown --cluster", f: flavor.ClusterFlags{Cluster: "db"}, err: "the fleet has no cluster db; its clusters are edge and lab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := chooseCluster(set, tc.f, tc.nodes)
			switch {
			case tc.err != "" && (err == nil || !strings.HasSuffix(err.Error(), tc.err)):
				t.Errorf("chooseCluster = %v, want %q", err, tc.err)
			case tc.err == "" && (err != nil || c.Name() != tc.want):
				t.Errorf("chooseCluster = %v, %v, want %s", c, err, tc.want)
			}
		})
	}
}

func TestPerClusterRunsInDependsOnOrder(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	f := flavor.ClusterFlags{Inventory: path}
	var seen []string
	run := func(nodes []string) error {
		seen = append(seen, f.Cluster+":"+strings.Join(nodes, ","))
		return nil
	}
	if err := ta.app.perCluster(context.Background(), &f, nil, false, run); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(seen, []string{"edge:", "lab:"}) || f.Cluster != "" {
		t.Errorf("runs %q, --cluster %q after them", seen, f.Cluster)
	}
	if got, want := ta.stdout.String(), "cluster edge (router)\ncluster lab (kubernetes)\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	seen = nil
	ta.stdout.Reset()
	if err := ta.app.perCluster(context.Background(), &f, []string{"node2", "router", "node1"}, false, run); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(seen, []string{"edge:router", "lab:node2,node1"}) {
		t.Errorf("runs %q", seen)
	}
	seen = nil
	ta.stdout.Reset()
	if err := ta.app.perCluster(context.Background(), &f, []string{"node1"}, false, run); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(seen, []string{"lab:node1"}) || ta.stdout.Len() != 0 {
		t.Errorf("runs %q, stdout %q", seen, ta.stdout)
	}
	if err := ta.app.perCluster(context.Background(), &f, []string{"node9"}, false, run); err == nil || err.Error() != "no pool of the fleet site lists the node node9" {
		t.Errorf("a node of no cluster = %v", err)
	}
}

func TestFleetNamesTheSecretsFile(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, strings.Replace(twoClusters, "spec:\n  images:", "spec:\n  secrets: {file: {path: s.json}}\n  images:", 1))
	cf := flavor.ClusterFlags{Inventory: path}
	got, err := ta.app.secretsPath(context.Background(), flavor.SecretsFlags{Cluster: &cf})
	if err != nil || got != filepath.Join(ta.dir, "s.json") {
		t.Errorf("secrets path = %q, %v", got, err)
	}
	got, err = ta.app.secretsPath(context.Background(), flavor.SecretsFlags{Path: "other.json", Cluster: &cf})
	if err != nil || got != "other.json" {
		t.Errorf("secrets path with --secrets = %q, %v", got, err)
	}
}

func TestFleetSecretRefIsRefused(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, strings.Replace(twoClusters, "spec:\n  images:", "spec:\n  secrets: {secretRef: {name: site}}\n  images:", 1))
	cf := flavor.ClusterFlags{Inventory: path}
	_, err := ta.app.secretsPath(context.Background(), flavor.SecretsFlags{Cluster: &cf})
	const want = "Fleet site: spec.secrets.secretRef names a Kubernetes Secret, which only the chalkos controller reads; give chalkctl the secrets file with --secrets"
	if err == nil || err.Error() != want {
		t.Errorf("secrets path = %v, want %q", err, want)
	}
}

func TestContractOfAnotherFlavorIsRefused(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	writeImageDir(t, filepath.Join(ta.dir, "images", "node-metal"), "node-metal", "metal", testRootHash, false)
	writeFile(t, filepath.Join(ta.dir, "images", "node-metal", "metadata.json"),
		`{"schemaVersion": 0, "id": "chalkos", "name": "node-metal", "platform": "metal", "flavor": "router", "rootHash": "`+testRootHash+`", "kinds": []}`)
	err := ta.run(context.Background(), []string{"validate", "node1", "--inventory", path})
	const want = "Cluster lab: the image node-metal of StaticMachinePool lab carries the flavor router, not kubernetes; every image of a cluster carries the cluster's flavor"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("validate = %v, want %q", err, want)
	}
}

// TestFleetDocumentsInADirectory reads the fleet documents of every *.yaml file of the directory
// --inventory names.
func TestFleetDocumentsInADirectory(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	docs := strings.SplitN(testFleetYAML, "---\n", 2)
	writeFile(t, filepath.Join(ta.dir, "fleet", "fleet.yaml"), strings.Replace(docs[0], "directory: images/test-metal", "directory: ../images/test-metal", 1))
	writeFile(t, filepath.Join(ta.dir, "fleet", "lab.yaml"), strings.ReplaceAll(strings.ReplaceAll(docs[1], "[cluster.yaml]", "[../cluster.yaml]"), "[nodes/n1.yaml]", "[../nodes/n1.yaml]"))
	if err := ta.run(context.Background(), []string{"validate", "--inventory", filepath.Join(ta.dir, "fleet")}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "n1: valid") {
		t.Errorf("stdout = %q", ta.stdout)
	}
}
