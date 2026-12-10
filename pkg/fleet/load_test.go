package fleet

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// write writes a file below dir, making its directory.
func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// smallestCluster is the documents of a cluster of three nodes on one metal image.
const smallestCluster = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: cluster}
spec:
  flavor: chalktest
  images:
    node-metal: {source: {directory: images/node-metal}}
  files: [cluster/*.yaml]
  secrets: {file: {path: secrets.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: control-plane}
spec:
  clusterRef: {name: cluster}
  imageName: node-metal
  machines:
    cp1: {address: 192.168.1.11, files: [nodes/cp1.yaml]}
    cp2: {address: 192.168.1.12, files: [nodes/cp2.yaml]}
    cp3: {address: 192.168.1.13, files: [nodes/cp3.yaml]}
`

// host is a node's file of a Host document.
const host = "apiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {}\n"

// smallest writes the smallest cluster with its files into a new directory and returns it.
func smallest(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", smallestCluster)
	write(t, dir, "cluster/c.yaml", "apiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: c}\nspec: {data: {}}\n")
	for _, n := range []string{"cp1", "cp2", "cp3"} {
		write(t, dir, "nodes/"+n+".yaml", host)
	}
	return dir
}

func TestLoadTheSmallestCluster(t *testing.T) {
	dir := smallest(t)
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ClusterNames(); !slices.Equal(got, []string{"cluster"}) {
		t.Fatalf("clusters %v", got)
	}
	c, _ := s.Cluster("cluster")
	if got := c.NodeNames(); !slices.Equal(got, []string{"cp1", "cp2", "cp3"}) {
		t.Fatalf("nodes %v", got)
	}
	if c.Spec.Flavor != "chalktest" || c.SecretsFile() != filepath.Join(dir, "secrets.age") {
		t.Fatalf("flavor %q, secrets %q", c.Spec.Flavor, c.SecretsFile())
	}
	if _, err := s.Cluster("edge"); err == nil || err.Error() != "the documents declare no Cluster edge (they have: cluster)" {
		t.Errorf("Cluster(edge) = %v", err)
	}
	if _, err := s.NodeCluster("w9"); err == nil || err.Error() != "no pool of the documents lists the node w9" {
		t.Errorf("NodeCluster(w9) = %v", err)
	}
}

// clusterDoc, poolDoc and machineDoc are documents of the kinds for the refusal cases.
func clusterDoc(name, spec string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: " + name + "}\nspec: " + spec + "\n"
}

func poolDoc(name, cluster, image, machines string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: " + name + "}\nspec: {clusterRef: {name: " + cluster + "}, imageName: " + image + ", machines: " + machines + "}\n"
}

// machineDoc is a standalone Machine document of the cluster and pool.
func machineDoc(name, cluster, pool, spec string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Machine\nmetadata: {name: " + name +
		"}\nspec:\n  clusterRef: {name: " + cluster + "}\n  poolRef: {name: " + pool + "}\n" + spec
}

// nodeMetal is the images of a Cluster with the image node-metal.
const nodeMetal = "{node-metal: {source: {directory: images/node-metal}}}"

// images is a Cluster spec with the image node-metal.
const images = "{images: " + nodeMetal + "}"

func join(docs ...string) string { return strings.Join(docs, "---\n") }

// machineConfigDoc is a MachineConfig of the name with a Host document of the same name.
func machineConfigDoc(name string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachineConfig\nmetadata: {name: " + name + "}\nspec:\n  documents:\n    - {apiVersion: chalkos.dev/v1alpha1, kind: Host, metadata: {name: " + name + "}, spec: {}}\n"
}

// TestLoadRefuses refuses each set of documents the checks do not accept. Each case's files are
// written into a directory that is the test's working directory; chalkos.yaml is loaded when the
// case has it, else the directory.
func TestLoadRefuses(t *testing.T) {
	lab := clusterDoc("lab", images)
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"a Fleet": {map[string]string{"chalkos.yaml": "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Fleet\nmetadata: {name: site}\nspec: {}\n"},
			"chalkos.yaml: Fleet site: the Fleet kind is gone; move spec.images and spec.secrets onto each Cluster and name shared files in each Cluster's spec.files"},
		"a controller kind": {map[string]string{"chalkos.yaml": join(lab, "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Provision\nmetadata: {name: w}\nspec: {}\n")},
			`Provision "w" is read by the chalkos controller; chalkctl reads Cluster, MachinePool, Machine and MachineConfig documents`},
		"an Endpoint object": {map[string]string{"chalkos.yaml": join(lab, "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: prod-api}\nspec: {clusterRef: {name: lab}, name: api, addresses: [192.0.2.10]}\n")},
			`Endpoint "prod-api" is read by the chalkos controller`},
		"an unknown kind": {map[string]string{"chalkos.yaml": join(lab, "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Gadget\nmetadata: {name: cp}\nspec: {}\n")},
			`chalkos.yaml: does not accept kind "Gadget" of apiVersion "fleet.chalkos.dev/v1alpha1"`},
		"a config document in a directory": {map[string]string{"lab.yaml": lab, "cluster.yaml": "apiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {}\n"},
			`cluster.yaml: Host "default" of chalkos.dev/v1alpha1 is a config document; reference it from files`},
		"another version": {map[string]string{"chalkos.yaml": strings.Replace(lab, "v1alpha1", "v1beta1", 1)},
			`chalkos.yaml: Cluster "lab" of fleet.chalkos.dev/v1beta1: chalkctl reads fleet.chalkos.dev/v1alpha1`},
		"Cluster.spec.paused": {map[string]string{"chalkos.yaml": clusterDoc("cluster", "{paused: true}")},
			"Cluster cluster: spec.paused is read by the chalkos controller; chalkctl refuses it"},
		"Cluster.spec.management": {map[string]string{"chalkos.yaml": clusterDoc("cluster", "{management: Managed}")},
			"Cluster cluster: spec.management is read by the chalkos controller; chalkctl refuses it"},
		"machineConfigRef in files": {map[string]string{"chalkos.yaml": clusterDoc("cluster", "{files: [{machineConfigRef: {name: x}}]}")},
			"Cluster cluster: spec.files[0] names a MachineConfig; name it in configs: [{name: x}]"},
		"machineConfigRef in a pool's machines": {map[string]string{"chalkos.yaml": join(lab, poolDoc("cp", "lab", "node-metal", "{n1: {files: [{machineConfigRef: {name: n1}}]}}"))},
			"MachinePool cp: spec.machines.n1.files[0] names a MachineConfig; name it in configs: [{name: n1}]"},
		"a MachineConfig of a cluster document": {map[string]string{"chalkos.yaml": join(lab, "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachineConfig\nmetadata: {name: lab}\nspec:\n  documents:\n    - {apiVersion: chalkos.dev/v1alpha1, kind: Host, metadata: {name: default}}\n    - {apiVersion: fleet.chalkos.dev/v1alpha1, kind: MachinePool, metadata: {name: lab}}\n")},
			"chalkos.yaml: MachineConfig lab: documents[1] is a MachinePool, a cluster document; declare it at the top level"},
		"a MachineConfig of no document": {map[string]string{"chalkos.yaml": join(lab, "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachineConfig\nmetadata: {name: lab}\nspec: {documents: []}\n")},
			"/spec/documents"},
		"two MachineConfigs of one name": {map[string]string{"a.yaml": join(lab, machineConfigDoc("common")), "b.yaml": machineConfigDoc("common")},
			"MachineConfig common is declared twice: a.yaml and b.yaml"},
		"configs naming no MachineConfig": {map[string]string{"chalkos.yaml": join(lab, poolDoc("cp", "lab", "node-metal", "{n1: {}, node2: {configs: [{name: node2}]}}"))},
			"chalkos.yaml: MachinePool cp: machines.node2.configs[0] names the MachineConfig node2, which the cluster files do not declare"},
		"a Cluster's configs naming no MachineConfig": {map[string]string{"chalkos.yaml": clusterDoc("lab", "{configs: [{name: common}]}")},
			"chalkos.yaml: Cluster lab: configs[0] names the MachineConfig common, which the cluster files do not declare"},
		"two clusters of one name": {map[string]string{"a.yaml": lab, "b.yaml": clusterDoc("lab", "{}")},
			"Cluster lab is declared twice: a.yaml and b.yaml"},
		"two pools of one name": {map[string]string{"chalkos.yaml": join(lab, poolDoc("cp", "lab", "node-metal", "{n1: {}}"), poolDoc("cp", "lab", "node-metal", "{n2: {}}"))},
			"MachinePool cp is declared twice"},
		"a node in two pools": {map[string]string{
			"clusters.yaml": join(lab, clusterDoc("edge", images)),
			"edge.yaml":     poolDoc("edge", "edge", "node-metal", "{router: {}, node2: {}}"),
			"lab.yaml":      poolDoc("lab", "lab", "node-metal", "{node1: {}, node2: {}}"),
		}, "lab.yaml: MachinePool lab: node2 is listed in MachinePool edge too (edge.yaml); a machine belongs to one pool"},
		"an unknown clusterRef": {map[string]string{"chalkos.yaml": poolDoc("cp", "lab", "node-metal", "{n1: {}}")},
			"MachinePool cp: clusterRef names the cluster lab, which the documents do not declare"},
		"Cluster.spec.dependsOn": {map[string]string{"chalkos.yaml": clusterDoc("db", "{dependsOn: [{name: infra}]}")},
			"chalkos.yaml: Cluster db: spec.dependsOn is gone: chalkctl runs each command on one cluster; run the clusters' commands in the order they need"},
		"an unknown imageName": {map[string]string{"chalkos.yaml": join(lab, poolDoc("cp", "lab", "node-gpu", "{n1: {}}"))},
			"MachinePool cp: imageName names node-gpu, which the images of Cluster lab do not define"},
		"two image sources": {map[string]string{"chalkos.yaml": clusterDoc("lab", "{images: {node-metal: {source: {directory: x, oci: y}}}}")},
			"the image node-metal names both directory and oci as its source; name exactly one"},
		"a bad OCI reference": {map[string]string{"chalkos.yaml": clusterDoc("lab", `{images: {node-metal: {source: {oci: "Not A Ref"}}}}`)},
			"Cluster lab: the image node-metal:"},
		"a bad trial": {map[string]string{"chalkos.yaml": clusterDoc("cluster", "{rollout: {trial: soon}}")},
			`Cluster cluster: rollout.trial "soon" is no duration, such as 10m`},
		"stopOnFailure false": {map[string]string{"chalkos.yaml": clusterDoc("cluster", "{rollout: {stopOnFailure: false}}")},
			"Cluster cluster: rollout.stopOnFailure: chalkctl stops a run at its first failure, so false is refused"},
		"secrets of two sources": {map[string]string{"chalkos.yaml": clusterDoc("lab", "{secrets: {file: {path: s.age}, secretRef: {name: s}}}")},
			"/spec/secrets"},
		"a bootstrap client of two sources": {map[string]string{"chalkos.yaml": clusterDoc("lab", "{bootstrapClients: [{file: {path: c.pem}, secretRef: {name: c}}]}")},
			"/spec/bootstrapClients/0"},
		"a bootstrap client of no source": {map[string]string{"chalkos.yaml": clusterDoc("lab", "{bootstrapClients: [{}]}")},
			"/spec/bootstrapClients/0"},
		"a Machine naming no declared pool": {map[string]string{"chalkos.yaml": join(lab,
			poolDoc("cp", "lab", "node-metal", "{n1: {}}"), machineDoc("x1", "lab", "nopool", "  address: 10.0.0.9\n"))},
			"Machine x1: poolRef names the pool nopool, which the documents do not declare"},
		"a Machine without clusterRef": {map[string]string{"chalkos.yaml": join(lab, poolDoc("cp", "lab", "node-metal", "{n1: {}}"),
			"apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Machine\nmetadata: {name: x1}\nspec: {poolRef: {name: cp}}\n")},
			"clusterRef"},
		"a machine declared inline and as a Machine": {map[string]string{
			"lab.yaml": join(lab, poolDoc("cp", "lab", "node-metal", "{n1: {}}")),
			"n1.yaml":  machineDoc("n1", "lab", "cp", "  address: 10.0.0.9\n"),
		}, "n1.yaml: Machine n1: n1 is declared twice: here and in lab.yaml"},
		"a misspelled field": {map[string]string{"chalkos.yaml": join(lab, poolDoc("cp", "lab", "node-metal", "{n1: {adress: x}}"))},
			"adress"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, content := range tc.files {
				write(t, dir, f, content)
			}
			t.Chdir(dir)
			path := "."
			if _, ok := tc.files["chalkos.yaml"]; ok {
				path = "chalkos.yaml"
			}
			if _, err := Load(t.Context(), path, Options{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load = %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

// TestLoadReadsMachineDocuments merges a Machine document into the pool it names, its paths
// relative to its own file.
func TestLoadReadsMachineDocuments(t *testing.T) {
	dir := homelabDir(t)
	write(t, dir, "nodes/w2.yaml", nodeFile("w2", "worker", "10.0.0.22"))
	write(t, dir, "machines.yaml", machineDoc("w2", "homelab", "nodes", "  address: 10.0.0.22\n  files: [nodes/w2.yaml]\n"))
	s, err := Load(t.Context(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cluster("homelab")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.NodeNames(), []string{"cp1", "w1", "w2"}; !slices.Equal(got, want) {
		t.Fatalf("nodes = %v, want %v", got, want)
	}
	if got := c.Pool("w2").Spec.Machines["w2"].Address; got != "10.0.0.22" {
		t.Fatalf("w2's address = %q, want 10.0.0.22", got)
	}
	files, err := c.Files("w2")
	if err != nil {
		t.Fatal(err)
	}
	if last := files[len(files)-1]; last != filepath.Join(dir, "nodes/w2.yaml") {
		t.Fatalf("w2's last file = %s, want its own, relative to machines.yaml", last)
	}
	if got, want := c.Declaration("w2"), "Machine w2 ("+filepath.Join(dir, "machines.yaml")+")"; got != want {
		t.Fatalf("Declaration(w2) = %q, want %q", got, want)
	}
	if got, want := c.Declaration("cp1"), "MachinePool nodes ("+filepath.Join(dir, "chalkos.yaml")+")"; got != want {
		t.Fatalf("Declaration(cp1) = %q, want %q", got, want)
	}
	if got, want := c.DeclaredIn("w2"), filepath.Join(dir, "machines.yaml"); got != want {
		t.Fatalf("DeclaredIn(w2) = %q, want %q", got, want)
	}
	if got, want := c.DeclaredIn("cp1"), filepath.Join(dir, "chalkos.yaml"); got != want {
		t.Fatalf("DeclaredIn(cp1) = %q, want %q", got, want)
	}
}

// TestDeclarationOfAMachineBesideItsPool names a Machine document as such when the file of its
// pool holds it too.
func TestDeclarationOfAMachineBesideItsPool(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", join(clusterDoc("lab", images),
		poolDoc("cp", "lab", "node-metal", "{n1: {}}"), machineDoc("n2", "lab", "cp", "  address: 10.0.0.9\n")))
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("lab")
	file := filepath.Join(dir, "chalkos.yaml")
	if got, want := c.Declaration("n2"), "Machine n2 ("+file+")"; got != want {
		t.Errorf("Declaration(n2) = %q, want %q", got, want)
	}
	if got, want := c.Declaration("n1"), "MachinePool cp ("+file+")"; got != want {
		t.Errorf("Declaration(n1) = %q, want %q", got, want)
	}
	if got := c.Declaration("n9"); got != "" {
		t.Errorf("Declaration(n9) = %q, want none", got)
	}
}

// TestLoadDirectoryRefusesADanglingYAMLFile reports a *.yaml file that cannot be read, here a
// symlink to nothing, instead of reading the documents without it, and still skips directories.
func TestLoadDirectoryRefusesADanglingYAMLFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "lab.yaml", join(clusterDoc("lab", images), poolDoc("cp", "lab", "node-metal", "{n1: {}}")))
	if err := os.Mkdir(filepath.Join(dir, "dir.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing.yaml"), filepath.Join(dir, "pools.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(t.Context(), dir, Options{}); err == nil || !strings.Contains(err.Error(), "pools.yaml") {
		t.Fatalf("got %v, want an error naming pools.yaml", err)
	}
}

// TestClustersInNameOrder names the clusters in name order.
func TestClustersInNameOrder(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", join(clusterDoc("lab", "{}"), clusterDoc("edge", "{}"), clusterDoc("db", "{}"), clusterDoc("aa", "{}")))
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ClusterNames(); !slices.Equal(got, []string{"aa", "db", "edge", "lab"}) {
		t.Errorf("order %v", got)
	}
}

// TestPathsAreRelativeToTheDeclaringFile resolves each document's paths against its own file's
// directory.
func TestPathsAreRelativeToTheDeclaringFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "site/lab.yaml", clusterDoc("lab", "{images: "+nodeMetal+", files: [../lab/*.yaml]}"))
	write(t, dir, "site/pools.yaml", poolDoc("cp", "lab", "node-metal", "{n1: {}}"))
	write(t, dir, "lab/a.yaml", host)
	s, err := Load(t.Context(), filepath.Join(dir, "site"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("lab")
	files, err := c.Files("n1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(dir, "lab", "a.yaml")}; !slices.Equal(files, want) {
		t.Errorf("files %q, want %q", files, want)
	}
	if img, _ := c.Image("node-metal"); img.Source.Directory != filepath.Join(dir, "site", "images", "node-metal") {
		t.Errorf("image directory %s", img.Source.Directory)
	}
	if got := c.Spec.Images["node-metal"].Source.Directory; got != filepath.Join(dir, "site", "images", "node-metal") {
		t.Errorf("image directory %s", got)
	}
}

// TestBootstrapClients reads the bootstrap clients of a Cluster in order, the paths of files
// relative to the declaring file; BootstrapClientFiles gives the files alone, which chalkctl reads.
func TestBootstrapClients(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "site/lab.yaml", clusterDoc("lab", "{bootstrapClients: [{file: {path: ../bootstrap/prod-installer.pem}}, {secretRef: {name: prod-installer}}, {file: {path: new.pem}}]}"))
	s, err := Load(t.Context(), filepath.Join(dir, "site"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("lab")
	want := []string{filepath.Join(dir, "bootstrap", "prod-installer.pem"), filepath.Join(dir, "site", "new.pem")}
	if got := c.BootstrapClientFiles(); !slices.Equal(got, want) {
		t.Errorf("BootstrapClientFiles = %q, want %q", got, want)
	}
	if got := c.Spec.BootstrapClients[1].SecretRef; got == nil || got.Name != "prod-installer" {
		t.Errorf("the second bootstrap client = %+v", c.Spec.BootstrapClients[1])
	}
}

// TestRollout narrows a cluster's rollout by its pool's.
func TestRollout(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", join(
		clusterDoc("lab", "{images: "+nodeMetal+", rollout: {maxUnavailable: 3, trial: 10m, allowDisruption: true}}"),
		poolDoc("cp", "lab", "node-metal", "{n1: {}}"),
		"apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: w}\nspec: {clusterRef: {name: lab}, imageName: node-metal, rollout: {maxUnavailable: 1, trial: 1h}, machines: {n2: {}}}\n"))
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("lab")
	if got := c.Rollout("n1"); got.MaxUnavailable != 3 || got.Trial != "10m" || !got.AllowDisruption {
		t.Errorf("rollout of n1 %+v", got)
	}
	if got := c.Rollout("n2"); got.MaxUnavailable != 1 || got.Trial != "10m" || got.AllowDisruption {
		t.Errorf("rollout of n2 %+v", got)
	}
}

// A Cluster without a rotationPolicy rotates on its own; its own policy says otherwise.
func TestRotationPolicyDefaultsToAuto(t *testing.T) {
	dir := smallest(t)
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("cluster")
	if !c.RotationPolicy().Auto {
		t.Error("a Cluster without rotationPolicy does not rotate on its own")
	}
	write(t, dir, "chalkos.yaml", strings.Replace(smallestCluster, "  flavor: chalktest\n", "  flavor: chalktest\n  rotationPolicy: {auto: false}\n", 1))
	if s, err = Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{}); err != nil {
		t.Fatal(err)
	}
	if c, _ = s.Cluster("cluster"); c.RotationPolicy().Auto {
		t.Error("the cluster's own rotationPolicy is lost")
	}
}

const twoClustersYAML = `
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: infra}
spec:
  images: {plain-metal: {source: {directory: images/plain-metal}}}
  files: [site/*.yaml]
  secrets: {file: {path: secrets/infra.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: db}
spec:
  images: {db-metal: {source: {oci: ghcr.io/example/db-metal:v1}}}
  files: [site/*.yaml]
  secrets: {file: {path: secrets/db.age}}
  rotationPolicy: {auto: false}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: db}
spec:
  clusterRef: {name: db}
  imageName: db-metal
  machines: {db1: {address: 192.0.2.11}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Machine
metadata: {name: db2}
spec: {clusterRef: {name: db}, poolRef: {name: db}, address: 192.0.2.12}
`

// One file of documents holds two Clusters; each is built on its own, with its images, secrets,
// pools and machines, and gives none of the other's.
func TestLoadAFileOfTwoClusters(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", twoClustersYAML)
	docs, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := docs.ClusterNames(); !slices.Equal(got, []string{"db", "infra"}) {
		t.Errorf("ClusterNames = %v", got)
	}
	db, err := docs.Cluster("db")
	if err != nil {
		t.Fatal(err)
	}
	if img, err := db.Image("db-metal"); err != nil || img.Source.OCI != "ghcr.io/example/db-metal:v1" {
		t.Errorf("Image(db-metal) = %+v, %v", img, err)
	}
	if _, err := db.Image("plain-metal"); err == nil || err.Error() != "the images of Cluster db define no plain-metal" {
		t.Errorf("Cluster db gives the image of Cluster infra: %v", err)
	}
	if got, want := db.SecretsFile(), filepath.Join(dir, "secrets/db.age"); got != want {
		t.Errorf("SecretsFile = %q, want %q", got, want)
	}
	if got := db.NodeNames(); !slices.Equal(got, []string{"db1", "db2"}) {
		t.Errorf("db's nodes = %v", got)
	}
	if db.RotationPolicy().Auto {
		t.Error("rotationPolicy.auto: false of db is lost")
	}
	infra, _ := docs.Cluster("infra")
	if !infra.RotationPolicy().Auto {
		t.Error("a Cluster without rotationPolicy rotates on its own by default")
	}
	if got := infra.NodeNames(); len(got) != 0 {
		t.Errorf("infra's nodes = %v", got)
	}
	if _, err := docs.Cluster("nope"); err == nil || !strings.Contains(err.Error(), "the documents declare no Cluster nope (they have: db, infra)") {
		t.Errorf("Cluster(nope) = %v", err)
	}
	if c, err := docs.NodeCluster("db2"); err != nil || c.Name() != "db" {
		t.Errorf("NodeCluster(db2) = %v, %v", c, err)
	}
}

// A folder of documents loads its *.yaml and *.yml files in name order and merges them; it does
// not descend into subfolders, which hold the config files Clusters name, and skips other files.
func TestLoadAFolder(t *testing.T) {
	dir := t.TempDir()
	parts := strings.Split(twoClustersYAML, "\n---\n")
	write(t, dir, "10-infra.yaml", parts[0])
	write(t, dir, "20-db.yml", parts[1]+"\n---\n"+parts[2])
	write(t, dir, "30-db-machines.yaml", parts[3])
	write(t, dir, "README.md", "# not documents")
	write(t, dir, "notes.txt", "not yaml: [")
	write(t, dir, "site/node.yaml", "apiVersion: chalkos.dev/v1alpha1\nkind: Hostname\nmetadata: {name: x}\n")
	t.Chdir(dir)
	docs, err := Load(t.Context(), ".", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if docs.Path != dir {
		t.Errorf("Path = %s, want %s", docs.Path, dir)
	}
	db, err := docs.Cluster("db")
	if err != nil {
		t.Fatal(err)
	}
	if got := db.NodeNames(); !slices.Equal(got, []string{"db1", "db2"}) {
		t.Errorf("db's nodes = %v", got)
	}
	if got := docs.Files(); !slices.Equal(got, []string{"10-infra.yaml", "20-db.yml", "30-db-machines.yaml"}) {
		t.Errorf("files read = %v", got)
	}
}

// An object declared twice, in two files of a folder, is refused naming both.
func TestLoadRefusesDuplicatesNamingBothFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.yaml", "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: db}\nspec: {}\n")
	write(t, dir, "b.yml", "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: db}\nspec: {}\n")
	_, err := Load(t.Context(), dir, Options{})
	if err == nil || !strings.Contains(err.Error(), "Cluster db is declared twice: "+filepath.Join(dir, "a.yaml")+" and "+filepath.Join(dir, "b.yml")) {
		t.Errorf("err = %v", err)
	}
}

// References to an unknown Cluster or pool are refused on load, whichever cluster a command
// later builds; so is a Machine whose clusterRef is not its pool's, and a pool's imageName that
// its own Cluster does not define.
func TestLoadChecksEveryReference(t *testing.T) {
	a := clusterDoc("a", "{images: {x: {source: {directory: x}}}}")
	pool := poolDoc("p", "a", "x", "{}")
	for name, tc := range map[string]struct{ yaml, want string }{
		"pool of no cluster": {poolDoc("p", "nope", "x", "{}"),
			"MachinePool p: clusterRef names the cluster nope, which the documents do not declare"},
		"machine of no cluster": {join(a, pool, machineDoc("m", "b", "p", "")),
			"Machine m: clusterRef names the cluster b, which the documents do not declare"},
		"machine of another cluster than its pool's": {join(a, clusterDoc("b", "{}"), pool, machineDoc("m", "b", "p", "")),
			"Machine m: clusterRef names the cluster b, but its pool p is of cluster a"},
		"image of another cluster": {join(a, clusterDoc("b", "{}"), poolDoc("p", "b", "x", "{}")),
			"MachinePool p: imageName names x, which the images of Cluster b do not define"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "chalkos.yaml", tc.yaml)
			_, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
