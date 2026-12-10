package chalklab

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkbuild"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/cli/clitest"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/image/imagetest"
	"github.com/chalkos-dev/chalkos/pkg/lab"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

func testApp() (*app, *bytes.Buffer) {
	var out bytes.Buffer
	return &app{stdin: strings.NewReader(""), stdout: &out, stderr: io.Discard,
		output:      func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("not in the test") },
		chalkctl:    func(context.Context, io.Writer, ...string) error { return errors.New("not in the test") },
		maintenance: func(context.Context, *lab.Lab, lab.Node) (string, error) { return "", errors.New("not in the test") },
	}, &out
}

// writeLabFiles writes cluster files of the cluster lab, whose secrets file is secrets.json, which
// it does not write, whose pool lab holds n1 and n2, whose image node-kvm is images/node-kvm, and
// whose pool metal holds m1, whose image node-metal is a metal image, and of the cluster other
// with o1 and no secrets file, and the lab file given; it returns the lab file's path.
func writeLabFiles(t *testing.T, dir, labFile string) string {
	t.Helper()
	files := map[string]string{
		"chalkos.yaml": "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: lab}\nspec:\n  flavor: chalktest\n" +
			"  images:\n    node-kvm: {source: {directory: images/node-kvm}}\n    node-metal: {source: {directory: images/node-metal}}\n" +
			"  files: [cluster.yaml]\n  secrets: {file: {path: secrets.json}}\n" +
			"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: lab}\nspec:\n  clusterRef: {name: lab}\n  imageName: node-kvm\n  machines:\n" +
			"    n1: {address: 192.168.123.11, files: [n1.yaml]}\n    n2: {address: 192.168.123.12, files: [n2.yaml]}\n" +
			"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: metal}\nspec:\n  clusterRef: {name: lab}\n  imageName: node-metal\n  machines:\n" +
			"    m1: {files: [m1.yaml]}\n" +
			"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: other}\nspec: {images: {node-kvm: {source: {directory: images/node-kvm}}}}\n" +
			"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: other}\nspec:\n  clusterRef: {name: other}\n  imageName: node-kvm\n  machines:\n" +
			"    o1: {address: 192.168.123.21}\n",
		"cluster.yaml":  "apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: api}\nspec: {addresses: [192.168.123.11], ports: [{name: api, port: 5000}]}\n",
		"n1.yaml":       "apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: n1}\nspec: {addresses: [192.168.123.11]}\n",
		"n2.yaml":       "apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: n2}\nspec: {addresses: [192.168.123.12]}\n",
		"m1.yaml":       "apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: m1}\nspec: {addresses: [192.168.123.13]}\n",
		"chalklab.yaml": labFile,
	}
	for _, p := range []string{"kvm", "metal"} {
		files["images/node-"+p+"/metadata.json"] = `{"schemaVersion": 0, "id": "chalkos", "name": "node-` + p + `", "platform": "` + p + `", "rootHash": "` + strings.Repeat("ab", 32) + `", "kinds": []}`
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "chalklab.yaml")
}

// testLab runs n1 with the default machine, and n2 with its own.
const testLab = `apiVersion: chalklab.chalkos.dev/v1alpha1
kind: Lab
metadata: {name: lab}
spec:
  file: ./chalkos.yaml
  nodes:
    n1: {mac: "52:54:00:7B:00:11", forwards: [5000]}
    n2: {mac: "52:54:00:7b:00:12", memory: 1024, cpus: 1, disks: [{size: 20G}, {size: 1G, serial: chalk-data}]}
`

// TestLabNodes runs the nodes of the lab file, each with its MAC address and the default machine
// unless the lab file says otherwise, from the directory of its pool's image; it refuses a node of
// a metal image, two nodes of one MAC address, a multicast MAC address, a node no pool lists, and
// a forward of chalkd's port.
func TestLabNodes(t *testing.T) {
	dir := t.TempDir()
	lf, inv := loadLab(t, writeLabFiles(t, dir, testLab))
	nodes, images, err := labNodes(inv, lf)
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(dir, "images", "node-kvm")
	want := []lab.Node{
		{Name: "n1", Image: image, MAC: "52:54:00:7b:00:11", MemoryMB: 2048, CPUs: 2, Disks: []lab.Disk{{Size: "16G"}}, Forwards: []lab.Forward{{Guest: 5000}}},
		{Name: "n2", Image: image, MAC: "52:54:00:7b:00:12", MemoryMB: 1024, CPUs: 1, Disks: []lab.Disk{{Size: "20G"}, {Size: "1G", Serial: "chalk-data"}}},
	}
	if !reflect.DeepEqual(nodes, want) {
		t.Errorf("nodes = %+v, want %+v", nodes, want)
	}
	if images["n1"] != image {
		t.Errorf("images = %v", images)
	}
	for name, tc := range map[string]struct{ lab, want string }{
		"a metal image":     {strings.Replace(testLab, "    n2:", "    m1: {mac: \"52:54:00:7b:00:13\"}\n    n2:", 1), "chalklab runs kvm images, but the image node-metal of m1 is built for metal"},
		"one MAC address":   {strings.Replace(testLab, "52:54:00:7b:00:12", "52:54:00:7b:00:11", 1), "the same MAC address 52:54:00:7b:00:11"},
		"a multicast MAC":   {strings.Replace(testLab, "52:54:00:7b:00:12", "01:00:5e:00:00:12", 1), "the MAC address 01:00:5e:00:00:12 of n2 is a multicast address"},
		"no node of a pool": {strings.Replace(testLab, "    n2:", "    x9: {mac: \"52:54:00:7b:00:19\"}\n    n2:", 1), "no pool of the documents lists the node x9"},
		"chalkd's port":     {strings.Replace(testLab, "forwards: [5000]", "forwards: [50000]", 1), "chalklab forwards port 50000 of n1 to its chalkd already"},
	} {
		t.Run(name, func(t *testing.T) {
			lf, inv := loadLab(t, writeLabFiles(t, t.TempDir(), tc.lab))
			if _, _, err := labNodes(inv, lf); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("labNodes = %v, want %q", err, tc.want)
			}
		})
	}
}

// fromRegistry pushes a test image of the platform to ref and makes the cluster files below dir,
// as writeLabFiles writes it, take the image from ref; it returns the reference of the image by
// digest.
func fromRegistry(t *testing.T, dir, image, platform, ref string) string {
	t.Helper()
	built := filepath.Join(t.TempDir(), image)
	imagetest.WriteDir(t, built, imagetest.Image{Name: image, Platform: platform, Seed: "a"})
	imagetest.WriteDefinitions(t, built)
	pinned := ocitest.PushDirectory(t, built, ref)
	path := filepath.Join(dir, "chalkos.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := image + ": {source: {directory: images/" + image + "}}"
	if !strings.Contains(string(data), old) {
		t.Fatalf("the cluster files have no %q", old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, image+": {source: {oci: "+ref+"}}", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return pinned
}

// TestImagesFromARegistry runs the nodes of an image in a registry from the digest its tag resolves
// to, which the lab records as each VM's image and pins in the lab's cluster files. The lab pulls
// the image once into its cache, images/sha256-<hex> in its state directory, and the second node
// and a second pull find it there. It refuses a metal image from a registry before it pulls the
// image.
func TestImagesFromARegistry(t *testing.T) {
	reg := ocitest.Registry(t)
	dir := t.TempDir()
	path := writeLabFiles(t, dir, testLab)
	ref := reg + "/lab/node-kvm:v1"
	pinned := fromRegistry(t, dir, "node-kvm", "kvm", ref)
	lf, inv := loadLab(t, path)
	nodes, images, err := labNodes(inv, lf)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if n.Image != pinned || images[n.Name] != ref {
			t.Errorf("%s runs %s, named %s; want %s, named %s", n.Name, n.Image, images[n.Name], pinned, ref)
		}
	}

	l := &lab.Lab{Dir: t.TempDir(), Nodes: nodes}
	if err := os.Mkdir(filepath.Join(l.Dir, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, out := testApp()
	_, digest, _ := strings.Cut(pinned, "@")
	cache := filepath.Join(l.Dir, "images", strings.Replace(digest, ":", "-", 1))
	for _, n := range append(nodes, nodes[0]) {
		got, err := a.imageDir(context.Background(), l, n, images[n.Name], chalkbuild.Registry{})
		if err != nil || got != cache {
			t.Errorf("the image directory of %s = %s, %v; want %s", n.Name, got, err, cache)
		}
	}
	if want := "pulled " + ref + " as " + pinned + "\nusing cached " + pinned + "\nusing cached " + pinned + "\n"; out.String() != want {
		t.Errorf("printed %q, want %q", out, want)
	}
	if md, err := schema.ReadMetadata(cache); err != nil || md.Platform != "kvm" {
		t.Errorf("the cached image's metadata = %+v, %v", md, err)
	}

	labFleet := filepath.Join(t.TempDir(), "chalkos.yaml")
	if err := writeLabDocuments(labFleet, inv, l); err != nil {
		t.Fatal(err)
	}
	got, err := fleet.Load(t.Context(), labFleet, fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gotLab, _ := got.Cluster("lab")
	if src := gotLab.Spec.Images["node-kvm"].Source; src.OCI != pinned {
		t.Errorf("the lab's cluster files take node-kvm from %+v, want %s", src, pinned)
	}
	invLab, _ := inv.Cluster("lab")
	if src := invLab.Spec.Images["node-kvm"].Source; src.OCI != ref {
		t.Errorf("writing the lab's cluster files changed the image to %+v", src)
	}

	t.Run("a metal image", func(t *testing.T) {
		dir := t.TempDir()
		path := writeLabFiles(t, dir, strings.Replace(testLab, "    n2:", "    m1: {mac: \"52:54:00:7b:00:13\"}\n    n2:", 1))
		fromRegistry(t, dir, "node-metal", "metal", reg+"/lab/node-metal:v1")
		lf, inv := loadLab(t, path)
		want := "chalklab runs kvm images, but the image node-metal of m1 is built for metal"
		if _, _, err := labNodes(inv, lf); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("labNodes = %v, want %q", err, want)
		}
	})
}

// TestImagesFromAPrivateRegistry resolves and pulls the image of a registry of a private CA that
// answers only clients of that CA, as create's --ca and --client-file name them; without the
// client file, the read fails.
func TestImagesFromAPrivateRegistry(t *testing.T) {
	backing := ocitest.Registry(t)
	dir := t.TempDir()
	ca, caFile, clientFile := ocitest.ClusterCAFiles(t, t.TempDir())
	host, _, _ := ocitest.TLSRegistry(t, ca, backing)
	path := writeLabFiles(t, dir, testLab)
	pinned := strings.Replace(fromRegistry(t, dir, "node-kvm", "kvm", backing+"/lab/node-kvm:v1"), backing, host, 1)
	docs := filepath.Join(dir, "chalkos.yaml")
	data, err := os.ReadFile(docs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docs, bytes.ReplaceAll(data, []byte(backing), []byte(host)), 0o644); err != nil {
		t.Fatal(err)
	}
	lf, err := readLabFile(path)
	if err != nil {
		t.Fatal(err)
	}

	reg := chalkbuild.Registry{CA: caFile, ClientFile: clientFile}
	inv, err := loadDocuments(t.Context(), lf, reg)
	if err != nil {
		t.Fatal(err)
	}
	nodes, _, err := labNodes(inv, lf)
	if err != nil {
		t.Fatal(err)
	}
	if nodes[0].Image != pinned {
		t.Errorf("%s runs %s, want %s", nodes[0].Name, nodes[0].Image, pinned)
	}
	l := &lab.Lab{Dir: t.TempDir(), Nodes: nodes}
	if err := os.Mkdir(filepath.Join(l.Dir, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, _ := testApp()
	if _, err := a.imageDir(t.Context(), l, nodes[0], host+"/lab/node-kvm:v1", reg); err != nil {
		t.Errorf("imageDir = %v", err)
	}

	inv, err = loadDocuments(t.Context(), lf, chalkbuild.Registry{CA: caFile})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := labNodes(inv, lf); err == nil || !strings.Contains(err.Error(), "certificate required") {
		t.Errorf("labNodes without the client file = %v, want the registry to ask for a certificate", err)
	}
}

// TestLabSchemaDefaults gives the defaults that labNodes gives a node whose lab file leaves its
// machine out, as the page of config kinds shows them from the schema.
func TestLabSchemaDefaults(t *testing.T) {
	var s struct {
		Properties struct {
			Spec struct {
				Properties struct {
					Nodes struct {
						AdditionalProperties struct {
							Properties struct {
								Memory struct{ Default int }        `json:"memory"`
								CPUs   struct{ Default int }        `json:"cpus"`
								Disks  struct{ Default []lab.Disk } `json:"disks"`
							}
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(labSchema, &s); err != nil {
		t.Fatal(err)
	}
	machine := s.Properties.Spec.Properties.Nodes.AdditionalProperties.Properties
	lf, inv := loadLab(t, writeLabFiles(t, t.TempDir(), testLab))
	nodes, _, err := labNodes(inv, lf)
	if err != nil {
		t.Fatal(err)
	}
	if n1 := nodes[0]; machine.Memory.Default != n1.MemoryMB || machine.CPUs.Default != n1.CPUs || !reflect.DeepEqual(machine.Disks.Default, n1.Disks) {
		t.Errorf("the schema's defaults are %d MiB, %d CPUs and the disks %+v, labNodes gives %d, %d and %+v", machine.Memory.Default, machine.CPUs.Default, machine.Disks.Default, n1.MemoryMB, n1.CPUs, n1.Disks)
	}
}

// TestAssignPorts gives n1 distinct free ports for its chalkd and the guest port its lab file
// forwards.
func TestAssignPorts(t *testing.T) {
	lf, inv := loadLab(t, writeLabFiles(t, t.TempDir(), testLab))
	nodes, _, err := labNodes(inv, lf)
	if err != nil {
		t.Fatal(err)
	}
	l := &lab.Lab{Nodes: nodes}
	if err := assignPorts(l); err != nil {
		t.Fatal(err)
	}
	n1 := l.Nodes[0]
	if len(n1.Forwards) != 1 || n1.Forwards[0].Guest != 5000 {
		t.Fatalf("n1's forwards = %v", n1.Forwards)
	}
	ports := []int{n1.ChalkdPort, n1.Forwards[0].Host}
	if slices.Contains(ports, 0) || ports[0] == ports[1] {
		t.Errorf("n1's ports = %v, want two distinct", ports)
	}
}

// TestReadLabFileRefuses refuses a lab file its schema does not accept.
func TestReadLabFileRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ lab, want string }{
		"no MAC address":  {strings.Replace(testLab, `n1: {mac: "52:54:00:7B:00:11", forwards: [5000]}`, "n1: {memory: 2048}", 1), "mac"},
		"a port too high": {strings.Replace(testLab, "forwards: [5000]", "forwards: [65536]", 1), "forwards"},
		"a malformed MAC": {strings.Replace(testLab, "52:54:00:7B:00:11", "52-54-00-7b-00-11", 1), "52-54-00-7b-00-11"},
		"no nodes":        {strings.SplitAfter(testLab, "  nodes:\n")[0] + "    {}\n", "nodes"},
		"another kind":    {strings.Replace(testLab, "kind: Lab", "kind: Inventory", 1), `"Inventory"`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := readLabFile(writeLabFiles(t, t.TempDir(), tc.lab)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("readLabFile = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestLabFleetDocuments writes the cluster files chalkctl reaches the lab with: the lab's nodes
// alone at their forwarded ports, every path absolute, and of the pools and clusters those that
// hold the lab's nodes.
func TestLabFleetDocuments(t *testing.T) {
	dir := t.TempDir()
	_, inv := loadLab(t, writeLabFiles(t, dir, testLab))
	path := filepath.Join(t.TempDir(), "chalkos.yaml")
	l := &lab.Lab{Nodes: []lab.Node{{Name: "n1", ChalkdPort: 15001}}}
	if err := writeLabDocuments(path, inv, l); err != nil {
		t.Fatal(err)
	}
	got, err := fleet.Load(t.Context(), path, fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.ClusterNames(), []string{"lab"}) {
		t.Fatalf("the lab's clusters = %v, want lab alone", got.ClusterNames())
	}
	c, _ := got.Cluster("lab")
	if !slices.Equal(c.NodeNames(), []string{"n1"}) || len(c.Pools) != 1 || c.Pools[0].Spec.Machines["n1"].Address != "127.0.0.1:15001" ||
		!slices.Equal(c.Spec.Files, []string{filepath.Join(dir, "cluster.yaml")}) || c.Spec.Flavor != "chalktest" {
		t.Errorf("the lab's cluster = %+v, pools %+v", c.Spec, c.Pools)
	}
	nc, err := c.Node("n1")
	if err != nil || nc.ImageDir != filepath.Join(dir, "images", "node-kvm") {
		t.Errorf("n1's config = %+v, %v", nc, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the lab's cluster files: %v, %v; want mode 0600", info.Mode(), err)
	}
}

// TestCreateKeys writes the lab's Secure Boot keys for its owner alone, and enrolls their
// certificates in the firmware's variables with Secure Boot on.
func TestCreateKeys(t *testing.T) {
	a, _ := testApp()
	var enrolled []string
	a.output = func(_ context.Context, name string, args ...string) ([]byte, error) {
		enrolled = append([]string{name}, args...)
		return nil, nil
	}
	dir := filepath.Join(t.TempDir(), "keys")
	if err := a.createKeys(context.Background(), dir, "lab", "/fw/VARS.fd"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the keys' directory: %v, %v", info.Mode(), err)
	}
	for _, name := range []string{"PK", "KEK", "db"} {
		info, err := os.Stat(filepath.Join(dir, name+".key"))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s.key: %v, %v; want mode 0600", name, info.Mode(), err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, name+".crt"))
		block, _ := pem.Decode(data)
		if block == nil {
			t.Fatalf("%s.crt holds no PEM", name)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || cert.Subject.CommonName != "chalklab lab Secure Boot "+name || cert.NotAfter.Before(time.Now().AddDate(19, 0, 0)) {
			t.Errorf("%s.crt: %v, %v", name, cert.Subject, err)
		}
	}
	args := strings.Join(enrolled, " ")
	for _, want := range []string{"virt-fw-vars --loglevel warning --input /fw/VARS.fd --output " + filepath.Join(dir, "OVMF_VARS.fd"), "--set-pk", "--add-kek", "--add-db", "--secure-boot"} {
		if !strings.Contains(args, want) {
			t.Errorf("enrolled with %q, want %q", args, want)
		}
	}
	if strings.Contains(args, ".key") {
		t.Errorf("a private key was named to virt-fw-vars: %q", args)
	}
	if err := a.createKeys(context.Background(), dir, "lab", "/fw/VARS.fd"); err == nil {
		t.Error("created keys over the lab's keys")
	}
}

// TestCreateLeavesNothingWhenItFails refuses a lab that exists, and removes what a failed create
// made before anything ran. It needs the secrets file the Cluster names. The lab mylab keeps its state below its own
// name, not below that of its cluster files, lab.
func TestCreateLeavesNothingWhenItFails(t *testing.T) {
	fakeKVM(t)
	// Short, as the lab's socket paths must be.
	state, err := os.MkdirTemp("", "cl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CHALKLAB_OVMF_CODE", "/fw/CODE.fd")
	t.Setenv("CHALKLAB_OVMF_VARS", "/fw/VARS.fd")
	path := writeLabFiles(t, t.TempDir(), strings.Replace(testLab, "metadata: {name: lab}", "metadata: {name: mylab}", 1))
	secrets := filepath.Join(filepath.Dir(path), "secrets.json")
	dir, _ := lab.StateDir("mylab")
	if dir != filepath.Join(state, "chalklab", "mylab") {
		t.Fatalf("StateDir(mylab) = %s", dir)
	}
	a, _ := testApp()
	err = a.run(context.Background(), []string{"create", "--lab", path})
	if err == nil || !strings.Contains(err.Error(), "the secrets file of Cluster lab") {
		t.Errorf("create without the secrets file = %v, want it asked for", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("create without the secrets file left %s: %v", dir, err)
	}
	if err := os.WriteFile(secrets, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The test app runs no virt-fw-vars, so creating the lab's keys fails.
	err = a.run(context.Background(), []string{"create", "--lab", path})
	if err == nil || !strings.Contains(err.Error(), "not in the test") {
		t.Fatalf("create = %v, want the keys' enrolment to fail", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed create left %s: %v", dir, err)
	}
	// A lab of the cluster files' name is another lab and does not stand in the way.
	if err := os.MkdirAll(filepath.Join(state, "chalklab", "lab"), 0o700); err != nil {
		t.Fatal(err)
	}
	err = a.run(context.Background(), []string{"create", "--lab", path})
	if err == nil || !strings.Contains(err.Error(), "not in the test") {
		t.Fatalf("create beside the lab lab = %v, want the keys' enrolment to fail", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	err = a.run(context.Background(), []string{"create", "--lab", path})
	if err == nil || !strings.Contains(err.Error(), "the lab mylab exists in "+dir+"; chalklab destroy removes it") {
		t.Fatalf("create over a lab = %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("create removed the existing lab: %v", err)
	}
}

// TestLabDir takes the only lab there is, and asks to choose among several.
func TestLabDir(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if _, _, err := labDir(""); err == nil || !strings.Contains(err.Error(), "chalklab create starts one") {
		t.Errorf("labDir without labs = %v", err)
	}
	for _, name := range []string{"lab", "other"} {
		dir, _ := lab.StateDir(name)
		os.MkdirAll(dir, 0o700)
		if err := (&lab.Lab{Dir: dir, Name: name}).Write(); err != nil {
			t.Fatal(err)
		}
		if name == "lab" {
			if dir, l, err := labDir(""); err != nil || l.Name != "lab" || !strings.HasSuffix(dir, "/chalklab/lab") {
				t.Errorf("labDir with one lab = %q, %v, %v", dir, l, err)
			}
		}
	}
	if _, _, err := labDir(""); err == nil || !strings.Contains(err.Error(), "choose one with --name") {
		t.Errorf("labDir with two labs = %v", err)
	}
	if _, l, err := labDir("other"); err != nil || l.Name != "other" {
		t.Errorf("labDir(other) = %v, %v", l, err)
	}
	if _, _, err := labDir("none"); err == nil {
		t.Error("found a lab that does not exist")
	}
}

// writeLab records a lab of n1 and n2 that nothing runs, in a new state directory.
func writeLab(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir, _ := lab.StateDir("lab")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l := &lab.Lab{Dir: dir, Name: "lab", Nodes: []lab.Node{{Name: "n1", ChalkdPort: 15001, Forwards: []lab.Forward{{Host: 15005, Guest: 5000}}}, {Name: "n2", ChalkdPort: 15002}}}
	if err := l.Write(); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestNameChoosesTheLab shows the lab --name names among several.
func TestNameChoosesTheLab(t *testing.T) {
	writeLab(t)
	dir, _ := lab.StateDir("mylab")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (&lab.Lab{Dir: dir, Name: "mylab"}).Write(); err != nil {
		t.Fatal(err)
	}
	a, out := testApp()
	if err := a.run(context.Background(), []string{"status", "--name", "mylab"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "lab mylab in "+dir+";") {
		t.Errorf("status --name mylab = %q", out)
	}
}

// TestDestroyTwice removes a lab, with the images it pulled, and has nothing to destroy the second
// time.
func TestDestroyTwice(t *testing.T) {
	dir := writeLab(t)
	cached := filepath.Join(dir, "images", "sha256-"+strings.Repeat("ab", 32), "metadata.json")
	if err := os.MkdirAll(filepath.Dir(cached), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cached, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, out := testApp()
	if err := a.run(context.Background(), []string{"destroy"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("destroy left %s: %v", dir, err)
	}
	for _, args := range [][]string{{"destroy"}, {"destroy", "--name", "lab"}} {
		out.Reset()
		if err := a.run(context.Background(), args); err != nil {
			t.Errorf("%v of a lab destroyed = %v", args, err)
		}
		if !strings.Contains(out.String(), "nothing to destroy") {
			t.Errorf("%v printed %q", args, out)
		}
	}
}

// TestStatusOfAStoppedLab shows the VMs that do not run and how to start them again, and the
// ports each node's forwards reach.
func TestStatusOfAStoppedLab(t *testing.T) {
	writeLab(t)
	a, out := testApp()
	if err := a.run(context.Background(), []string{"status"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"no supervisor runs it", "n1 and n2 do not run; chalklab start starts the lab again",
		"NODE  VM       CHALKD           FORWARDS              CONSOLE",
		"127.0.0.1:15001  5000=127.0.0.1:15005  /",
		"127.0.0.1:15002  -                     /",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status = %q, want %q", out, want)
		}
	}
}

// TestStartSignalsTheSupervisor asks the supervisor that runs the lab to start its VMs that do
// not run, and refuses a lab that is not and a machine without KVM.
func TestStartSignalsTheSupervisor(t *testing.T) {
	dir := writeLab(t)
	fakeKVM(t)
	lock, err := os.OpenFile(filepath.Join(dir, "supervisor.pid"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	// The supervisor is this process.
	lock.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGUSR1)
	defer signal.Stop(sig)
	a, out := testApp()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.run(ctx, []string{"start"}) }()
	select {
	case <-sig:
	case err := <-done:
		t.Fatalf("start of a running lab = %v, want the supervisor signalled", err)
	case <-time.After(10 * time.Second):
		t.Fatal("start did not signal the supervisor")
	}
	cancel()
	<-done
	if !strings.Contains(out.String(), "starting n1 and n2") {
		t.Errorf("start printed %q, want the VMs that do not run", out)
	}

	if err := a.run(context.Background(), []string{"start", "--name", "other"}); err == nil || !strings.Contains(err.Error(), "chalklab create") {
		t.Errorf("start of no lab = %v, want chalklab create named", err)
	}
	missing := filepath.Join(t.TempDir(), "kvm")
	kvmDevice = missing
	if err := a.run(context.Background(), []string{"start"}); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("start without KVM = %v, want %s named", err, missing)
	}
}

// fakeKVM stands in for /dev/kvm with a file the test may open.
func fakeKVM(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kvm")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := kvmDevice
	kvmDevice = path
	t.Cleanup(func() { kvmDevice = old })
}

// TestCreateNeedsKVM refuses to run a lab without access to /dev/kvm, before anything is built.
func TestCreateNeedsKVM(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("CHALKLAB_OVMF_CODE", "/fw/CODE.fd")
	t.Setenv("CHALKLAB_OVMF_VARS", "/fw/VARS.fd")
	fakeKVM(t)
	missing := filepath.Join(t.TempDir(), "kvm")
	kvmDevice = missing
	a, _ := testApp()
	err := a.run(context.Background(), []string{"create", "--lab", "/nonexistent.yaml"})
	if err == nil || !strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), "KVM") {
		t.Errorf("create without KVM = %v, want %s named", err, missing)
	}
	if os.Geteuid() != 0 {
		if err := os.WriteFile(missing, nil, 0o000); err != nil {
			t.Fatal(err)
		}
		if err := a.run(context.Background(), []string{"create", "--lab", "/nonexistent.yaml"}); err == nil || !strings.Contains(err.Error(), "kvm group") {
			t.Errorf("create without access to KVM = %v, want the kvm group named", err)
		}
	}
}

// TestSignOut makes the signed copy in a new directory alone: --out naming one that exists is
// refused before anything is copied, and a copy that cannot be signed is removed again.
func TestSignOut(t *testing.T) {
	writeLab(t)
	img := t.TempDir()
	for name, data := range map[string]string{"chalkos.raw": "raw", "repart-output.json": "[]", "repart.d/10-esp.conf": "[Partition]\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(img, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(img, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := testApp()
	existing := t.TempDir()
	if err := a.run(context.Background(), []string{"sign", img, "--out", existing}); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("sign into a directory that exists = %v", err)
	}
	if entries, _ := os.ReadDir(existing); len(entries) != 0 {
		t.Errorf("sign copied %v into a directory that exists", entries)
	}
	out := filepath.Join(t.TempDir(), "signed")
	// The lab has no keys and the image no ESP.
	if err := a.run(context.Background(), []string{"sign", img, "--out", out}); err == nil {
		t.Error("sign of an image without an ESP succeeded")
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed sign left %s: %v", out, err)
	}
}

// TestStatusNamesTheLabsFiles names the cluster files, the client files and the db key and
// certificate an upgrade's images are signed with.
func TestStatusNamesTheLabsFiles(t *testing.T) {
	dir := writeLab(t)
	for _, name := range []string{fleetFile, clientFile, "chalkctl-net.json", "keys/db.key", "keys/db.crt"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, out := testApp()
	if err := a.run(context.Background(), []string{"status"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cluster files: " + dir + "/chalkos.yaml", "client file: " + dir + "/chalkctl.json", "client file: " + dir + "/chalkctl-net.json", "Secure Boot db key: " + dir + "/keys/db.key", "Secure Boot db certificate: " + dir + "/keys/db.crt"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status = %q, want %q", out, want)
		}
	}
}

// run runs chalklab's command tree with args, with a's streams, and returns the error of the
// command that ran.
func (a *app) run(ctx context.Context, args []string) error {
	root := newCommand(a)
	root.SetArgs(args)
	root.SetIn(a.stdin)
	root.SetOut(a.stdout)
	root.SetErr(a.stderr)
	return root.ExecuteContext(ctx)
}

func TestExecute(t *testing.T) {
	// n1's console holds a line, so console without --follow prints it and ends.
	dir := writeLab(t)
	console := filepath.Join(dir, "n1", "console.log")
	if err := os.MkdirAll(filepath.Dir(console), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(console, []byte("n1 login:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]int{
		"supervise": 2, "console n1 --follow=false": 0,
		// A flag before a subcommand's name is a usage error.
		"--name x status": 2,
	} {
		a, out := testApp()
		var stderr bytes.Buffer
		a.stderr = &stderr
		root := newCommand(a)
		root.SetArgs(strings.Fields(args))
		root.SetOut(out)
		root.SetErr(&stderr)
		if got := Execute(context.Background(), root); got != want {
			t.Errorf("chalklab %s exits with %d, want %d:\n%s", args, got, want, stderr.String())
		}
		if want == 2 && !strings.Contains(stderr.String(), "Usage:") {
			t.Errorf("chalklab %s prints no usage:\n%s", args, stderr.String())
		}
	}
}

// The supervisor create starts runs chalklab's hidden supervise command, also when a program
// runs chalklab's tree under a root of its own.
func TestSuperviseArgsFindTheSupervisor(t *testing.T) {
	a, _ := testApp()
	root := newCommand(a)
	b, _ := testApp()
	embedded := newCommand(b)
	embedded.Use = "lab"
	foo := &cobra.Command{Use: "foo"}
	foo.AddCommand(embedded)
	for _, c := range []struct {
		root *cobra.Command
		args []string
	}{
		{root, a.superviseArgs("/tmp/lab")},
		{foo, b.superviseArgs("/tmp/lab")},
	} {
		cmd, rest, err := c.root.Find(c.args)
		if err != nil || cmd.Name() != "supervise" || !cmd.Hidden || !reflect.DeepEqual(rest, []string{"/tmp/lab"}) {
			t.Errorf("%s %v finds %v %v, %v; want the hidden supervise command with the directory", c.root.Name(), c.args, cmd, rest, err)
		}
	}
}

// Every command but the supervisor's is described for its help and the reference pages.
func TestCommandsDescribed(t *testing.T) {
	a, _ := testApp()
	clitest.CheckDescribed(t, newCommand(a))
}

// TestPrintNext names the context chalklab made current and the contexts of the lab's other
// clusters. Beside a chalkos.yaml, which beats the current context, each chalkctl command names
// its context.
func TestPrintNext(t *testing.T) {
	l := &lab.Lab{Dir: "/state/lab", Name: "lab", Nodes: []lab.Node{{Name: "n1"}, {Name: "n2"}, {Name: "r1"}}}
	one := []labCluster{{name: "lab", context: "lab", nodes: []string{"n1", "n2", "r1"}}}
	two := []labCluster{{name: "lab", context: "lab-lab", nodes: []string{"n1", "n2"}}, {name: "net", context: "lab-net", nodes: []string{"r1"}}}
	for _, tc := range []struct {
		clusters     []labCluster
		workingFiles bool
		want         string
	}{
		{one, false, `
the lab lab runs n1, n2, r1
context lab is now current; try chalkctl status
chalklab status shows the lab, and chalklab destroy removes it with its contexts.
The lab's cluster files name unsigned images, which its firmware refuses; upgrade with a
copy signed by the lab's db key:
  chalklab sign <image dir> --out <signed dir>
  chalkctl upgrade --image <signed dir>
`},
		{one, true, `
the lab lab runs n1, n2, r1
context lab is now current, but ./chalkos.yaml beats it in this directory; try chalkctl status --context lab
chalklab status shows the lab, and chalklab destroy removes it with its contexts.
The lab's cluster files name unsigned images, which its firmware refuses; upgrade with a
copy signed by the lab's db key:
  chalklab sign <image dir> --out <signed dir>
  chalkctl upgrade --image <signed dir> --context lab
`},
		{two, false, `
the lab lab runs n1, n2, r1
context lab-lab is now current; try chalkctl status
context lab-net reaches the cluster net; try chalkctl status --context lab-net
chalklab status shows the lab, and chalklab destroy removes it with its contexts.
The lab's cluster files name unsigned images, which its firmware refuses; upgrade with a
copy signed by the lab's db key:
  chalklab sign <image dir> --out <signed dir>
  chalkctl upgrade --image <signed dir> --context <context>
`},
	} {
		t.Chdir(t.TempDir())
		if tc.workingFiles {
			if err := os.WriteFile(fleet.DefaultFile, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		a, out := testApp()
		a.printNext(l, tc.clusters)
		if out.String() != tc.want {
			t.Errorf("output:\n%s\nwant:\n%s", out, tc.want)
		}
	}
}

// TestLabClusters takes each cluster's secrets file from its Cluster, and refuses a Cluster
// without one and a secrets file that does not exist. A lab of one cluster keeps its client file
// in chalkctl.json, a lab of several one per cluster.
func TestLabClusters(t *testing.T) {
	dir := t.TempDir()
	path := writeLabFiles(t, dir, strings.Replace(testLab, "  nodes:\n", "  nodes:\n    o1: {mac: \"52:54:00:7b:00:21\"}\n", 1))
	clusters := func() ([]labCluster, error) {
		lf, docs := loadLab(t, path)
		nodes, _, err := labNodes(docs, lf)
		if err != nil {
			t.Fatal(err)
		}
		return labClusters(docs, &lab.Lab{Dir: "/state/lab", Name: "lab", Nodes: nodes})
	}
	if _, err := clusters(); err == nil || !strings.Contains(err.Error(), "the secrets file of Cluster lab") {
		t.Errorf("labClusters without lab's secrets file = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := clusters(); err == nil || !strings.Contains(err.Error(), "Cluster other names no secrets file in spec.secrets.file") {
		t.Errorf("labClusters of a Cluster without a secrets file = %v", err)
	}
	inv := filepath.Join(dir, "chalkos.yaml")
	data, _ := os.ReadFile(inv)
	data = bytes.Replace(data, []byte("metadata: {name: other}\nspec: {"), []byte("metadata: {name: other}\nspec: {secrets: {file: {path: other/secrets.json}}, "), 1)
	if err := os.WriteFile(inv, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other", "secrets.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := clusters()
	if err != nil {
		t.Fatal(err)
	}
	want := []labCluster{
		{"lab", filepath.Join(dir, "secrets.json"), "/state/lab/chalkctl-lab.json", "lab-lab", []string{"n1", "n2"}},
		{"other", filepath.Join(dir, "other", "secrets.json"), "/state/lab/chalkctl-other.json", "lab-other", []string{"o1"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("labClusters = %+v, want %+v", got, want)
	}
	if got := clientPath("/state/lab", "lab", 1); got != "/state/lab/chalkctl.json" {
		t.Errorf("the client file of a lab of one cluster = %s", got)
	}
	if got := contextName("quickstart", "lab", 1); got != "quickstart" {
		t.Errorf("the context of a lab of one cluster = %s", got)
	}
}

// TestSetUpInstallsEachCluster writes a client file per cluster and installs each node with its
// cluster's secrets file and --cluster, as a lab of two clusters needs.
func TestSetUpInstallsEachCluster(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Chdir(t.TempDir())
	a, out := testApp()
	var runs []string
	a.chalkctl = func(_ context.Context, _ io.Writer, args ...string) error {
		runs = append(runs, strings.Join(args, " "))
		return nil
	}
	// The node waited for is the lab's, with the port the lab assigned after labClusters ran.
	a.maintenance = func(_ context.Context, _ *lab.Lab, n lab.Node) (string, error) {
		return "fp-" + n.Name + "-" + strconv.Itoa(n.ChalkdPort), nil
	}
	l := &lab.Lab{Dir: "/state/lab", Name: "lab", Nodes: []lab.Node{{Name: "k1", ChalkdPort: 15001}, {Name: "r1", ChalkdPort: 15002}}}
	clusters := []labCluster{
		{name: "lab", secrets: "/src/lab.json", client: "/state/lab/chalkctl-lab.json", context: "lab-lab", nodes: []string{"k1"}},
		{name: "net", secrets: "/src/net.json", client: "/state/lab/chalkctl-net.json", context: "lab-net", nodes: []string{"r1"}},
	}
	if err := a.setUp(t.Context(), l, clusters); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"client new --name chalklab --role admin --ttl 8760h --out /state/lab/chalkctl-lab.json --file /state/lab/chalkos.yaml --cluster lab --secrets /src/lab.json",
		"client new --name chalklab --role admin --ttl 8760h --out /state/lab/chalkctl-net.json --file /state/lab/chalkos.yaml --cluster net --secrets /src/net.json",
		"install k1 --fingerprint fp-k1-15001 --file /state/lab/chalkos.yaml --cluster lab --secrets /src/lab.json",
		"install r1 --fingerprint fp-r1-15002 --file /state/lab/chalkos.yaml --cluster net --secrets /src/net.json",
	}
	if !slices.Equal(runs, want) {
		t.Errorf("chalkctl runs:\n%s\nwant:\n%s", strings.Join(runs, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(out.String(), "try chalkctl status --context lab-net") {
		t.Errorf("output names no command on net:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(config, "chalkos", contexts.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if want := `version: 1
current: lab-lab
contexts:
  lab-lab:
    file: /state/lab/chalkos.yaml
    cluster: lab
    client: /state/lab/chalkctl-lab.json
  lab-net:
    file: /state/lab/chalkos.yaml
    cluster: net
    client: /state/lab/chalkctl-net.json
`; string(data) != want {
		t.Errorf("config.yaml:\n%s\nwant:\n%s", data, want)
	}
}

// TestContextsOfALab keeps contexts of other cluster files: a create whose context names one
// fails before it makes anything, and destroy deletes only the contexts of the lab's cluster
// files, and the current context with them, but not the lab's client files, which go with the
// lab's state.
func TestContextsOfALab(t *testing.T) {
	dir := writeLab(t)
	cfg, err := contexts.Load(contexts.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Set("site", contexts.Context{File: "/home/alice/site", Cluster: "site"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Set("lab", contexts.Context{File: "/home/alice/lab/chalkos.yaml", Cluster: "lab"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	l := &lab.Lab{Dir: "/state/lab", Name: "lab"}
	clusters := []labCluster{{name: "lab", client: "/state/lab/chalkctl.json", context: "lab"}}
	err = registerContexts(l, clusters)
	if want := "chalklab registers the context lab for the lab's cluster lab, but a context lab of the cluster files /home/alice/lab/chalkos.yaml exists; chalkctl context delete lab removes it, or rename the lab in its lab file"; err == nil || err.Error() != want {
		t.Errorf("registerContexts over another context = %v, want %s", err, want)
	}
	if err := checkContexts(cfg, l, []labCluster{{name: "Lab", context: "Lab"}}); err == nil || !strings.Contains(err.Error(), `"Lab" is no context name`) {
		t.Errorf("checkContexts of an invalid name = %v", err)
	}

	clusters[0].client = filepath.Join(dir, clientFile)
	if err := os.WriteFile(clusters[0].client, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Delete("lab"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	if err := registerContexts(&lab.Lab{Dir: dir, Name: "lab"}, clusters); err != nil {
		t.Fatal(err)
	}
	// Registering again, as for a lab whose state was removed by hand, replaces the lab's own.
	if err := registerContexts(&lab.Lab{Dir: dir, Name: "lab"}, clusters); err != nil {
		t.Fatal(err)
	}
	if cfg, err = contexts.Load(contexts.Dir()); err != nil {
		t.Fatal(err)
	}
	if cfg.Current != "lab" || cfg.Contexts["lab"].File != filepath.Join(dir, fleetFile) {
		t.Fatalf("after registerContexts: current %s, lab %+v", cfg.Current, cfg.Contexts["lab"])
	}

	a, out := testApp()
	if err := a.run(context.Background(), []string{"destroy"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "deleted the context lab\n") {
		t.Errorf("destroy printed %q", out)
	}
	if cfg, err = contexts.Load(contexts.Dir()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.Names(), ","); got != "site" || cfg.Current != "" {
		t.Errorf("after destroy: contexts %s, current %q; want site and none", got, cfg.Current)
	}
}

// loadLab reads the lab file at path and the cluster files it names.
func loadLab(t *testing.T, path string) (*labFile, *fleet.Documents) {
	t.Helper()
	lf, err := readLabFile(path)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := loadDocuments(t.Context(), lf, chalkbuild.Registry{})
	if err != nil {
		t.Fatal(err)
	}
	return lf, inv
}
