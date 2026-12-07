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

// smallestFleet is the fleet documents of a cluster of three nodes on one metal image.
const smallestFleet = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: cluster}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
  secrets: {file: {path: secrets.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: cluster}
spec:
  flavor: chalktest
  files: [cluster/*.yaml]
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

// smallest writes the smallest fleet with its files into a new directory and returns it.
func smallest(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", smallestFleet)
	write(t, dir, "cluster/c.yaml", "apiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: c}\nspec: {data: {}}\n")
	for _, n := range []string{"cp1", "cp2", "cp3"} {
		write(t, dir, "nodes/"+n+".yaml", host)
	}
	return dir
}

func TestLoadTheSmallestFleet(t *testing.T) {
	dir := smallest(t)
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"))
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
	if c.Spec.Flavor != "chalktest" || s.Fleet.Spec.Secrets.File.Path != filepath.Join(dir, "secrets.age") {
		t.Fatalf("flavor %q, secrets %+v", c.Spec.Flavor, s.Fleet.Spec.Secrets.File)
	}
	if _, err := s.Cluster("edge"); err == nil || err.Error() != "the fleet has no cluster edge; its clusters are cluster" {
		t.Errorf("Cluster(edge) = %v", err)
	}
	if _, err := s.NodeCluster("w9"); err == nil || err.Error() != "no pool of the fleet cluster lists the node w9" {
		t.Errorf("NodeCluster(w9) = %v", err)
	}
}

// fleetDoc, clusterDoc and poolDoc are documents of the kinds for the refusal cases.
func fleetDoc(name, spec string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Fleet\nmetadata: {name: " + name + "}\nspec: " + spec + "\n"
}

func clusterDoc(name, spec string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: " + name + "}\nspec: " + spec + "\n"
}

func poolDoc(name, cluster, image, machines string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: " + name + "}\nspec: {clusterRef: {name: " + cluster + "}, imageName: " + image + ", machines: " + machines + "}\n"
}

// machineDoc is a standalone Machine document of the pool.
func machineDoc(name, pool, spec string) string {
	return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Machine\nmetadata: {name: " + name +
		"}\nspec:\n  poolRef: {name: " + pool + "}\n" + spec
}

// images is a Fleet spec with the image node-metal.
const images = "{images: {node-metal: {source: {directory: images/node-metal}}}}"

func join(docs ...string) string { return strings.Join(docs, "---\n") }

// TestLoadRefuses refuses each set the checks of fleet documents do not accept. Each case's files
// are written into a directory that is the test's working directory; chalkos.yaml is loaded when
// the case has it, else the directory.
func TestLoadRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no Fleet": {map[string]string{"chalkos.yaml": join(clusterDoc("lab", "{}"), poolDoc("cp", "lab", "node-metal", "{n1: {}}"))},
			"chalkos.yaml holds no Fleet; fleet documents hold exactly one"},
		"two Fleets": {map[string]string{"fleet.yaml": fleetDoc("a", images), "other.yaml": fleetDoc("b", images)},
			"fleet.yaml and other.yaml both hold a Fleet; fleet documents hold exactly one"},
		"an Inventory": {map[string]string{"chalkos.yaml": "apiVersion: chalkctl.chalkos.dev/v1alpha1\nkind: Inventory\nmetadata: {name: lab}\nspec: {}\n"},
			`chalkos.yaml: Inventory "lab" is no fleet document; chalkctl reads Fleet, Cluster, MachinePool and Machine documents of fleet.chalkos.dev/v1alpha1`},
		"a controller kind": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Provision\nmetadata: {name: w}\nspec: {}\n")},
			`Provision "w" is read by the chalkos controller; chalkctl reads Fleet, Cluster, MachinePool and Machine documents`},
		"the old StaticMachinePool kind": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{}"),
			"apiVersion: fleet.chalkos.dev/v1alpha1\nkind: StaticMachinePool\nmetadata: {name: cp}\nspec: {clusterRef: {name: lab}, imageName: node-metal, nodes: {}}\n")},
			`StaticMachinePool "cp": StaticMachinePool is now MachinePool, and its nodes are its machines`},
		"a config document in a directory": {map[string]string{"fleet.yaml": fleetDoc("f", images), "cluster.yaml": "apiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {}\n"},
			`cluster.yaml: Host "default" of chalkos.dev/v1alpha1 is a config document; reference it from files`},
		"another version": {map[string]string{"chalkos.yaml": strings.Replace(fleetDoc("f", images), "v1alpha1", "v1beta1", 1)},
			`chalkos.yaml: Fleet "f" of fleet.chalkos.dev/v1beta1: chalkctl reads fleet.chalkos.dev/v1alpha1`},
		"Fleet.spec.paused": {map[string]string{"chalkos.yaml": fleetDoc("cluster", "{paused: true}")},
			"Fleet cluster: spec.paused is read by the chalkos controller; chalkctl refuses it"},
		"Fleet.spec.management": {map[string]string{"chalkos.yaml": fleetDoc("cluster", "{management: Managed}")},
			"Fleet cluster: spec.management is read by the chalkos controller; chalkctl refuses it"},
		"Cluster.spec.paused": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("cluster", "{paused: true}"))},
			"Cluster cluster: spec.paused is read by the chalkos controller; chalkctl refuses it"},
		"Cluster.spec.fleetRef": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("cluster", "{fleetRef: {name: f}}"))},
			"Cluster cluster: spec.fleetRef: a fleet's documents hold one Fleet, so a Cluster names none"},
		"machineConfigRef in files": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("cluster", "{files: [{machineConfigRef: {name: x}}]}"))},
			"Cluster cluster: spec.files[0] names a MachineConfig, which the chalkos controller reads; give chalkctl a path or glob"},
		"two clusters of one name": {map[string]string{"a.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{}")), "b.yaml": clusterDoc("lab", "{}")},
			"Cluster lab is declared twice: a.yaml and b.yaml"},
		"two pools of one name": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{}"), poolDoc("cp", "lab", "node-metal", "{n1: {}}"), poolDoc("cp", "lab", "node-metal", "{n2: {}}"))},
			"MachinePool cp is declared twice"},
		"a node in two pools": {map[string]string{
			"fleet.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{}"), clusterDoc("edge", "{}")),
			"edge.yaml":  poolDoc("edge", "edge", "node-metal", "{router: {}, node2: {}}"),
			"lab.yaml":   poolDoc("lab", "lab", "node-metal", "{node1: {}, node2: {}}"),
		}, "lab.yaml: MachinePool lab: node2 is listed in MachinePool edge too (edge.yaml); a machine belongs to one pool"},
		"an unknown clusterRef": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), poolDoc("cp", "lab", "node-metal", "{n1: {}}"))},
			"MachinePool cp: clusterRef names the cluster lab, which the fleet does not declare"},
		"an unknown dependsOn": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{dependsOn: [{name: edge}]}"))},
			"Cluster lab: dependsOn names the cluster edge, which the fleet does not declare"},
		"a dependsOn cycle": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("a", "{dependsOn: [{name: b}]}"), clusterDoc("b", "{dependsOn: [{name: a}]}"))},
			"Cluster a: dependsOn forms a cycle: a → b → a"},
		"an unknown imageName": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{}"), poolDoc("cp", "lab", "node-gpu", "{n1: {}}"))},
			"MachinePool cp: imageName names node-gpu, which the Fleet's images do not define"},
		"two image sources": {map[string]string{"chalkos.yaml": fleetDoc("f", "{images: {node-metal: {source: {directory: x, oci: y}}}}")},
			"the image node-metal names both directory and oci as its source; name exactly one"},
		"a bad OCI reference": {map[string]string{"chalkos.yaml": fleetDoc("f", `{images: {node-metal: {source: {oci: "Not A Ref"}}}}`)},
			"the image node-metal:"},
		"a bad trial": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("cluster", "{rollout: {trial: soon}}"))},
			`Cluster cluster: rollout.trial "soon" is no duration, such as 10m`},
		"stopOnFailure false": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("cluster", "{rollout: {stopOnFailure: false}}"))},
			"Cluster cluster: rollout.stopOnFailure: chalkctl stops a run at its first failure, so false is refused"},
		"secrets of two sources": {map[string]string{"chalkos.yaml": fleetDoc("f", "{secrets: {file: {path: s.age}, secretRef: {name: s}}}")},
			"/spec/secrets"},
		"a Machine naming no declared pool": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{}"),
			poolDoc("cp", "lab", "node-metal", "{n1: {}}"), machineDoc("x1", "nopool", "  address: 10.0.0.9\n"))},
			"Machine x1: poolRef names the pool nopool, which the fleet does not declare"},
		"a machine declared inline and as a Machine": {map[string]string{
			"fleet.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{}"), poolDoc("cp", "lab", "node-metal", "{n1: {}}")),
			"n1.yaml":    machineDoc("n1", "cp", "  address: 10.0.0.9\n"),
		}, "n1.yaml: Machine n1: n1 is declared twice: here and in fleet.yaml"},
		"a misspelled field": {map[string]string{"chalkos.yaml": join(fleetDoc("f", images), clusterDoc("lab", "{}"), poolDoc("cp", "lab", "node-metal", "{n1: {adress: x}}"))},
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
			if _, err := Load(t.Context(), path); err == nil || !strings.Contains(err.Error(), tc.want) {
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
	write(t, dir, "machines.yaml", machineDoc("w2", "nodes", "  address: 10.0.0.22\n  files: [nodes/w2.yaml]\n"))
	s, err := Load(t.Context(), dir)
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
	write(t, dir, "chalkos.yaml", join(fleetDoc("f", images), clusterDoc("lab", "{}"),
		poolDoc("cp", "lab", "node-metal", "{n1: {}}"), machineDoc("n2", "cp", "  address: 10.0.0.9\n")))
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"))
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

// TestLoadDirectoryReadsEveryYAMLFile reads the *.yaml files of a directory and nothing else.
func TestLoadDirectoryReadsEveryYAMLFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "fleet.yaml", join(fleetDoc("f", images), clusterDoc("lab", "{}")))
	write(t, dir, "pools.yaml", poolDoc("cp", "lab", "node-metal", "{n1: {}}"))
	write(t, dir, "sub/more.yaml", poolDoc("w", "lab", "node-metal", "{n2: {}}"))
	write(t, dir, "notes.txt", "not yaml: [")
	s, err := Load(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("lab")
	if got := c.NodeNames(); !slices.Equal(got, []string{"n1"}) {
		t.Errorf("nodes %v", got)
	}
	if s.Path != dir {
		t.Errorf("path %s", s.Path)
	}
}

// TestLoadDirectoryRefusesADanglingYAMLFile reports a *.yaml file that cannot be read, here a
// symlink to nothing, instead of reading the fleet without it, and still skips directories.
func TestLoadDirectoryRefusesADanglingYAMLFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "fleet.yaml", join(fleetDoc("f", images), clusterDoc("lab", "{}"), poolDoc("cp", "lab", "node-metal", "{n1: {}}")))
	if err := os.Mkdir(filepath.Join(dir, "dir.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing.yaml"), filepath.Join(dir, "pools.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "pools.yaml") {
		t.Fatalf("got %v, want an error naming pools.yaml", err)
	}
}

// TestDependsOnOrder orders clusters after those they depend on, ties in name order.
func TestDependsOnOrder(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", join(fleetDoc("f", images),
		clusterDoc("lab", "{dependsOn: [{name: edge}]}"), clusterDoc("edge", "{}"),
		clusterDoc("db", "{dependsOn: [{name: lab}]}"), clusterDoc("aa", "{}")))
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ClusterNames(); !slices.Equal(got, []string{"aa", "edge", "lab", "db"}) {
		t.Errorf("order %v", got)
	}
}

// TestPathsAreRelativeToTheDeclaringFile resolves each document's paths against its own file's
// directory.
func TestPathsAreRelativeToTheDeclaringFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "site/fleet.yaml", fleetDoc("f", images))
	write(t, dir, "site/lab.yaml", join(clusterDoc("lab", "{files: [../lab/*.yaml]}"), poolDoc("cp", "lab", "node-metal", "{n1: {}}")))
	write(t, dir, "lab/a.yaml", host)
	s, err := Load(t.Context(), filepath.Join(dir, "site"))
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
	if got := s.Fleet.Spec.Images["node-metal"].Source.Directory; got != filepath.Join(dir, "site", "images", "node-metal") {
		t.Errorf("image directory %s", got)
	}
}

// TestRollout narrows a cluster's rollout by its pool's.
func TestRollout(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", join(fleetDoc("f", images),
		clusterDoc("lab", "{rollout: {maxUnavailable: 3, trial: 10m, allowDisruption: true}}"),
		poolDoc("cp", "lab", "node-metal", "{n1: {}}"),
		"apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: w}\nspec: {clusterRef: {name: lab}, imageName: node-metal, rollout: {maxUnavailable: 1, trial: 1h}, machines: {n2: {}}}\n"))
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"))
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

// A Cluster without a rotationPolicy takes the Fleet's; its own narrows it.
func TestRotationPolicyNarrowed(t *testing.T) {
	dir := smallest(t)
	docs := strings.Replace(smallestFleet, "  secrets: {file: {path: secrets.age}}\n", "  secrets: {file: {path: secrets.age}}\n  rotationPolicy: {auto: true}\n", 1)
	write(t, dir, "chalkos.yaml", docs)
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("cluster")
	if !c.RotationPolicy().Auto {
		t.Error("the cluster does not take the Fleet's rotationPolicy")
	}
	write(t, dir, "chalkos.yaml", strings.Replace(docs, "  flavor: chalktest\n", "  flavor: chalktest\n  rotationPolicy: {auto: false}\n", 1))
	if s, err = Load(t.Context(), filepath.Join(dir, "chalkos.yaml")); err != nil {
		t.Fatal(err)
	}
	if c, _ = s.Cluster("cluster"); c.RotationPolicy().Auto {
		t.Error("the cluster's own rotationPolicy does not narrow the Fleet's")
	}
}
