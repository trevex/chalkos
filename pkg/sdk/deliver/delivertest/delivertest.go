// Package delivertest writes the fleet documents of a small cluster for the tests of package
// deliver and its callers: the cluster lab of the pool lab, whose nodes run the image
// test-metal, an image directory of the fixture schemas built for metal.
package delivertest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/schema/schematest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// SystemDisk is a node's system disk of serial chalk-target.
const SystemDisk = "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {serial: chalk-target}}\n"

// RootHash is the root hash of the image directory's metadata.json.
var RootHash = strings.Repeat("ab", 32)

// Network is a node's static address.
func Network(address string) string {
	return "apiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-uplink}\nspec: {network: {address: [" + address + "/24]}}\n"
}

const fleetYAML = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: lab}
spec:
  images:
    test-metal: {source: {directory: images/test-metal}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec: {files: [cluster.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: lab}
spec:
  clusterRef: {name: lab}
  imageName: test-metal
  machines:
`

const endpointYAML = `apiVersion: chalkos.dev/v1alpha1
kind: Endpoint
metadata: {name: api}
spec: {addresses: [10.0.0.10], ports: [{name: apiserver, port: 6443}, {name: chalkd, port: 50000}]}
`

// WriteFile writes content to path, making its directory.
func WriteFile(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Lab writes the fleet documents of the cluster lab into a new directory and returns the path of
// its chalkos.yaml: the nodes named, n1 at 10.0.0.11 and each next one at the next address, each
// of SystemDisk and its Network in nodes/<node>.yaml, and the image directory
// images/test-metal.
func Lab(t testing.TB, nodes ...string) string {
	t.Helper()
	dir := t.TempDir()
	doc := fleetYAML
	for i, n := range nodes {
		address := fmt.Sprintf("10.0.0.%d", 11+i)
		doc += fmt.Sprintf("    %s: {address: %s, files: [nodes/%s.yaml]}\n", n, address, n)
		WriteFile(t, filepath.Join(dir, "nodes", n+".yaml"), SystemDisk+"---\n"+Network(address))
	}
	WriteFile(t, filepath.Join(dir, "chalkos.yaml"), doc)
	WriteFile(t, filepath.Join(dir, "cluster.yaml"), endpointYAML)
	image := filepath.Join(dir, "images", "test-metal")
	WriteFile(t, filepath.Join(image, "metadata.json"), fmt.Sprintf(`{"schemaVersion": 0, "id": "chalkos", "name": "test-metal", "platform": "metal", "flavor": "", "rootHash": %q, "kinds": []}`, RootHash))
	schematest.Copy(t, filepath.Join(image, "schemas"), sdktest.Schemas...)
	return filepath.Join(dir, "chalkos.yaml")
}

// Load reads the fleet documents at path and returns them and their cluster lab.
func Load(t testing.TB, path string) (*fleet.Set, *fleet.Cluster) {
	t.Helper()
	set, err := fleet.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	fc, err := set.Cluster("lab")
	if err != nil {
		t.Fatal(err)
	}
	return set, fc
}

// Cluster is the deliver.Cluster of Lab's documents of the nodes, without flavors or a resolver.
func Cluster(t testing.TB, nodes ...string) *deliver.Cluster {
	t.Helper()
	set, fc := Load(t, Lab(t, nodes...))
	return deliver.NewCluster(set, fc, nil, nil)
}
