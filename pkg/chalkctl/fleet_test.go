package chalkctl

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/fleet"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/revoked"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	"github.com/trevex/chalkos/pkg/sdk/sdktest"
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
	f := flavor.ClusterFlags{Fleet: path}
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
	if err := ta.app.perCluster(context.Background(), &f, []string{"node9"}, false, run); err == nil || !errors.Is(err, cli.ErrUsage) || !strings.HasSuffix(err.Error(), "no pool of the fleet site lists the node node9") {
		t.Errorf("a node of no cluster = %v", err)
	}
}

func TestFleetNamesTheSecretsFile(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, strings.Replace(twoClusters, "spec:\n  images:", "spec:\n  secrets: {file: {path: s.json}}\n  images:", 1))
	cf := flavor.ClusterFlags{Fleet: path}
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
	cf := flavor.ClusterFlags{Fleet: path}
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
	err := ta.run(context.Background(), []string{"validate", "node1", "--fleet", path})
	const want = "Cluster lab: the image node-metal of StaticMachinePool lab carries the flavor router, not kubernetes; every image of a cluster carries the cluster's flavor"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("validate = %v, want %q", err, want)
	}
}

// TestFleetDocumentsInADirectory reads the fleet documents of every *.yaml file of the directory
// --fleet names.
func TestFleetDocumentsInADirectory(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	docs := strings.SplitN(testFleetYAML, "---\n", 2)
	writeFile(t, filepath.Join(ta.dir, "fleet", "fleet.yaml"), strings.Replace(docs[0], "directory: images/test-metal", "directory: ../images/test-metal", 1))
	writeFile(t, filepath.Join(ta.dir, "fleet", "lab.yaml"), strings.ReplaceAll(strings.ReplaceAll(docs[1], "[cluster.yaml]", "[../cluster.yaml]"), "[nodes/n1.yaml]", "[../nodes/n1.yaml]"))
	if err := ta.run(context.Background(), []string{"validate", "--fleet", filepath.Join(ta.dir, "fleet")}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "n1: valid") {
		t.Errorf("stdout = %q", ta.stdout)
	}
}

// splitLab is an upgrade lab of the control planes, whose images are built, with n1 in a cluster
// of its own, as splitN1 leaves it.
func splitLab(t *testing.T, controlPlanes int) *upgradeLab {
	t.Helper()
	l := newUpgradeLab(t, controlPlanes)
	l.useFleet(t, map[string]string{"cp-metal": testUpgradeImage(t, "cp-metal", "0.1.0"), "w-metal": testUpgradeImage(t, "w-metal", "0.1.0"), "plain-metal": testUpgradeImage(t, "plain-metal", "0.1.0")})
	l.splitN1(t)
	return l
}

// runLab runs chalkctl as run does on the cluster lab alone, with the addresses of its nodes:
// every node but n1, which splitN1 moved to the cluster edge.
func (l *upgradeLab) runLab(args ...string) error {
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(l.addrs)), func(n string) bool { return n == "n1" })
	return l.ta.run(context.Background(), append(append(args, "--cluster", "lab", "--fleet", l.fleetFile), l.addressArgs(names...)...))
}

// splitN1 moves the upgrade lab's n1, which runs plain-metal without Kubernetes, into a cluster of
// its own, edge, which lab depends on.
func (l *upgradeLab) splitN1(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile(l.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	docs := strings.Replace(string(data), "clusterRef: {name: lab}\n  imageName: plain-metal", "clusterRef: {name: edge}\n  imageName: plain-metal", 1)
	docs = strings.Replace(docs, "spec: {flavor: kubernetes, files: [cluster.yaml]}\n", "spec: {flavor: kubernetes, dependsOn: [{name: edge}], files: [cluster.yaml]}\n"+
		"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: edge}\nspec: {files: [cluster.yaml]}\n", 1)
	if docs == string(data) || !strings.Contains(docs, "name: edge}\n  imageName") {
		t.Fatalf("cannot split n1 off the lab's fleet documents:\n%s", data)
	}
	writeFile(t, l.fleetFile, docs)
	// edge has a node CA of its own, which issues n1's certificate.
	if _, ok := l.ta.secrets.Clusters["edge"]; !ok {
		if err := l.ta.secrets.AddCluster("edge", "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	data, err = l.ta.secrets.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(l.ta.dir, "secrets.json"), string(data))
	edge, err := l.ta.secrets.NodeCAOf("edge")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := pki.IssueNode(edge, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := l.nodes["n1"].cert.Replace(cert.Certificate, cert.Key, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// editFleet replaces old by new in the lab's fleet documents, which must hold old.
func (l *upgradeLab) editFleet(t *testing.T, old, new string) {
	t.Helper()
	data, err := os.ReadFile(l.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("the fleet documents hold no %q:\n%s", old, data)
	}
	writeFile(t, l.fleetFile, strings.Replace(string(data), old, new, 1))
}

func TestApplyWithoutNodesAppliesEveryNodeOfTheCluster(t *testing.T) {
	l := splitLab(t, 1)
	l.editFleet(t, "files: [nodes/w2.yaml]}", "files: [nodes/w2.yaml], locked: true}")
	if err := l.runLab("config", "apply"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cp1", "w1", "w3"} {
		if got := l.nodes[name].config; got != l.fleetConfig(name) {
			t.Errorf("%s runs %q, want its config", name, got)
		}
	}
	if l.nodes["w2"].config != "" || l.nodes["n1"].config != "" {
		t.Errorf("w2 runs %q and n1 %q, want neither delivered", l.nodes["w2"].config, l.nodes["n1"].config)
	}
	if want := "w2 is locked in StaticMachinePool pool-w-metal; name it to apply its config\n"; !strings.Contains(l.ta.stderr.String(), want) {
		t.Errorf("stderr = %q, want %q", l.ta.stderr, want)
	}
	if err := l.run("config", "apply", "w2"); err != nil {
		t.Fatal(err)
	}
	if got := l.nodes["w2"].config; got != l.fleetConfig("w2") {
		t.Errorf("w2 named runs %q, want its config", got)
	}
}

func TestApplyRunsEachClusterInOrder(t *testing.T) {
	l := splitLab(t, 1)
	if err := l.run("config", "apply"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cp1", "w1", "w2", "w3", "n1"} {
		if got := l.nodes[name].config; got != l.fleetConfig(name) {
			t.Errorf("%s runs %q, want its config", name, got)
		}
	}
	out := l.ta.stdout.String()
	edge, lab := strings.Index(out, "cluster edge (plain)\n"), strings.Index(out, "cluster lab (kubernetes)\n")
	if edge < 0 || lab < edge {
		t.Errorf("stdout = %q, want edge's header before lab's", out)
	}
	runs := filepath.Join(l.ta.dir, "runs")
	for _, cluster := range []string{"edge", "lab"} {
		if rec, err := engine.ReadRecord(runs, cluster); err != nil || rec == nil || rec.Cluster != cluster || rec.State != engine.Succeeded {
			t.Errorf("the record of %s: %+v, %v", cluster, rec, err)
		}
	}
}

func TestUpgradePoolImage(t *testing.T) {
	l := splitLab(t, 3)
	w := testUpgradeImage(t, "w-metal", "0.2.0")
	if err := l.runLab("upgrade", "--yes", "--pool", "pool-w-metal="+w); err != nil {
		t.Fatalf("upgrade --pool: %v\n%s", err, l.ta.stdout)
	}
	images := l.images()
	for _, name := range []string{"w1", "w2", "w3"} {
		if images[name] != "0.2.0" {
			t.Errorf("%s runs %s, want 0.2.0 from --pool", name, images[name])
		}
	}
	for _, name := range []string{"cp1", "cp2", "cp3"} {
		if images[name] != "0.1.0" {
			t.Errorf("%s runs %s, want its fleet image", name, images[name])
		}
	}
	err := l.runLab("upgrade", "--yes", "--pool", "nope="+w)
	if err == nil || !strings.Contains(err.Error(), "--pool nope=…: the cluster lab has no pool nope; its pools are pool-cp-metal and pool-w-metal") {
		t.Errorf("upgrade --pool nope = %v", err)
	}
}

func TestRolloutDefaults(t *testing.T) {
	lab := func() *upgradeLab {
		l := splitLab(t, 3)
		l.editFleet(t, "spec: {flavor: kubernetes, dependsOn", "spec: {rollout: {maxUnavailable: 2, trial: 5m}, flavor: kubernetes, dependsOn")
		return l
	}
	l := lab()
	if err := l.runLab("upgrade", "--yes", "--image", testUpgradeImage(t, "w-metal", "0.2.0"), "--until", "stage"); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, l.ta.stdout)
	}
	if rec := l.readRunOf("lab"); rec.Inputs.MaxUnavailable != 2 || !slices.ContainsFunc(rec.Plan[0].Waves, func(w []string) bool { return len(w) == 2 }) {
		t.Errorf("the upgrade's record: maxUnavailable %d, waves %v; want batches of 2", rec.Inputs.MaxUnavailable, rec.Plan[0].Waves)
	}
	l = lab()
	if err := l.runLab("upgrade", "--yes", "--image", testUpgradeImage(t, "w-metal", "0.2.0"), "--until", "stage", "--max-unavailable", "1"); err != nil {
		t.Fatalf("upgrade --max-unavailable 1: %v\n%s", err, l.ta.stdout)
	}
	if rec := l.readRunOf("lab"); rec.Inputs.MaxUnavailable != 1 {
		t.Errorf("upgrade --max-unavailable 1 recorded %d", rec.Inputs.MaxUnavailable)
	}
	l = lab()
	if err := l.run("config", "apply", "w1", "--until", "deliver"); err != nil {
		t.Fatal(err)
	}
	if rec := l.readRunOf("lab"); rec.Inputs.Try != (5 * time.Minute).String() {
		t.Errorf("config apply recorded --try %q, want the rollout's 5m", rec.Inputs.Try)
	}
}

// readRunOf is the record of the cluster's last run, beside the lab's secrets file.
func (l *upgradeLab) readRunOf(cluster string) *engine.Record {
	l.t.Helper()
	rec, err := engine.ReadRecord(filepath.Join(l.ta.dir, "runs"), cluster)
	if err != nil || rec == nil {
		l.t.Fatalf("the record of %s: %+v, %v", cluster, rec, err)
	}
	return rec
}

// fleetSecrets makes the test cluster's Fleet name the secrets file beside it.
func fleetSecrets(t *testing.T, ta *testApp, source string) {
	t.Helper()
	data, err := os.ReadFile(ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, ta.fleetFile, strings.Replace(string(data), "spec:\n  images:", "spec:\n  secrets: "+source+"\n  images:", 1))
}

// The secrets file the Fleet names is the command's credentials when it has no client file, as
// with --secrets, so the guards that read it run: prune-revoked refuses during a rotation of the
// OS CA. $CHALKOSCONFIG's client file goes first, which records no rotation.
func TestFleetSecretsFileGuardsRevocations(t *testing.T) {
	ta := newTestApp(t)
	flavorCluster(t, ta.fleetFile, "kubernetes")
	fleetSecrets(t, ta, "{file: {path: secrets.json}}")
	addr, cs := revokeNode(t, ta)
	ctx := context.Background()
	if _, err := revoked.Revoke(ctx, cs, "w1", time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC), pki.LeafValidity); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ta.dir, "secrets.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := clustersecrets.Read(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BeginRotation(clustersecrets.RotateOSCA, clusterOf(clustersecrets.RotateOSCA), time.Now()); err != nil {
		t.Fatal(err)
	}
	rotating, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(rotating))
	client := ta.writeConfig(t, "alice", pki.RoleAdmin, 24*time.Hour, time.Now())
	prune := ta.args([]string{"node", "prune-revoked", "--via", "n1"}, addr)
	if err := ta.app.run(ctx, prune); err == nil || !strings.Contains(err.Error(), "records the rotation of the OS CA") {
		t.Errorf("prune-revoked with the Fleet's secrets file = %v, want the rotation's refusal", err)
	}
	t.Setenv("CHALKOSCONFIG", client)
	if err := ta.app.run(ctx, prune); err != nil {
		t.Errorf("prune-revoked with $CHALKOSCONFIG's client file = %v", err)
	}
}

// A Fleet whose secrets are elsewhere than in a file is refused where the command would read its
// secrets, in place of naming a missing client file.
func TestFleetSecretRefRefusesCredentials(t *testing.T) {
	ta := newTestApp(t)
	fleetSecrets(t, ta, "{secretRef: {name: lab}}")
	err := ta.app.run(context.Background(), []string{"status", "n1", "--fleet", ta.fleetFile, "--address", "127.0.0.1:1"})
	if err == nil || !strings.Contains(err.Error(), "Fleet lab: spec.secrets.secretRef names a Kubernetes Secret") {
		t.Errorf("status = %v, want the Fleet's secretRef refused", err)
	}
}

// install refuses to stream a node its pool's image when that image carries another flavor than
// the node's cluster.
func TestInstallRefusesAnImageOfAnotherFlavor(t *testing.T) {
	ta := newTestApp(t)
	img := testUpgradeImage(t, "test-metal", "0.1.0")
	writeFile(t, filepath.Join(img, "repart.d", "50-state.conf"), "[Partition]\nLabel=state\n")
	writeFile(t, ta.fleetFile, strings.Replace(testFleetYAML, "directory: images/test-metal", "directory: "+img, 1))
	flavorCluster(t, ta.fleetFile, "router")
	s := sdktest.Maintenance()
	s.Installer = true
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), []string{"install", "n1", "--fingerprint", s.Fingerprint, "--fleet", ta.fleetFile, "--address", addr})
	const want = "Cluster lab: the image test-metal of StaticMachinePool lab carries the flavor none, not router"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("install = %v, want %q", err, want)
	}
	// An image --image names is compared with the Cluster's flavor, though it carries the flavor of
	// its pool's image.
	err = ta.run(context.Background(), []string{"install", "n1", "--image", img, "--fingerprint", s.Fingerprint, "--fleet", ta.fleetFile, "--address", addr})
	if want := "Cluster lab: --image " + img + " carries the flavor none, not router"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("install --image = %v, want %q", err, want)
	}
}

// upgrade refuses a pool's image, and an image --pool names, that carries another flavor than
// the cluster.
func TestUpgradeRefusesAnImageOfAnotherFlavor(t *testing.T) {
	l := splitLab(t, 3)
	plain := testUpgradeImage(t, "plain-metal", "0.2.0")
	const want = "carries the flavor none, not kubernetes"
	if err := l.runLab("upgrade", "--yes", "--pool", "pool-w-metal="+plain); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("upgrade --pool of a plain image = %v, want %q", err, want)
	}
	// --image gets the same check, for the nodes named and for those running an image of its name.
	plainW := testUpgradeImage(t, "w-metal", "0.2.0")
	md, err := os.ReadFile(filepath.Join(plainW, "metadata.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(plainW, "metadata.json"), strings.Replace(string(md), `"flavor": "kubernetes"`, `"flavor": ""`, 1))
	imageWant := "Cluster lab: --image " + plainW + " " + want
	if err := l.runLab("upgrade", "--yes", "--image", plainW, "w1"); err == nil || !strings.Contains(err.Error(), imageWant) {
		t.Errorf("upgrade --image w1 of a plain image = %v, want %q", err, imageWant)
	}
	if err := l.runLab("upgrade", "--yes", "--image", plainW); err == nil || !strings.Contains(err.Error(), imageWant) {
		t.Errorf("upgrade --image of a plain w-metal = %v, want %q", err, imageWant)
	}
	if images := l.images(); images["w1"] != "0.1.0" {
		t.Errorf("w1 runs %s", images["w1"])
	}
	l.useFleet(t, map[string]string{"cp-metal": testUpgradeImage(t, "cp-metal", "0.1.0"), "w-metal": plain, "plain-metal": testUpgradeImage(t, "plain-metal", "0.1.0")})
	l.splitN1(t)
	if err := l.run("upgrade", "--yes", "w1"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("upgrade to a pool's plain image = %v, want %q", err, want)
	}
	// An --image of the flavor of w1's pool's image, but not of the Cluster's, is refused too.
	if err := l.run("upgrade", "--yes", "--image", plainW, "w1"); err == nil || !strings.Contains(err.Error(), imageWant) {
		t.Errorf("upgrade --image of the pool's flavor = %v, want %q", err, imageWant)
	}
}

// validate over several clusters checks every cluster, though one fails, prints one JSON document
// of every node with its cluster, and names each cluster's failures in its error.
func TestValidateOverSeveralClusters(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	writeFile(t, filepath.Join(ta.dir, "nodes", "n1.yaml"), strings.Join([]string{n1SystemDisk, n1Network, nodeDoc(kubernetes.KindWorker)}, "---\n"))
	writeImageDir(t, filepath.Join(ta.dir, "images", "node-metal"), "node-metal", "metal", testRootHash, true)
	err := ta.run(context.Background(), []string{"validate", "--fleet", path})
	if err == nil || !strings.Contains(err.Error(), "cluster edge: the config of 1 node is invalid:\nthe image router-metal of node router: ") {
		t.Errorf("validate = %v, want edge's router named", err)
	}
	if out := ta.stdout.String(); !strings.Contains(out, "node1: valid") || !strings.Contains(out, "node2: valid") {
		t.Errorf("stdout = %q, want lab's nodes checked after edge failed", out)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"validate", "--fleet", path, "-o", "json"}); err == nil {
		t.Error("validate -o json of an invalid node passed")
	}
	var v validation
	if err := json.Unmarshal(ta.stdout.Bytes(), &v); err != nil {
		t.Fatalf("%v:\n%s", err, ta.stdout)
	}
	if n := v.Nodes; len(n) != 3 || n[0].Cluster != "edge" || n[0].Node != "router" || n[0].Valid ||
		n[1].Cluster != "lab" || n[1].Node != "node1" || !n[1].Valid || n[2].Cluster != "lab" || n[2].Node != "node2" {
		t.Errorf("validate -o json =\n%s", ta.stdout)
	}
}

// upgrade --rollback --pool is refused before any cluster runs, though a cluster without the pool
// runs first.
func TestUpgradeRollbackRefusesPoolBeforeAnyCluster(t *testing.T) {
	l := splitLab(t, 1)
	err := l.run("upgrade", "--yes", "--rollback", "--pool", "pool-w-metal="+testUpgradeImage(t, "w-metal", "0.2.0"))
	if want := "--rollback boots the image the nodes ran before; --pool goes without it"; err == nil || !errors.Is(err, cli.ErrUsage) || strings.Contains(err.Error(), "cluster edge") || !strings.Contains(err.Error(), want) {
		t.Errorf("upgrade --rollback --pool = %v, want %q", err, want)
	}
	if out := l.ta.stdout.String(); strings.Contains(out, "cluster edge") {
		t.Errorf("stdout = %q, want no cluster run", out)
	}
}

// upgrade --pool refuses a pool of a cluster the upgrade does not run.
func TestUpgradePoolOfAnotherCluster(t *testing.T) {
	l := splitLab(t, 1)
	err := l.runLab("upgrade", "--yes", "--pool", "pool-plain-metal="+testUpgradeImage(t, "plain-metal", "0.2.0"))
	if want := "the pool pool-plain-metal is of cluster edge, which this upgrade does not run"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("upgrade --pool = %v, want %q", err, want)
	}
	if images := l.images(); images["n1"] != "0.1.0" {
		t.Errorf("n1 runs %s", images["n1"])
	}
}

// --address names a node of another cluster than --cluster's: refused. A command over several
// clusters leaves such a node out of each other cluster's run.
func TestAddressOfAnotherClustersNode(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	err := ta.run(context.Background(), []string{"status", "node1", "--cluster", "lab", "--fleet", path, "--address", "node1=127.0.0.1:1", "--address", "router=127.0.0.1:1"})
	if want := "router is a node of cluster edge, not of lab"; err == nil || !strings.Contains(err.Error(), want) || !errors.Is(err, cli.ErrUsage) {
		t.Errorf("status --cluster lab --address router=… = %v, want %q", err, want)
	}
	err = ta.run(context.Background(), []string{"status", "--fleet", path, "--address", "node1=127.0.0.1:1", "--address", "router=127.0.0.1:1"})
	if err != nil && strings.Contains(err.Error(), "is a node of cluster") {
		t.Errorf("status over both clusters = %v", err)
	}
}

// rotate os-ca changes every node of the fleet, which this chalkctl rotates only for a fleet of one
// cluster, even with --cluster. Each cluster has its own node CA, which a fleet of several clusters
// names as <cluster>/node-ca.
func TestRotateFleetWideCAsRefusedOnSeveralClusters(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	err := ta.run(context.Background(), []string{"rotate", "os-ca", "--cluster", "lab", "--fleet", path})
	if want := "rotate os-ca changes every node of the fleet, and this chalkctl rotates it only for a fleet of one cluster; the fleet has the clusters edge and lab"; err == nil || err.Error() != want {
		t.Errorf("rotate os-ca = %v, want %q", err, want)
	}
	err = ta.run(context.Background(), []string{"rotate", "node-ca", "--fleet", path})
	if want := "the fleet has the clusters edge and lab; name the node CA to rotate as <cluster>/node-ca"; err == nil || !strings.Contains(err.Error(), want) || !errors.Is(err, cli.ErrUsage) {
		t.Errorf("rotate node-ca = %v, want %q", err, want)
	}
	for args, want := range map[string]string{
		"lab/os-ca":                  "os-ca rotates the OS CA every cluster shares; name no cluster",
		"/node-ca":                   `"/node-ca" names no cluster before the slash`,
		"edge/node-ca --cluster lab": "edge/node-ca names the cluster edge, but --cluster names lab",
	} {
		err := ta.run(context.Background(), append([]string{"rotate", "--fleet", path}, strings.Fields(args)...))
		if err == nil || !strings.Contains(err.Error(), want) || !errors.Is(err, cli.ErrUsage) {
			t.Errorf("rotate %s = %v, want %q", args, err, want)
		}
	}
}

// rotate kubernetes-ca switches the one Kubernetes CA of the secrets file, which every cluster of
// the fleet shares, so it is refused for a fleet of several clusters too, even with --cluster.
func TestRotateKubernetesCARefusedOnSeveralClusters(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	err := ta.run(context.Background(), []string{"rotate", "kubernetes-ca", "--cluster", "lab", "--fleet", path})
	if want := "rotate kubernetes-ca changes the Kubernetes CA of the secrets file, which every cluster of the fleet shares, and this chalkctl rotates it only for a fleet of one cluster; the fleet has the clusters edge and lab"; err == nil || err.Error() != want {
		t.Errorf("rotate kubernetes-ca = %v, want %q", err, want)
	}
}

// A command that takes a client file reads the default client file before the secrets file the
// Fleet names, which grants every key of the cluster: a reader's client file serves status, though
// the Fleet's secrets file is not even there.
func TestDefaultClientFileGoesBeforeTheFleetsSecretsFile(t *testing.T) {
	ta := newTestApp(t)
	fleetSecrets(t, ta, "{file: {path: missing.json}}")
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	reader := ta.writeConfig(t, "alice", pki.RoleReader, 24*time.Hour, time.Now())
	data, err := os.ReadFile(reader)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, defaultConfigPath(ta.home), string(data))
	status := []string{"status", "n1", "--fleet", ta.fleetFile, "--address", addr}
	if err := ta.app.run(context.Background(), status); err != nil {
		t.Errorf("status with the default client file = %v, want it read before the Fleet's secrets file", err)
	}
	if err := ta.app.run(context.Background(), []string{"recovery-key", "n1", "--fleet", ta.fleetFile}); err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Errorf("recovery-key = %v, want the Fleet's secrets file read", err)
	}
}

// On a fleet of several clusters, the commands rotate names to continue a cluster's rotation name
// the cluster in a form rotate takes; the OS CA's names none.
func TestRotateNamesTheClusterOnSeveralClusters(t *testing.T) {
	r := &rotation{kind: clustersecrets.RotateServiceAccountKey, arg: "lab/service-account-key"}
	for in, want := range map[string]string{
		"Continue with chalkctl rotate service-account-key --resume.":       "Continue with chalkctl rotate lab/service-account-key --resume.",
		"finish it with chalkctl rotate service-account-key --finish --now": "finish it with chalkctl rotate lab/service-account-key --finish --now",
		"chalkctl rotate lab/service-account-key --resume":                  "chalkctl rotate lab/service-account-key --resume",
	} {
		if got := r.qualify(in); got != want {
			t.Errorf("qualify(%q) = %q, want %q", in, got, want)
		}
	}
	nodeCA := &rotation{kind: clustersecrets.RotateNodeCA, arg: "lab/node-ca"}
	if got := nodeCA.qualify("chalkctl rotate lab/node-ca --resume"); got != "chalkctl rotate lab/node-ca --resume" {
		t.Errorf("a node CA's argument named twice: %q", got)
	}

	// rotate itself words its refusals so.
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	writeFile(t, filepath.Join(ta.dir, "nodes", "n1.yaml"), strings.Join([]string{n1SystemDisk, n1Network, nodeDoc(kubernetes.KindWorker)}, "---\n"))
	writeImageDir(t, filepath.Join(ta.dir, "images", "node-metal"), "node-metal", "metal", testRootHash, true)
	err := ta.run(context.Background(), ta.withSecrets([]string{"rotate", "service-account-key", "--resume", "--cluster", "lab", "--fleet", path}))
	if want := "start one with chalkctl rotate lab/service-account-key"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("rotate --resume = %v, want %q", err, want)
	}
}
