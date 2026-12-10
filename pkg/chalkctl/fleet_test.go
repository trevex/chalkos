package chalkctl

import (
	"cmp"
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

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// twoClusters is cluster files of two clusters: edge, of the edgetest flavor, with the node
// gw, and lab, of the chalktest flavor, with node1 and node2.
const twoClusters = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec: {flavor: chalktest, images: {node-metal: {source: {directory: images/node-metal}}}, files: [cluster.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: edge}
spec: {flavor: edgetest, images: {gw-metal: {source: {directory: images/gw-metal}}}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: edge}
spec:
  clusterRef: {name: edge}
  imageName: gw-metal
  machines:
    gw: {address: 10.0.0.1}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: lab}
spec:
  clusterRef: {name: lab}
  imageName: node-metal
  machines:
    node1: {address: 10.0.0.11, files: [nodes/n1.yaml]}
    node2: {address: 10.0.0.12, files: [nodes/n1.yaml]}
`

// writeTwoClusters writes twoClusters into dir with the files of lab's nodes and returns the
// path of the cluster files.
func writeTwoClusters(t *testing.T, dir string, docs string) string {
	t.Helper()
	writeFile(t, filepath.Join(dir, "cluster.yaml"), testClusterYAML)
	writeFile(t, filepath.Join(dir, "nodes", "n1.yaml"), strings.Join([]string{n1SystemDisk, n1Network}, "---\n"))
	writeFile(t, filepath.Join(dir, "chalkos.yaml"), docs)
	return filepath.Join(dir, "chalkos.yaml")
}

// TestChooseCluster runs a command on the cluster --cluster names, which a context may fill, else
// on the cluster files' only Cluster: with two and neither it is refused, naming them, and so is a
// node of another cluster than the chosen one, naming its cluster.
func TestChooseCluster(t *testing.T) {
	path := writeTwoClusters(t, t.TempDir(), twoClusters)
	set, err := fleet.Load(t.Context(), path, fleet.Options{})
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
		{name: "--cluster and its node", f: flavor.ClusterFlags{Cluster: "lab"}, nodes: []string{"node1"}, want: "lab"},
		{name: "none of two", err: "the documents hold the clusters edge and lab; name one with --cluster or a context"},
		{name: "a node of one of two", nodes: []string{"node1"}, err: "the documents hold the clusters edge and lab; name one with --cluster or a context"},
		{name: "a flavor", f: flavor.ClusterFlags{Flavor: "chalktest"}, want: "lab"},
		{name: "a flavor of none", f: flavor.ClusterFlags{Flavor: "acmedb"}, err: "the documents hold no Cluster of the flavor acmedb"},
		{name: "--cluster and a node of another", f: flavor.ClusterFlags{Cluster: "lab"}, nodes: []string{"gw"},
			err: "gw is a node of cluster edge, not of lab"},
		{name: "the only cluster of a flavor and a node of another", f: flavor.ClusterFlags{Flavor: "chalktest"}, nodes: []string{"gw"},
			err: "gw is a node of cluster edge, not of lab"},
		{name: "an unknown --cluster", f: flavor.ClusterFlags{Cluster: "db"}, err: "the documents declare no Cluster db (they have: edge, lab)"},
		{name: "--cluster over a flavor's only cluster", f: flavor.ClusterFlags{Flavor: "chalktest", Cluster: "edge"}, want: "edge"},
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

func TestClusterNamesTheSecretsFile(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, strings.Replace(twoClusters, "spec: {flavor: chalktest, ", "spec: {flavor: chalktest, secrets: {file: {path: s.json}}, ", 1))
	cf := flavor.ClusterFlags{File: path, Cluster: "lab"}
	got, err := ta.app.secretsPath(context.Background(), flavor.SecretsFlags{Cluster: &cf})
	if err != nil || got != filepath.Join(ta.dir, "s.json") {
		t.Errorf("secrets path = %q, %v", got, err)
	}
	got, err = ta.app.secretsPath(context.Background(), flavor.SecretsFlags{Path: "other.json", Cluster: &cf})
	if err != nil || got != "other.json" {
		t.Errorf("secrets path with --secrets = %q, %v", got, err)
	}
	// The cluster edge names no secrets file.
	edge := flavor.ClusterFlags{File: path, Cluster: "edge"}
	if got, err := ta.app.secretsPath(context.Background(), flavor.SecretsFlags{Cluster: &edge}); err == nil {
		t.Errorf("secrets path of edge = %q", got)
	}
}

func TestClusterSecretRefIsRefused(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, strings.Replace(twoClusters, "spec: {flavor: chalktest, ", "spec: {flavor: chalktest, secrets: {secretRef: {name: site}}, ", 1))
	cf := flavor.ClusterFlags{File: path, Cluster: "lab"}
	_, err := ta.app.secretsPath(context.Background(), flavor.SecretsFlags{Cluster: &cf})
	const want = "Cluster lab: spec.secrets.secretRef names a Kubernetes Secret, which only the chalkos controller reads; give chalkctl the secrets file with --secrets"
	if err == nil || err.Error() != want {
		t.Errorf("secrets path = %v, want %q", err, want)
	}
}

func TestContractOfAnotherFlavorIsRefused(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	writeImageDir(t, filepath.Join(ta.dir, "images", "node-metal"), "node-metal", "metal", testRootHash, false)
	writeFile(t, filepath.Join(ta.dir, "images", "node-metal", "metadata.json"),
		`{"schemaVersion": 0, "id": "chalkos", "name": "node-metal", "platform": "metal", "flavor": "edgetest", "rootHash": "`+testRootHash+`", "kinds": []}`)
	err := ta.run(context.Background(), []string{"validate", "node1", "--cluster", "lab", "--file", path})
	const want = "Cluster lab: the image node-metal of MachinePool lab carries the flavor edgetest, not chalktest; every image of a cluster carries the cluster's flavor"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("validate = %v, want %q", err, want)
	}
}

// TestFileFlag reads the cluster files -f/--file names, a file or a folder whose *.yaml and *.yml
// files are read, else those the context names, else chalkos.yaml in the current directory;
// --fleet and --documents are no flags.
func TestFileFlag(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	validate := func(what string, args ...string) {
		t.Helper()
		ta.stdout.Reset()
		if err := ta.run(context.Background(), append([]string{"validate"}, args...)); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if !strings.Contains(ta.stdout.String(), "n1: valid") {
			t.Errorf("%s: stdout = %q", what, ta.stdout)
		}
	}
	validate("--file FILE", "--file", ta.fleetFile)
	validate("-f FILE", "-f", ta.fleetFile)

	// A folder: the Cluster in a *.yaml file, its pool in a *.yml file.
	docs := strings.SplitN(testFleetYAML, "---\n", 2)
	cluster := strings.Replace(strings.Replace(docs[0], "directory: images/test-metal", "directory: ../images/test-metal", 1), "[cluster.yaml]", "[../cluster.yaml]", 1)
	folder := filepath.Join(ta.dir, "site")
	writeFile(t, filepath.Join(folder, "10-cluster.yaml"), cluster)
	writeFile(t, filepath.Join(folder, "20-pools.yml"), strings.ReplaceAll(docs[1], "[nodes/n1.yaml]", "[../nodes/n1.yaml]"))
	validate("--file FOLDER", "--file", folder)
	validate("-f FOLDER", "-f", folder)

	ta.setContext(t, "site", contexts.Context{File: folder})
	validate("the context's file")
	ta.setContext(t, "site", contexts.Context{})
	t.Chdir(ta.dir)
	validate("./" + fleet.DefaultFile)

	for _, flag := range []string{"--fleet", "--documents"} {
		err := ta.run(context.Background(), []string{"validate", flag, ta.fleetFile})
		if err == nil || !strings.Contains(err.Error(), "unknown flag: "+flag) {
			t.Errorf("%s: %v", flag, err)
		}
	}
}

// scanFlags reads -f in each of pflag's forms, and leaves the flags it does not know alone.
func TestScanFlagsFile(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		file       string
		word, next string
	}{
		{[]string{"status", "-f", "a.yaml"}, "a.yaml", "status", ""},
		{[]string{"status", "-f=a.yaml"}, "a.yaml", "status", ""},
		{[]string{"status", "-fa.yaml"}, "a.yaml", "status", ""},
		{[]string{"status", "--file", "site"}, "site", "status", ""},
		{[]string{"status", "--file=site"}, "site", "status", ""},
		{[]string{"logs", "n1", "-w", "-n", "5"}, "", "logs", "n1"},
		{[]string{"logs", "n1", "-w", "-f", "site", "--unit", "chalkd.service"}, "site", "logs", "n1"},
		{[]string{"node", "diag", "-f", "site", "w1"}, "site", "node", "diag"},
		{[]string{"run", "--", "-f", "x"}, "", "run", "-f"},
	} {
		s := scanFlags(tc.args)
		if s.file != tc.file || s.word != tc.word || s.second != tc.next {
			t.Errorf("scanFlags(%q) = file %q, words %q %q; want %q, %q %q", tc.args, s.file, s.word, s.second, tc.file, tc.word, tc.next)
		}
	}
}

// scanFlags reads -c and --context in each of pflag's forms, and scanContext fills the cluster
// files and cluster from the context in effect: --file drops the context's cluster with its files.
func TestScanFlagsCluster(t *testing.T) {
	ta := newTestApp(t)
	ta.setContext(t, "edge", contexts.Context{File: "/site/chalkos.yaml", Cluster: "edge"})
	ta.setContext(t, "lab", contexts.Context{File: "/home/chalkos.yaml", Cluster: "lab"})
	for _, tc := range []struct {
		args                []string
		file, cluster       string
		word, next, context string
	}{
		{[]string{"a", "greet", "-c", "lab"}, "/home/chalkos.yaml", "lab", "a", "greet", ""},
		{[]string{"a", "greet", "-c=edge"}, "/home/chalkos.yaml", "edge", "a", "greet", ""},
		{[]string{"a", "greet", "-cedge"}, "/home/chalkos.yaml", "edge", "a", "greet", ""},
		{[]string{"a", "greet", "--cluster", "edge"}, "/home/chalkos.yaml", "edge", "a", "greet", ""},
		{[]string{"a", "greet", "--cluster=edge"}, "/home/chalkos.yaml", "edge", "a", "greet", ""},
		{[]string{"a", "-c", "edge", "greet", "-f", "site"}, "site", "edge", "a", "greet", ""},
		{[]string{"a", "greet", "-f", "site"}, "site", "", "a", "greet", ""},
		{[]string{"a", "greet"}, "/home/chalkos.yaml", "lab", "a", "greet", ""},
		{[]string{"a", "greet", "--context", "edge"}, "/site/chalkos.yaml", "edge", "a", "greet", "edge"},
		{[]string{"a", "greet", "--context=edge", "-c", "lab"}, "/site/chalkos.yaml", "lab", "a", "greet", "edge"},
	} {
		s := scanFlags(tc.args)
		if s.context != tc.context {
			t.Errorf("scanFlags(%q) = context %q, want %q", tc.args, s.context, tc.context)
		}
		ta.scanContext(&s)
		if s.file != tc.file || s.cluster != tc.cluster || s.word != tc.word || s.second != tc.next {
			t.Errorf("scanFlags(%q) = file %q, cluster %q, words %q %q; want %q, %q, %q %q", tc.args, s.file, s.cluster, s.word, s.second, tc.file, tc.cluster, tc.word, tc.next)
		}
	}
}

// Every command that takes --cluster takes it as -c too, and no other of its flags as -c: also
// a flavor operation's command, whose arguments and outputs take no shorthand.
func TestClusterShorthand(t *testing.T) {
	ta := newTestApp(t)
	withDescriptor(t, ta)
	ta.app.args = []string{"chalktest", "greet", "--file", ta.fleetFile}
	root := newCommand(ta.app)
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	seen := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		c.InitDefaultHelpFlag()
		if f := c.Flags().Lookup("cluster"); f != nil {
			seen++
			if f.Shorthand != "c" {
				t.Errorf("%s takes --cluster as -%s, want -c", c.CommandPath(), f.Shorthand)
			}
		}
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Shorthand == "c" && f.Name != "cluster" {
				t.Errorf("%s takes --%s as -c", c.CommandPath(), f.Name)
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	if greet, _, err := root.Find([]string{"chalktest", "greet"}); err != nil || greet.Flags().ShorthandLookup("c") == nil {
		t.Errorf("chalktest greet takes no -c: %v", err)
	}
	if seen < 20 {
		t.Errorf("only %d commands take --cluster", seen)
	}
}

// splitLab is an upgrade lab of the coordinators, whose images are built, with n1 in a cluster
// of its own, as splitN1 leaves it.
func splitLab(t *testing.T, coordinators int) *upgradeLab {
	t.Helper()
	l := newUpgradeLab(t, coordinators)
	l.useFleet(t, map[string]string{"cp-metal": testUpgradeImage(t, "cp-metal", "0.1.0"), "w-metal": testUpgradeImage(t, "w-metal", "0.1.0"), "plain-metal": testUpgradeImage(t, "plain-metal", "0.1.0")})
	l.splitN1(t)
	return l
}

// runLab runs chalkctl as run does on the cluster lab alone, with the addresses of its nodes:
// every node but n1, which splitN1 moved to the cluster edge.
func (l *upgradeLab) runLab(args ...string) error { return l.runOn("lab", args...) }

// runOn runs chalkctl as run does on the cluster, lab or edge, alone, with the addresses of its
// nodes and its secrets file: n1 alone of edge, which splitN1 made, and every other node of lab.
func (l *upgradeLab) runOn(cluster string, args ...string) error {
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(l.addrs)), func(n string) bool { return (n == "n1") != (cluster == "edge") })
	args = append(append(args, "--cluster", cluster, "--file", l.fleetFile), l.addressArgs(names...)...)
	if cluster == "edge" {
		args = append(args, "--secrets", filepath.Join(l.ta.dir, "edge.json"))
	}
	return l.ta.run(context.Background(), args)
}

// splitN1 moves the upgrade lab's n1, which runs the plain image plain-metal, into a cluster of
// its own, edge, with a secrets file of its own, edge.json, whose node issuer issues n1's
// certificate.
func (l *upgradeLab) splitN1(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile(l.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	docs := strings.Replace(string(data), "clusterRef: {name: lab}\n  imageName: plain-metal", "clusterRef: {name: edge}\n  imageName: plain-metal", 1)
	docs += otherCluster(t, docs, "edge", "  files: [cluster.yaml]\n")
	if !strings.Contains(docs, "name: edge}\n  imageName") {
		t.Fatalf("cannot split n1 off the lab's cluster files:\n%s", data)
	}
	writeFile(t, l.fleetFile, docs)
	path := filepath.Join(l.ta.dir, "edge.json")
	if _, err := os.Stat(path); err == nil {
		return
	}
	edge, err := clustersecrets.Generate("edge", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, err = edge.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data))
	l.serve(t, l.nodes["n1"], edge)
}

// editFleet replaces old by new in the lab's cluster files, which must hold old.
func (l *upgradeLab) editFleet(t *testing.T, old, new string) {
	t.Helper()
	data, err := os.ReadFile(l.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("the cluster files hold no %q:\n%s", old, data)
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
	if want := "w2 is locked by MachinePool pool-w-metal (" + l.fleetFile + "); name it to apply its config\n"; !strings.Contains(l.ta.stderr.String(), want) {
		t.Errorf("stderr = %q, want %q", l.ta.stderr, want)
	}
	if err := l.runLab("config", "apply", "w2"); err != nil {
		t.Fatal(err)
	}
	if got := l.nodes["w2"].config; got != l.fleetConfig("w2") {
		t.Errorf("w2 named runs %q, want its config", got)
	}
}

// config apply, upgrade and status refuse documents of two clusters without --cluster, before
// any node is reached or any run opens.
func TestCommandsOfTwoClustersNeedACluster(t *testing.T) {
	l := splitLab(t, 1)
	const want = "the documents hold the clusters edge and lab; name one with --cluster"
	for _, args := range [][]string{{"config", "apply"}, {"upgrade", "--yes"}, {"status"}, {"status", "--endpoints"}} {
		if err := l.run(args...); err == nil || !errors.Is(err, cli.ErrUsage) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %q", strings.Join(args, " "), err, want)
		}
	}
	if err := l.run("config", "apply", "--cluster", "lab", "n1"); err == nil || !strings.Contains(err.Error(), "n1 is a node of cluster edge, not of lab") {
		t.Errorf("config apply --cluster lab n1 = %v", err)
	}
	if _, err := os.Stat(filepath.Join(l.ta.dir, "runs")); err == nil {
		t.Error("a run opened before the refusal")
	}
	for _, name := range []string{"cp1", "w1", "n1"} {
		if l.nodes[name].config != "" {
			t.Errorf("%s runs %q, want nothing delivered", name, l.nodes[name].config)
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
		l.editFleet(t, "metadata: {name: lab}\nspec:\n  flavor: chalktest\n", "metadata: {name: lab}\nspec:\n  rollout: {maxUnavailable: 2, trial: 5m}\n  flavor: chalktest\n")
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
	if err := l.runLab("config", "apply", "w1", "--until", "deliver"); err != nil {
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

// fleetSecrets makes the test cluster's Cluster name its secrets source.
func fleetSecrets(t *testing.T, ta *testApp, source string) {
	t.Helper()
	data, err := os.ReadFile(ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, ta.fleetFile, strings.Replace(string(data), "metadata: {name: lab}\nspec:\n", "metadata: {name: lab}\nspec:\n  secrets: "+source+"\n", 1))
}

// The secrets file the Cluster names is the command's credentials when it has no --secrets: node
// revoke writes the revocation to it.
func TestClusterSecretsFileTakesRevocations(t *testing.T) {
	ta := newTestApp(t)
	fleetSecrets(t, ta, "{file: {path: secrets.json}}")
	if err := ta.app.run(context.Background(), []string{"node", "revoke", "w9", "--file", ta.fleetFile, "--address", "n1=127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := ta.readSecrets(t).CutoffOf("w9"); !ok {
		t.Error("the Cluster's secrets file has no cutoff of w9")
	}
}

// A Cluster whose secrets are elsewhere than in a file is refused where the command would read its
// secrets, in place of naming a missing client file.
func TestClusterSecretRefRefusesCredentials(t *testing.T) {
	ta := newTestApp(t)
	fleetSecrets(t, ta, "{secretRef: {name: lab}}")
	err := ta.app.run(context.Background(), []string{"status", "n1", "--file", ta.fleetFile, "--address", "127.0.0.1:1"})
	if err == nil || !strings.Contains(err.Error(), "Cluster lab: spec.secrets.secretRef names a Kubernetes Secret") {
		t.Errorf("status = %v, want the Cluster's secretRef refused", err)
	}
}

// install refuses to stream a node its pool's image when that image carries another flavor than
// the node's cluster.
func TestInstallRefusesAnImageOfAnotherFlavor(t *testing.T) {
	ta := newTestApp(t)
	img := testUpgradeImage(t, "test-metal", "0.1.0")
	writeFile(t, filepath.Join(img, "repart.d", "50-state.conf"), "[Partition]\nLabel=state\n")
	writeFile(t, ta.fleetFile, strings.Replace(testFleetYAML, "directory: images/test-metal", "directory: "+img, 1))
	flavorCluster(t, ta.fleetFile, "edgetest")
	s := sdktest.Maintenance()
	s.Installer = true
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), []string{"install", "n1", "--fingerprint", s.Fingerprint, "--file", ta.fleetFile, "--address", addr})
	const want = "Cluster lab: the image test-metal of MachinePool lab carries the flavor none, not edgetest"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("install = %v, want %q", err, want)
	}
	// An image --image names is compared with the Cluster's flavor, though it carries the flavor of
	// its pool's image.
	err = ta.run(context.Background(), []string{"install", "n1", "--image", img, "--fingerprint", s.Fingerprint, "--file", ta.fleetFile, "--address", addr})
	if want := "Cluster lab: --image " + img + " carries the flavor none, not edgetest"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("install --image = %v, want %q", err, want)
	}
}

// upgrade refuses a pool's image, and an image --pool names, that carries another flavor than
// the cluster.
func TestUpgradeRefusesAnImageOfAnotherFlavor(t *testing.T) {
	l := splitLab(t, 3)
	plain := testUpgradeImage(t, "plain-metal", "0.2.0")
	const want = "carries the flavor none, not chalktest"
	if err := l.runLab("upgrade", "--yes", "--pool", "pool-w-metal="+plain); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("upgrade --pool of a plain image = %v, want %q", err, want)
	}
	// --image gets the same check, for the nodes named and for those running an image of its name.
	plainW := testUpgradeImage(t, "w-metal", "0.2.0")
	md, err := os.ReadFile(filepath.Join(plainW, "metadata.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(plainW, "metadata.json"), strings.Replace(string(md), `"flavor": "chalktest"`, `"flavor": ""`, 1))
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
	if err := l.runLab("upgrade", "--yes", "w1"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("upgrade to a pool's plain image = %v, want %q", err, want)
	}
	// An --image of the flavor of w1's pool's image, but not of the Cluster's, is refused too.
	if err := l.runLab("upgrade", "--yes", "--image", plainW, "w1"); err == nil || !strings.Contains(err.Error(), imageWant) {
		t.Errorf("upgrade --image of the pool's flavor = %v, want %q", err, imageWant)
	}
}

// validate checks one cluster: the one --cluster names, whose failures alone fail it, and its
// nodes alone in -o json. Without --cluster, documents of two clusters are refused.
func TestValidateOneOfSeveralClusters(t *testing.T) {
	ta := newTestApp(t)
	ta.withoutSecrets(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	writeFile(t, filepath.Join(ta.dir, "nodes", "n1.yaml"), strings.Join([]string{n1SystemDisk, n1Network}, "---\n"))
	writeImageDir(t, filepath.Join(ta.dir, "images", "node-metal"), "node-metal", "metal", testRootHash, true)
	err := ta.run(context.Background(), []string{"validate", "--file", path})
	if want := "the documents hold the clusters edge and lab; name one with --cluster"; err == nil || !errors.Is(err, cli.ErrUsage) || !strings.Contains(err.Error(), want) {
		t.Errorf("validate = %v, want %q", err, want)
	}
	err = ta.run(context.Background(), []string{"validate", "--file", path, "--cluster", "edge"})
	if err == nil || !strings.HasPrefix(err.Error(), "the config of 1 node is invalid:\nthe image gw-metal of node gw: ") {
		t.Errorf("validate --cluster edge = %v, want gw named", err)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"validate", "--file", path, "--cluster", "lab", "-o", "json"}); err != nil {
		t.Fatal(err)
	}
	var v validation
	if err := json.Unmarshal(ta.stdout.Bytes(), &v); err != nil {
		t.Fatalf("%v:\n%s", err, ta.stdout)
	}
	if n := v.Nodes; len(n) != 2 || n[0].Cluster != "lab" || n[0].Node != "node1" || !n[0].Valid || n[1].Cluster != "lab" || n[1].Node != "node2" {
		t.Errorf("validate -o json =\n%s", ta.stdout)
	}
}

// upgrade --rollback --pool is refused before the cluster is chosen.
func TestUpgradeRollbackRefusesPool(t *testing.T) {
	l := splitLab(t, 1)
	err := l.run("upgrade", "--yes", "--rollback", "--pool", "pool-w-metal="+testUpgradeImage(t, "w-metal", "0.2.0"))
	if want := "--rollback boots the image the nodes ran before; --pool goes without it"; err == nil || !errors.Is(err, cli.ErrUsage) || !strings.Contains(err.Error(), want) {
		t.Errorf("upgrade --rollback --pool = %v, want %q", err, want)
	}
}

// upgrade --pool refuses a pool of another cluster than the upgrade's.
func TestUpgradePoolOfAnotherCluster(t *testing.T) {
	l := splitLab(t, 1)
	err := l.runLab("upgrade", "--yes", "--pool", "pool-plain-metal="+testUpgradeImage(t, "plain-metal", "0.2.0"))
	if want := "--pool pool-plain-metal=…: the pool pool-plain-metal is of cluster edge, not of lab"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("upgrade --pool = %v, want %q", err, want)
	}
	if images := l.images(); images["n1"] != "0.1.0" {
		t.Errorf("n1 runs %s", images["n1"])
	}
}

// --address names a node of another cluster than the command's: refused, with a node named and
// without.
func TestAddressOfAnotherClustersNode(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	err := ta.run(context.Background(), []string{"status", "node1", "--cluster", "lab", "--file", path, "--address", "node1=127.0.0.1:1", "--address", "gw=127.0.0.1:1"})
	if want := "gw is a node of cluster edge, not of lab"; err == nil || !strings.Contains(err.Error(), want) || !errors.Is(err, cli.ErrUsage) {
		t.Errorf("status --cluster lab --address gw=… = %v, want %q", err, want)
	}
	err = ta.run(context.Background(), []string{"status", "--cluster", "lab", "--file", path, "--address", "node1=127.0.0.1:1", "--address", "gw=127.0.0.1:1"})
	if want := "gw is a node of cluster edge, not of lab"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("status of lab --address gw=… = %v, want %q", err, want)
	}
}

// rotate names a cluster's target as <cluster>/<name>, or the bare name with --cluster, on
// documents of several clusters.
func TestRotateTargetsOnSeveralClusters(t *testing.T) {
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	for args, want := range map[string]string{
		"node-issuer":                    "the documents have the clusters edge and lab; name the target as <cluster>/node-issuer",
		"ca":                             "the documents have the clusters edge and lab; name the target as <cluster>/ca",
		"lab/os-ca":                      "os-ca is gone: each cluster has its own CA; rotate <cluster>/ca",
		"os-ca":                          "os-ca is gone: each cluster has its own CA; rotate <cluster>/ca",
		"/node-issuer":                   `"/node-issuer" is no target; name one as <cluster>/ca, <cluster>/node-issuer or <cluster>/<material or group>`,
		"edge/node-issuer --cluster lab": "edge/node-issuer names the cluster edge, but --cluster names lab",
		"x/node-issuer":                  "no cluster x in the documents (they have: edge, lab)",
	} {
		err := ta.run(context.Background(), append([]string{"rotate", "--file", path}, strings.Fields(args)...))
		if err == nil || !strings.Contains(err.Error(), want) || !errors.Is(err, cli.ErrUsage) {
			t.Errorf("rotate %s = %v, want %q", args, err, want)
		}
	}
}

// A command that takes a client file reads the context's client file before the secrets file the
// Cluster names, which grants every key of the cluster: a reader's client file serves status, though
// the Cluster's secrets file is not even there.
func TestContextClientFileGoesBeforeTheClustersSecretsFile(t *testing.T) {
	ta := newTestApp(t)
	fleetSecrets(t, ta, "{file: {path: missing.json}}")
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	reader := ta.writeConfig(t, "alice", pki.RoleReader, 24*time.Hour, time.Now())
	ta.setContext(t, "lab", contexts.Context{Client: reader})
	status := []string{"status", "n1", "--file", ta.fleetFile, "--address", addr}
	if err := ta.app.run(context.Background(), status); err != nil {
		t.Errorf("status with the context's client file = %v, want it read before the Cluster's secrets file", err)
	}
	if err := ta.app.run(context.Background(), []string{"recovery-key", "n1", "--file", ta.fleetFile}); err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Errorf("recovery-key = %v, want the Cluster's secrets file read", err)
	}
}

// On a fleet of several clusters, the commands rotate names to continue a cluster's rotation name
// the cluster in a form rotate takes; the cluster CA's names none.
func TestRotateNamesTheClusterOnSeveralClusters(t *testing.T) {
	// rotate itself words its refusals so.
	ta := newTestApp(t)
	path := writeTwoClusters(t, ta.dir, twoClusters)
	writeFile(t, filepath.Join(ta.dir, "nodes", "n1.yaml"), strings.Join([]string{n1SystemDisk, n1Network}, "---\n"))
	writeImageDir(t, filepath.Join(ta.dir, "images", "node-metal"), "node-metal", "metal", testRootHash, true)
	err := ta.run(context.Background(), ta.withSecrets([]string{"rotate", "serviceAccountKey", "--resume", "--cluster", "lab", "--file", path}))
	if want := "start one with chalkctl rotate lab/serviceAccountKey"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("rotate --resume = %v, want %q", err, want)
	}
}

// A command reads the secrets file of the Cluster it runs on; a Cluster whose secrets are in a
// Kubernetes Secret is refused.
func TestSecretsFileOfTheCluster(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chalkos.yaml")
	writeFile(t, path, `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: a}
spec: {secrets: {file: {path: a.age}}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: b}
spec: {secrets: {secretRef: {name: b-secrets}}}
`)
	docs, err := fleet.Load(t.Context(), path, fleet.Options{})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := docs.Cluster("a")
	if got, err := clusterSecretsPath(a); err != nil || got != filepath.Join(dir, "a.age") {
		t.Errorf("clusterSecretsPath(a) = %q, %v", got, err)
	}
	b, _ := docs.Cluster("b")
	if _, err := clusterSecretsPath(b); err == nil || !strings.Contains(err.Error(), "Cluster b: spec.secrets.secretRef names a Kubernetes Secret, which only the chalkos controller reads") {
		t.Errorf("clusterSecretsPath(b) = %v", err)
	}
}

// siteCluster is cluster files of the one Cluster site.
const siteCluster = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec: {images: {site-metal: {source: {directory: images/site-metal}}}}
`

// resolveContext fills the flags of a command a client file may run, given args, from the
// contexts, as chalkctl does before the command runs, and returns them.
func resolveContext(t *testing.T, ta *testApp, client bool, args ...string) (map[string]string, error) {
	t.Helper()
	var f flavor.NodeFlags
	cmd := &cobra.Command{Use: "x"}
	if client {
		f.RegisterClient(cmd.Flags())
	} else {
		f.Register(cmd.Flags())
	}
	cmd.Flags().String(contextFlag, "", "")
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	cmd.SetContext(context.Background())
	if err := ta.app.selectContext(cmd); err != nil {
		return nil, err
	}
	if err := ta.app.chooseCredentials(cmd.Context(), cmd); err != nil {
		return nil, err
	}
	return map[string]string{"file": f.File, "cluster": f.Cluster, "client": f.Client, "secrets": f.Secrets.Path}, nil
}

// TestContextPrecedence fills the cluster files, cluster and credentials a command was not given:
// --context beats $CHALKOSCONTEXT, which beats ./chalkos.yaml, which beats the current context
// when it is other cluster files than the context's. -f drops the context's cluster, -c alone
// keeps its files; the credentials are the context's when its cluster is the command's, else
// those of the one context of the command's files and cluster. A command a client may run takes
// the context's client file before its secrets file; one that needs the secrets file takes its
// secrets file.
func TestContextPrecedence(t *testing.T) {
	ta := newTestApp(t)
	home := writeTwoClusters(t, filepath.Join(ta.dir, "home"), twoClusters)
	site := filepath.Join(ta.dir, "site", "chalkos.yaml")
	writeFile(t, site, siteCluster)
	other := filepath.Join(ta.dir, "other")
	writeFile(t, filepath.Join(other, "chalkos.yaml"), strings.Replace(siteCluster, "name: site", "name: other", 1))
	empty := filepath.Join(ta.dir, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	ta.setContext(t, "edge", contexts.Context{File: home, Cluster: "edge", Client: "/c/edge.json"})
	ta.setContext(t, "site", contexts.Context{File: filepath.Dir(site), Cluster: "site", Client: "/c/site.json", Secrets: "/s/site.age"})
	ta.setContext(t, "lab", contexts.Context{File: home, Cluster: "lab", Client: "/c/lab.json"})
	cfg, err := contexts.Load(ta.configDir)
	if err != nil {
		t.Fatal(err)
	}
	// vault holds a secrets file alone, which a command a client may run takes too.
	cfg.Contexts["vault"] = &contexts.Context{File: other, Cluster: "other", Secrets: "/s/vault.age"}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		dir    string
		env    string
		args   []string
		secret bool
		want   map[string]string
		err    string
	}{
		{name: "current", want: map[string]string{"file": home, "cluster": "lab", "client": "/c/lab.json"}},
		{name: "-c of another context's cluster", args: []string{"-c", "edge"}, want: map[string]string{"file": home, "cluster": "edge", "client": "/c/edge.json"}},
		{name: "--context", args: []string{"--context", "edge"}, want: map[string]string{"file": home, "cluster": "edge", "client": "/c/edge.json"}},
		{name: "$CHALKOSCONTEXT", env: "edge", want: map[string]string{"file": home, "cluster": "edge", "client": "/c/edge.json"}},
		{name: "--context over $CHALKOSCONTEXT", env: "edge", args: []string{"--context", "lab"}, want: map[string]string{"file": home, "cluster": "lab", "client": "/c/lab.json"}},
		{name: "client over secrets", args: []string{"--context", "site"}, want: map[string]string{"file": filepath.Dir(site), "cluster": "site", "client": "/c/site.json"}},
		{name: "secrets without a client", args: []string{"--context", "vault"}, want: map[string]string{"file": other, "cluster": "other", "secrets": "/s/vault.age"}},
		{name: "secrets of a command that needs them", args: []string{"--context", "site"}, secret: true, want: map[string]string{"file": filepath.Dir(site), "cluster": "site", "secrets": "/s/site.age"}},
		{name: "a command that needs secrets takes no client", secret: true, want: map[string]string{"file": home, "cluster": "lab"}},
		{name: "-f drops the context's cluster", args: []string{"-f", site}, want: map[string]string{"file": site, "client": "/c/site.json"}},
		{name: "-f of a context's files, by cluster", args: []string{"-f", other}, want: map[string]string{"file": other, "secrets": "/s/vault.age"}},
		{name: "--secrets", args: []string{"--secrets", "x.age"}, want: map[string]string{"file": home, "cluster": "lab", "secrets": "x.age"}},
		{name: "--client", args: []string{"--client", "x.json"}, want: map[string]string{"file": home, "cluster": "lab", "client": "x.json"}},
		{name: "./chalkos.yaml beats current, its context by cluster", dir: other, want: map[string]string{"secrets": "/s/vault.age"}},
		{name: "--context beats ./chalkos.yaml", dir: other, args: []string{"--context", "lab"}, want: map[string]string{"file": home, "cluster": "lab", "client": "/c/lab.json"}},
		{name: "$CHALKOSCONTEXT beats ./chalkos.yaml", dir: other, env: "edge", want: map[string]string{"file": home, "cluster": "edge", "client": "/c/edge.json"}},
		{name: "./chalkos.yaml of the current context", dir: filepath.Dir(home), want: map[string]string{"file": home, "cluster": "lab", "client": "/c/lab.json"}},
		{name: "./chalkos.yaml of another context, by cluster", dir: filepath.Dir(site), args: []string{"-c", "site"}, want: map[string]string{"cluster": "site", "client": "/c/site.json"}},
		{name: "a missing context", args: []string{"--context", "lab2"}, err: "context lab2 does not exist; chalkctl context list shows the contexts"},
		{name: "a missing $CHALKOSCONTEXT", env: "lab2", err: "context lab2 does not exist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(cmp.Or(tc.dir, empty))
			t.Setenv(contexts.Env, tc.env)
			got, err := resolveContext(t, ta, !tc.secret, tc.args...)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"file", "cluster", "client", "secrets"} {
				if got[k] != tc.want[k] {
					t.Errorf("%s = %q, want %q", k, got[k], tc.want[k])
				}
			}
		})
	}
}

// Two contexts of the command's cluster files and cluster leave the credentials ambiguous.
func TestContextCredentialsAmbiguous(t *testing.T) {
	ta := newTestApp(t)
	home := writeTwoClusters(t, filepath.Join(ta.dir, "home"), twoClusters)
	ta.setContext(t, "alice-lab", contexts.Context{File: home, Cluster: "lab", Client: "/c/alice.json"})
	ta.setContext(t, "lab", contexts.Context{File: home, Cluster: "lab", Client: "/c/lab.json"})
	ta.setContext(t, "edge", contexts.Context{File: home, Cluster: "edge"})
	t.Chdir(t.TempDir())
	_, err := resolveContext(t, ta, true, "-c", "lab")
	if want := "contexts alice-lab and lab all hold credentials of cluster lab; pass --context"; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
	got, err := resolveContext(t, ta, true, "-c", "lab", "--context", "alice-lab")
	if err != nil || got["client"] != "/c/alice.json" {
		t.Errorf("with --context alice-lab: %v, %v", got, err)
	}
}
