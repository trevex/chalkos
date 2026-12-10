package fleet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
)

// homelab is cluster files of a control plane and a worker that share cluster/ and run the
// image node-metal, the directory images/node-metal.
const homelab = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: homelab}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
  files: [cluster/*.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: nodes}
spec:
  clusterRef: {name: homelab}
  imageName: node-metal
  machines:
    cp1: {address: 10.0.0.11, files: [nodes/cp1.yaml]}
    w1: {address: 10.0.0.21, files: [nodes/w1.yaml]}
`

const clusterFiles = `apiVersion: demo.example.org/v1alpha1
kind: Site
metadata: {name: default}
spec:
  domain: cluster.local
---
apiVersion: demo.example.org/v1alpha1
kind: Bundle
metadata: {name: monitoring}
spec:
  objects: []
`

// nodeFile is a node's file: its Role of the type, its Host of a hostname in .lab, and
// its uplink at the address.
func nodeFile(name, nodeType, address string) string {
	return "apiVersion: demo.example.org/v1alpha1\nkind: Role\nmetadata: {name: default}\nspec: {type: " + nodeType + "}\n---\n" +
		"apiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {hostname: " + name + ".lab}\n---\n" +
		"apiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-uplink}\nspec: {network: {address: [" + address + "/24]}}\n"
}

// homelabDir writes the homelab's cluster files and files into a new directory and returns it.
func homelabDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", homelab)
	write(t, dir, "cluster/all.yaml", clusterFiles)
	write(t, dir, "nodes/cp1.yaml", nodeFile("cp1", "controlplane", "10.0.0.11"))
	write(t, dir, "nodes/w1.yaml", nodeFile("w1", "worker", "10.0.0.21"))
	return dir
}

// homelabCluster loads the homelab of dir with the filters and returns its cluster.
func homelabCluster(t *testing.T, dir string, filters ...Filter) *Cluster {
	t.Helper()
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{Filters: filters})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cluster("homelab")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func kinds(docs []config.Document) []string {
	var out []string
	for _, d := range docs {
		out = append(out, d.Kind+"/"+d.Name)
	}
	return out
}

func TestNodeDocumentsInLevelOrder(t *testing.T) {
	// The cluster's files, then the pool's and the node's own; a file the cluster names first
	// comes first.
	dir := t.TempDir()
	for name, kind := range map[string]string{"site.yaml": "A", "cluster.yaml": "B", "pool.yaml": "C", "node.yaml": "D"} {
		write(t, dir, name, "apiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: "+strings.ToLower(kind)+"}\nspec: {data: {}}\n")
	}
	write(t, dir, "chalkos.yaml", `
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: c}
spec:
  images: {img: {source: {directory: images/img}}}
  files: [site.yaml, cluster.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: p}
spec:
  clusterRef: {name: c}
  imageName: img
  files: [pool.yaml]
  machines: {n1: {files: [node.yaml]}}
`)
	s, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.NodeCluster("n1")
	nc, err := c.Node("n1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range nc.Documents {
		got = append(got, d.Name)
	}
	if !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Fatalf("documents %v", got)
	}
	if nc.Cluster != "c" || nc.Pool != "p" || nc.ImageName != "img" || nc.ImageDir != filepath.Join(dir, "images/img") {
		t.Fatalf("node config %+v", nc)
	}
}

// secretDoc is a Secret document of the name, as a config file or a MachineConfig holds it.
func secretDoc(name string) string {
	return "{apiVersion: chalkos.dev/v1alpha1, kind: Secret, metadata: {name: " + name + "}, spec: {data: {}}}"
}

// TestNodeConfigsBeforeFiles gives a node, at each level, the MachineConfigs its configs names
// and then its config files; a MachineConfig named twice counts where it comes first. The
// documents of a MachineConfig come from the cluster file that declares it.
func TestNodeConfigsBeforeFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"cluster", "pool", "node"} {
		write(t, dir, "files/"+n+".yaml", secretDoc(n+"-file")+"\n")
	}
	write(t, dir, "chalkos.yaml", `
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: c}
spec:
  images: {img: {source: {directory: images/img}}}
  configs: [{name: common}]
  files: [files/cluster.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: p}
spec:
  clusterRef: {name: c}
  imageName: img
  configs: [{name: pool}, {name: common}]
  files: [files/pool.yaml]
  machines: {n1: {configs: [{name: n1}], files: [files/node.yaml]}}
`)
	mc := func(name string) string {
		return "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachineConfig\nmetadata: {name: " + name + "}\nspec:\n  documents:\n    - " + secretDoc(name+"-config") + "\n"
	}
	write(t, dir, "machineconfigs.yaml", join(mc("common"), mc("pool"), mc("n1")))
	s, err := Load(t.Context(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Cluster("c")
	nc, err := c.Node("n1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range nc.Documents {
		got = append(got, d.Name)
	}
	if want := []string{"common-config", "cluster-file", "pool-config", "pool-file", "n1-config", "node-file"}; !slices.Equal(got, want) {
		t.Fatalf("documents %v, want %v", got, want)
	}
	id := config.ID{APIVersion: config.CoreAPI, Kind: "Secret", Name: "pool-config"}
	if got := nc.DocumentPath(id); got != filepath.Join(dir, "machineconfigs.yaml") {
		t.Errorf("DocumentPath(pool-config) = %q, want the file that declares the MachineConfig", got)
	}
	if got := c.MachineConfigs(); len(got) != 3 || got[0].Name != "common" || got[1].Name != "pool" || got[2].Name != "n1" {
		t.Errorf("MachineConfigs = %v", got)
	}

	write(t, dir, "files/node.yaml", secretDoc("pool-config")+"\n")
	s, err = Load(t.Context(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ = s.Cluster("c")
	want := `node n1: MachineConfig pool (` + filepath.Join(dir, "machineconfigs.yaml") + `) and files/node.yaml both hold Secret "pool-config"`
	if _, err := c.Node("n1"); err == nil || err.Error() != want {
		t.Errorf("Node = %v, want %s", err, want)
	}
}

// TestNode gives a node the documents of its files in order and reads its Host's hostname,
// static addresses and the image its pool names.
func TestNode(t *testing.T) {
	dir := homelabDir(t)
	c := homelabCluster(t, dir)
	cp1, err := c.Node("cp1")
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(cp1.Documents); !slices.Equal(got, []string{"Site/default", "Bundle/monitoring", "Role/default", "Host/default", "Network/10-uplink"}) {
		t.Errorf("documents of cp1 = %q", got)
	}
	if config.Hostname(cp1.Documents) != "cp1.lab" || cp1.ImageName != "node-metal" || cp1.ImageDir != filepath.Join(dir, "images", "node-metal") {
		t.Errorf("cp1 = %+v", cp1)
	}
	if got := cp1.StaticAddresses(); !slices.Equal(got, []string{"10.0.0.11"}) {
		t.Errorf("static addresses = %q", got)
	}
	w1, err := c.Node("w1")
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(w1.Documents); !slices.Equal(got, []string{"Site/default", "Bundle/monitoring", "Role/default", "Host/default", "Network/10-uplink"}) {
		t.Errorf("documents of w1 = %q", got)
	}
	// A Host whose hostname is null, and no Host, leave the hostname empty for the node's name.
	const host = "apiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {hostname: w1.lab}\n---\n"
	for name, file := range map[string]string{
		"a Host without a hostname": strings.Replace(nodeFile("w1", "worker", "10.0.0.21"), "{hostname: w1.lab}", "{hostname: null}", 1),
		"no Host":                   strings.Replace(nodeFile("w1", "worker", "10.0.0.21"), host, "", 1),
	} {
		write(t, dir, "nodes/w1.yaml", file)
		c := homelabCluster(t, dir)
		if w1, err = c.Node("w1"); err != nil || config.Hostname(w1.Documents) != "" {
			t.Errorf("%s: hostname = %q, %v, want none", name, config.Hostname(w1.Documents), err)
		}
	}
	if _, err := c.Node("w9"); err == nil || !strings.Contains(err.Error(), "has no node w9; its nodes are cp1, w1") {
		t.Errorf("Node(w9) = %v", err)
	}
	if docs, err := c.Documents("cp1"); err != nil || len(docs) != 5 {
		t.Errorf("Documents(cp1) = %d documents, %v", len(docs), err)
	}
}

// TestNodeFilters passes a node's documents through the set's filters in their order.
func TestNodeFilters(t *testing.T) {
	dir := homelabDir(t)
	var seen [][]string
	without := func(kind string) Filter {
		return func(docs []config.Document) []config.Document {
			seen = append(seen, kinds(docs))
			var out []config.Document
			for _, d := range docs {
				if d.Kind != kind {
					out = append(out, d)
				}
			}
			return out
		}
	}
	c := homelabCluster(t, dir, without("Bundle"), without("Host"))
	w1, err := c.Node("w1")
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(w1.Documents); !slices.Equal(got, []string{"Site/default", "Role/default", "Network/10-uplink"}) {
		t.Errorf("documents of w1 = %q", got)
	}
	if len(seen) != 2 || len(seen[0]) != 5 || slices.Contains(seen[1], "Bundle/monitoring") {
		t.Errorf("the filters saw %q, want the second without the Bundle", seen)
	}
}

// TestNodeRefuses refuses a node whose files hold a document twice.
func TestNodeRefuses(t *testing.T) {
	dir := homelabDir(t)
	write(t, dir, "nodes/cp1.yaml", nodeFile("cp1", "controlplane", "10.0.0.11")+"---\n"+clusterFiles)
	c := homelabCluster(t, dir)
	if _, err := c.Node("cp1"); err == nil || !strings.Contains(err.Error(), `cluster/all.yaml and nodes/cp1.yaml both hold Site "default"`) {
		t.Errorf("Node = %v", err)
	}
}

// TestResolve reads the metadata.json of the node's image directory, which names the image's
// platform, name and root hash, and leaves the node's documents as its files give them: the
// root hash stays on the operator's machine.
func TestResolve(t *testing.T) {
	dir := homelabDir(t)
	hash := strings.Repeat("ab", 32)
	c := homelabCluster(t, dir)
	cp1, err := c.Node("cp1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cp1.Resolve(); err == nil || !strings.Contains(err.Error(), "the image node-metal of node cp1") ||
		!strings.Contains(err.Error(), "has no metadata.json; build the image or link its directory there") {
		t.Errorf("an image directory without metadata.json: %v", err)
	}
	write(t, dir, "images/node-metal/metadata.json",
		`{"schemaVersion": 0, "id": "chalkos", "name": "node-metal", "platform": "metal", "rootHash": "`+hash+`", "kinds": []}`)
	md, err := cp1.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if md.Platform != "metal" || md.Name != "node-metal" || md.RootHash != hash || cp1.Image == nil || cp1.Image.RootHash != hash {
		t.Errorf("metadata = %+v", md)
	}
	for _, d := range cp1.Documents {
		if spec, _ := d.Object["spec"].(map[string]any); spec["rootHash"] != nil {
			t.Errorf("Resolve gave %s a root hash: %v", d, d.Object)
		}
	}
	write(t, dir, "images/node-metal/metadata.json",
		`{"schemaVersion": 0, "id": "chalkos", "name": "node-metal", "platform": "metal", "kinds": []}`)
	w1, err := c.Node("w1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w1.Resolve(); err == nil || !strings.Contains(err.Error(), "names no root hash") {
		t.Errorf("metadata.json without a root hash: %v", err)
	}
}

// TestNodesOwnTheirDocuments gives each node its own copy of the documents of a file they share.
func TestNodesOwnTheirDocuments(t *testing.T) {
	c := homelabCluster(t, homelabDir(t))
	cp1, err := c.Node("cp1")
	if err != nil {
		t.Fatal(err)
	}
	cp1.Documents[0].Object["spec"].(map[string]any)["domain"] = "changed.local"
	w1, err := c.Node("w1")
	if err != nil {
		t.Fatal(err)
	}
	if got := w1.Documents[0].Object["spec"].(map[string]any)["domain"]; got != "cluster.local" {
		t.Errorf("w1's domain = %v after a change to cp1's", got)
	}
}

// TestNodeConcurrently builds the configs of nodes at the same time, as chalkctl status does for
// a cluster's nodes; go test -race reports the set's reads of files, or the rendering of the
// pool's nodeTemplate, racing.
func TestNodeConcurrently(t *testing.T) {
	dir := homelabDir(t)
	write(t, dir, "chalkos.yaml", strings.Replace(homelab, "  imageName: node-metal\n", `  imageName: node-metal
  nodeTemplate:
    - {apiVersion: demo.example.org/v1alpha1, kind: Disk, metadata: {name: root}, spec: {owner: "${machine.metadata.name}", tags: [a, "${machine.spec.address}"]}}
`, 1))
	c := homelabCluster(t, dir)
	var wg sync.WaitGroup
	for range 4 {
		for _, name := range c.NodeNames() {
			wg.Go(func() {
				if _, err := c.Node(name); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
}

// TestResolveRefusesMetadata refuses metadata.json whose root hash is not one, or that names no
// image name or platform.
func TestResolveRefusesMetadata(t *testing.T) {
	for name, tc := range map[string]struct{ hash, name, platform, want string }{
		"a short root hash":       {"abcd", "node-metal", "metal", `names the root hash "abcd", which is not 64 lower-case hex digits`},
		"an upper-case root hash": {strings.Repeat("AB", 32), "node-metal", "metal", "which is not 64 lower-case hex digits"},
		"no image name":           {strings.Repeat("ab", 32), "", "metal", "names no image name; it is no node image"},
		"no platform":             {strings.Repeat("ab", 32), "node-metal", "", "names no platform"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := homelabDir(t)
			write(t, dir, "images/node-metal/metadata.json",
				`{"schemaVersion": 0, "id": "chalkos", "name": "`+tc.name+`", "platform": "`+tc.platform+`", "rootHash": "`+tc.hash+`", "kinds": []}`)
			cp1, err := homelabCluster(t, dir).Node("cp1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cp1.Resolve(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Resolve = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestFilesInOrder gives a node its cluster's files, its pool's, then its own, a
// glob's files in name order, and refuses a path or glob that names no file.
func TestFilesInOrder(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", strings.Replace(homelab, "  clusterRef: {name: homelab}\n", "  clusterRef: {name: homelab}\n  files: [gpu/*.yaml]\n", 1))
	for _, f := range []string{"cluster/b.yaml", "cluster/a.yaml", "gpu/driver.yaml", "nodes/w1.yaml", "nodes/cp1.yaml"} {
		write(t, dir, f, "")
	}
	c := homelabCluster(t, dir)
	got, err := c.Files("w1")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, f := range []string{"cluster/a.yaml", "cluster/b.yaml", "gpu/driver.yaml", "nodes/w1.yaml"} {
		want = append(want, filepath.Join(dir, f))
	}
	if !slices.Equal(got, want) {
		t.Errorf("files of w1 = %q, want %q", got, want)
	}
	if _, err := c.Files("w9"); err == nil || !strings.Contains(err.Error(), "has no node w9; its nodes are cp1, w1") {
		t.Errorf("files of w9 = %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "gpu", "driver.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Files("w1"); err == nil || !strings.Contains(err.Error(), "node w1: gpu/*.yaml names no file") {
		t.Errorf("files of w1 without gpu's = %v", err)
	}
}

// TestFilesOnce gives a node a file that several paths or globs name once, where it is named
// first.
func TestFilesOnce(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", strings.Replace(homelab, "files: [nodes/w1.yaml]", "files: [nodes/w1.yaml, cluster/a.yaml, cluster/*.yaml]", 1))
	for _, f := range []string{"cluster/a.yaml", "cluster/b.yaml", "nodes/w1.yaml", "nodes/cp1.yaml"} {
		write(t, dir, f, "")
	}
	got, err := homelabCluster(t, dir).Files("w1")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, f := range []string{"cluster/a.yaml", "cluster/b.yaml", "nodes/w1.yaml"} {
		want = append(want, filepath.Join(dir, f))
	}
	if !slices.Equal(got, want) {
		t.Errorf("files of w1 = %q, want %q", got, want)
	}
}

// TestFilesBelowAGlobsDirectory reads the files of cluster files whose directory's name holds
// characters a glob reads as a pattern's, and an absolute glob as written.
func TestFilesBelowAGlobsDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lab[1]*?")
	other := t.TempDir()
	write(t, dir, "chalkos.yaml", strings.Replace(homelab, "files: [nodes/w1.yaml]", "files: [nodes/w1.yaml, "+filepath.Join(other, "*.yaml")+"]", 1))
	for _, f := range []string{"cluster/a.yaml", "nodes/w1.yaml"} {
		write(t, dir, f, "")
	}
	write(t, other, "extra.yaml", "")
	c := homelabCluster(t, dir)
	got, err := c.Files("w1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, "cluster", "a.yaml"), filepath.Join(dir, "nodes", "w1.yaml"), filepath.Join(other, "extra.yaml")}
	if !slices.Equal(got, want) {
		t.Errorf("files of w1 = %q, want %q", got, want)
	}
	if _, err := c.Files("cp1"); err == nil || !strings.Contains(err.Error(), "nodes/cp1.yaml names no file") {
		t.Errorf("files of cp1 = %v, want nodes/cp1.yaml named relative to the cluster files", err)
	}
}

// TestFilesSkipDirectories leaves out the directories a glob matches, and refuses a path or glob
// that names directories alone.
func TestFilesSkipDirectories(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", strings.Replace(homelab, "files: [nodes/w1.yaml]", "files: [nodes/*]", 1))
	for _, f := range []string{"cluster/a.yaml", "nodes/w1.yaml", "nodes/old/w1.yaml"} {
		write(t, dir, f, "")
	}
	got, err := homelabCluster(t, dir).Files("w1")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "nodes", "w1.yaml"); got[len(got)-1] != want || slices.Contains(got, filepath.Join(dir, "nodes", "old")) {
		t.Errorf("files of w1 = %q, want %s last and no directory", got, want)
	}
	write(t, dir, "chalkos.yaml", strings.Replace(homelab, "files: [nodes/w1.yaml]", "files: [nodes/old]", 1))
	if _, err := homelabCluster(t, dir).Files("w1"); err == nil || !strings.Contains(err.Error(), "nodes/old names only the directory nodes/old; name its files, such as nodes/old/*.yaml") {
		t.Errorf("files of w1 naming a directory = %v", err)
	}
}

// TestFilesNameTheGlobOfABrokenLink names the glob that matches a link whose target is gone.
func TestFilesNameTheGlobOfABrokenLink(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", homelab)
	for _, f := range []string{"cluster/a.yaml", "nodes/w1.yaml"} {
		write(t, dir, f, "")
	}
	if err := os.Symlink(filepath.Join(dir, "gone.yaml"), filepath.Join(dir, "cluster", "b.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := homelabCluster(t, dir).Files("w1"); err == nil || !strings.Contains(err.Error(), "node w1: cluster/*.yaml: ") || !strings.Contains(err.Error(), "b.yaml") {
		t.Errorf("files of w1 with a broken link = %v", err)
	}
}

// TestMachineFactsAreRead reads the facts of a machine its pool lists.
func TestMachineFactsAreRead(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "chalkos.yaml", strings.Replace(homelab,
		"cp1: {address: 10.0.0.11, files: [nodes/cp1.yaml]}",
		"cp1: {address: 10.0.0.11, files: [nodes/cp1.yaml], facts: {rootDisk: /dev/vda, rack: r12}}", 1))
	write(t, dir, "cluster/all.yaml", clusterFiles)
	write(t, dir, "nodes/cp1.yaml", nodeFile("cp1", "controlplane", "10.0.0.11"))
	write(t, dir, "nodes/w1.yaml", nodeFile("w1", "worker", "10.0.0.21"))
	c := homelabCluster(t, dir)
	got := c.Pool("cp1").Spec.Machines["cp1"].Facts
	if got["rootDisk"] != "/dev/vda" || got["rack"] != "r12" {
		t.Fatalf("facts = %v, want rootDisk /dev/vda and rack r12", got)
	}
}

// TestNodeTemplateIsRenderedAfterTheNodesFiles gives each machine its pool's nodeTemplate,
// rendered with its own facts, after its own files.
func TestNodeTemplateIsRenderedAfterTheNodesFiles(t *testing.T) {
	dir := t.TempDir()
	pool := strings.Replace(homelab, "  imageName: node-metal\n", `  imageName: node-metal
  nodeTemplate:
    - apiVersion: demo.example.org/v1alpha1
      kind: Disk
      metadata: {name: root}
      spec: {path: "${machine.spec.facts.rootDisk}", owner: "${machine.metadata.name}", size: 20}
`, 1)
	pool = strings.Replace(pool, "cp1: {address: 10.0.0.11, files: [nodes/cp1.yaml]}",
		"cp1: {address: 10.0.0.11, files: [nodes/cp1.yaml], facts: {rootDisk: /dev/vda}}", 1)
	pool = strings.Replace(pool, "w1: {address: 10.0.0.21, files: [nodes/w1.yaml]}",
		"w1: {address: 10.0.0.21, files: [nodes/w1.yaml], facts: {rootDisk: /dev/sda}}", 1)
	write(t, dir, "chalkos.yaml", pool)
	write(t, dir, "cluster/all.yaml", clusterFiles)
	write(t, dir, "nodes/cp1.yaml", nodeFile("cp1", "controlplane", "10.0.0.11"))
	write(t, dir, "nodes/w1.yaml", nodeFile("w1", "worker", "10.0.0.21"))
	c := homelabCluster(t, dir)
	for name, disk := range map[string]string{"cp1": "/dev/vda", "w1": "/dev/sda"} {
		docs, err := c.Documents(name)
		if err != nil {
			t.Fatal(err)
		}
		last := docs[len(docs)-1]
		spec := last.Object["spec"].(map[string]any)
		if last.Kind != "Disk" || spec["path"] != disk || spec["owner"] != name || spec["size"] != json.Number("20") {
			t.Fatalf("%s: last document = %v %v, want Disk root with path %s, owner %s and size 20", name, last, spec, disk, name)
		}
	}
}

// TestNodeTemplateSyntaxErrorFailsLoad refuses a nodeTemplate expression that does not compile
// when the cluster files are read, naming the pool and the field.
func TestNodeTemplateSyntaxErrorFailsLoad(t *testing.T) {
	dir := homelabDir(t)
	write(t, dir, "chalkos.yaml", strings.Replace(homelab, "  imageName: node-metal\n", `  imageName: node-metal
  nodeTemplate:
    - {apiVersion: demo.example.org/v1alpha1, kind: Disk, metadata: {name: root}, spec: {path: "${machine.(}"}}
`, 1))
	_, err := Load(t.Context(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err == nil || !strings.Contains(err.Error(), "MachinePool nodes: nodeTemplate[0].spec.path") {
		t.Fatalf("Load = %v, want an error naming MachinePool nodes: nodeTemplate[0].spec.path", err)
	}
}

// TestNodeTemplateReadsIntegerFacts gives the nodeTemplate integer facts as CEL integers, so that
// integer arithmetic over them works, of a machine its pool lists and of a Machine document.
func TestNodeTemplateReadsIntegerFacts(t *testing.T) {
	dir := homelabDir(t)
	pool := strings.Replace(homelab, "  imageName: node-metal\n", `  imageName: node-metal
  nodeTemplate:
    - {apiVersion: demo.example.org/v1alpha1, kind: Disks, metadata: {name: data}, spec: {count: "${machine.spec.facts.disks * 2}", size: "${machine.spec.facts.sizeGiB}"}}
`, 1)
	pool = strings.Replace(pool, "cp1: {address: 10.0.0.11, files: [nodes/cp1.yaml]}",
		"cp1: {address: 10.0.0.11, files: [nodes/cp1.yaml], facts: {disks: 2, sizeGiB: 1.5}}", 1)
	write(t, dir, "chalkos.yaml", pool)
	write(t, dir, "nodes/w2.yaml", nodeFile("w2", "worker", "10.0.0.22"))
	write(t, dir, "machines.yaml", machineDoc("w2", "homelab", "nodes", "  files: [nodes/w2.yaml]\n  facts: {disks: 3, sizeGiB: 2.5}\n"))
	s, err := Load(t.Context(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cluster("homelab")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][2]json.Number{"cp1": {"4", "1.5"}, "w2": {"6", "2.5"}} {
		docs, err := c.Documents(name)
		if err != nil {
			t.Fatal(err)
		}
		spec := docs[len(docs)-1].Object["spec"].(map[string]any)
		if spec["count"] != want[0] || spec["size"] != want[1] {
			t.Errorf("%s: count %#v and size %#v, want %s and %s", name, spec["count"], spec["size"], want[0], want[1])
		}
	}
}
