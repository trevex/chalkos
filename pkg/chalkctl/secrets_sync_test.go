package chalkctl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	imagecontract "github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	sdkrotation "github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// acmedbDeclarations are a third party's image's: a cluster token, and with ca a replication CA.
func acmedbDeclarations(ca bool) *materials.Declarations {
	d := &materials.Declarations{
		APIVersion: materials.APIVersion,
		Flavor:     "acmedb",
		Materials:  map[string]materials.Material{"clusterToken": {Type: materials.Random, Bytes: 32}},
	}
	if ca {
		d.Materials["replicationCA"] = materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: "acmedb replication"}, Algorithm: "ecdsa-p256", Lifetime: "5y"}
	}
	return d
}

// writeDeclarations writes the declarations as the secrets.json of the image directory dir, and
// a metadata.json that names their flavor.
func writeDeclarations(t *testing.T, dir string, d *materials.Declarations) {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, materials.File), string(data))
	writeFile(t, filepath.Join(dir, "metadata.json"), `{"schemaVersion": 0, "name": "`+filepath.Base(dir)+`", "platform": "metal", "flavor": "`+d.Flavor+`"}`)
}

// syncFleet writes cluster files of the clusters given into dir: each cluster a flavor and pools
// by name, each pool an image of its cluster, of directory images/<image>, and returns their path.
func syncFleet(t *testing.T, dir string, clusters ...syncCluster) string {
	t.Helper()
	var docs []string
	for _, c := range clusters {
		flavor := ""
		if c.flavor != "" {
			flavor = "flavor: " + c.flavor + ", "
		}
		var images []string
		for _, p := range c.pools {
			if image := p[1] + ": {source: {directory: images/" + p[1] + "}}"; !slices.Contains(images, image) {
				images = append(images, image)
			}
		}
		docs = append(docs, "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: "+c.name+"}\nspec: {"+flavor+"images: {"+strings.Join(images, ", ")+"}, files: [cluster.yaml]}\n")
		for _, p := range c.pools {
			docs = append(docs, "apiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: "+p[0]+"}\nspec:\n  clusterRef: {name: "+c.name+"}\n  imageName: "+p[1]+"\n  machines:\n    "+p[0]+"-n1: {address: 10.0.0.11}\n")
		}
	}
	writeFile(t, filepath.Join(dir, "cluster.yaml"), "")
	path := filepath.Join(dir, "chalkos.yaml")
	writeFile(t, path, strings.Join(docs, "---\n"))
	return path
}

// syncCluster is a cluster of syncFleet: its name, flavor and pools, each a name and an image.
type syncCluster struct {
	name, flavor string
	pools        [][2]string
}

// TestGenSecretsWithFleetDocuments generates the secrets of the cluster --cluster or
// $CHALKOSCLUSTER names, which it needs, and the materials of its images built; a cluster whose image is not built yet is named.
func TestGenSecretsWithFleetDocuments(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "chalktest", [][2]string{{"cp", "node-metal"}}}, syncCluster{"edge", "edgeos", [][2]string{{"edges", "edge-metal"}}})
	writeDeclarations(t, filepath.Join(dir, "images", "node-metal"), secretstest.Declarations())
	out := filepath.Join(dir, "out")
	os.Mkdir(out, 0o755)
	err := ta.run(context.Background(), []string{"gen", "secrets", "--plaintext", "--file", path, "--out", out})
	if want := "gen secrets needs --cluster or $CHALKOSCLUSTER"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("gen secrets = %v, want %q", err, want)
	}
	t.Setenv(fleet.ClusterEnv, "db")
	err = ta.run(context.Background(), []string{"gen", "secrets", "--plaintext", "--file", path, "--out", out})
	if want := "$CHALKOSCLUSTER names the cluster db, which the cluster files do not declare; they declare edge and lab"; err == nil || err.Error() != want {
		t.Errorf("gen secrets with $CHALKOSCLUSTER=db = %v, want %q", err, want)
	}
	t.Setenv(fleet.ClusterEnv, "lab")
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--plaintext", "--file", path, "--out", out}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fleet.ClusterEnv, "")
	data, err := os.ReadFile(filepath.Join(out, "lab.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := clustersecrets.Read(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.Cluster != "lab" || s.Flavor != "chalktest" {
		t.Errorf("the secrets of cluster %s of %s, want lab of chalktest", s.Cluster, s.Flavor)
	}
	if len(s.Materials) != len(secretstest.Declarations().Materials) || s.StoreVersion != 1 {
		t.Errorf("lab holds %d materials; store version %d", len(s.Materials), s.StoreVersion)
	}
	for _, want := range []string{
		"lab ca x509-ca, CN chalktest generated",
		"lab encryptionKey named-symmetric-key, 32 bytes generated",
	} {
		if !strings.Contains(strings.Join(strings.Fields(ta.stdout.String()), " "), want) {
			t.Errorf("stdout lacks %q:\n%s", want, ta.stdout)
		}
	}
	edge := filepath.Join(dir, "edge")
	os.Mkdir(edge, 0o755)
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--plaintext", "--file", path, "-c", "edge", "--out", edge}); err != nil {
		t.Fatal(err)
	}
	if want := "edge: the image edge-metal is not built yet; run chalkctl secrets sync --cluster edge once it is"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout lacks %q:\n%s", want, ta.stdout)
	}
}

// gen secrets without --cluster or $CHALKOSCLUSTER generates the secrets of the cluster files'
// only Cluster.
func TestGenSecretsOfTheOnlyCluster(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "chalktest", [][2]string{{"cp", "node-metal"}}})
	writeDeclarations(t, filepath.Join(dir, "images", "node-metal"), secretstest.Declarations())
	out := filepath.Join(dir, "out")
	os.Mkdir(out, 0o755)
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--plaintext", "--file", path, "--out", out}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "lab.json"))
	if err != nil {
		t.Fatal(err)
	}
	if s, err := clustersecrets.Read(data, nil); err != nil || s.Cluster != "lab" {
		t.Errorf("the secrets file: %v, of cluster %s, want lab", err, s.Cluster)
	}
}

// client new refuses a $CHALKOSCLUSTER that the cluster files do not declare, rather than issue
// a client file of the secrets' cluster.
func TestClientNewRefusesAnUndeclaredClusterEnv(t *testing.T) {
	ta := newTestApp(t)
	t.Setenv(fleet.ClusterEnv, "db")
	out := filepath.Join(ta.dir, "config")
	err := ta.run(context.Background(), []string{"client", "new", "--name", "alice", "--role", "reader", "--file", ta.fleetFile, "--secrets", filepath.Join(ta.dir, "secrets.json"), "--out", out})
	if want := "$CHALKOSCLUSTER names the cluster db, which the cluster files do not declare"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("client new with $CHALKOSCLUSTER=db = %v, want %q", err, want)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("client new wrote a client file")
	}
}

func TestGenSecretsWithoutFleetDocuments(t *testing.T) {
	ta := newTestApp(t)
	out := filepath.Join(t.TempDir(), "out")
	os.Mkdir(out, 0o755)
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--plaintext", "--out", out}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "the cluster files hold no Cluster lab; chalkctl secrets sync adds the materials its images declare") {
		t.Errorf("stdout = %q", ta.stdout)
	}
	data, _ := os.ReadFile(filepath.Join(out, "lab.json"))
	if s, err := clustersecrets.Read(data, nil); err != nil || len(s.Materials) != 0 {
		t.Errorf("the secrets file: %v, materials %d", err, len(s.Materials))
	}
}

// acmedbSecrets are the secrets of the acmedb cluster db-a, without materials.
func acmedbSecrets(t *testing.T) clustersecrets.Secrets {
	t.Helper()
	s, err := clustersecrets.Generate("db-a", "acmedb", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// writePlainSecrets writes s as the plaintext secrets file dir/secrets.json and returns its path.
func writePlainSecrets(t *testing.T, dir string, s clustersecrets.Secrets) string {
	t.Helper()
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "secrets.json")
	writeFile(t, path, string(data))
	return path
}

// TestSecretsSync generates the material an image declares that the secrets file lacks, says the
// store version it moved to, and leaves the file alone when nothing changes.
func TestSecretsSync(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"db-a", "acmedb", [][2]string{{"db", "acmedb-metal"}}})
	writeDeclarations(t, filepath.Join(dir, "images", "acmedb-metal"), acmedbDeclarations(false))
	s := acmedbSecrets(t)
	s.StoreVersion = 3
	secrets := writePlainSecrets(t, dir, s)
	args := []string{"secrets", "sync", "--file", path, "--secrets", secrets}
	if err := ta.run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"db-a  clusterToken  random, 32 bytes  generated", "secrets.json: store version 3 → 4"} {
		if !strings.Contains(ta.stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, ta.stdout)
		}
	}
	synced := readSecretsAt(t, secrets)
	if token := synced.Materials["clusterToken"]; token == nil || len(token.Current.Value) != 32 || synced.StoreVersion != 4 {
		t.Fatalf("after the sync: clusterToken %v, store version %d", token, synced.StoreVersion)
	}
	before, _ := os.Stat(secrets)
	prev, _ := os.ReadFile(secrets + ".prev")
	ta.stdout.Reset()
	if err := ta.run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "secrets.json: nothing to change") {
		t.Errorf("stdout = %q", ta.stdout)
	}
	after, _ := os.Stat(secrets)
	prevAfter, _ := os.ReadFile(secrets + ".prev")
	if !after.ModTime().Equal(before.ModTime()) || string(prev) != string(prevAfter) {
		t.Error("a sync that changed nothing wrote the secrets file")
	}
}

// readSecretsAt reads the plaintext secrets file at path.
func readSecretsAt(t *testing.T, path string) clustersecrets.Secrets {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := clustersecrets.Read(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSecretsSyncRefusesPoolsThatDeclareDifferently(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "acmedb", [][2]string{{"cp", "node-metal"}, {"gpu", "node-gpu"}}})
	writeDeclarations(t, filepath.Join(dir, "images", "node-metal"), acmedbDeclarations(false))
	writeDeclarations(t, filepath.Join(dir, "images", "node-gpu"), acmedbDeclarations(true))
	secrets := writePlainSecrets(t, dir, secretstest.Cluster(t, "other", time.Now()))
	err := ta.run(context.Background(), []string{"secrets", "sync", "--file", path, "--secrets", secrets})
	if err == nil || !strings.HasPrefix(err.Error(), "Cluster lab: the images of its pools declare different materials: cp node-metal sha256:") ||
		!strings.Contains(err.Error(), ", gpu node-gpu sha256:") || !strings.HasSuffix(err.Error(), "; every image of a cluster declares the same materials") {
		t.Errorf("err = %v", err)
	}
}

func TestSecretsPrune(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "chalktest", [][2]string{{"cp", "node-metal"}}})
	writeDeclarations(t, filepath.Join(dir, "images", "node-metal"), secretstest.Declarations())
	s := secretstest.Cluster(t, "lab", time.Now())
	s.Materials["oldToken"] = &clustersecrets.Material{Type: materials.Random, Current: clustersecrets.Value{Value: []byte("an old token")}, Orphaned: true}
	secrets := writePlainSecrets(t, dir, s)
	if err := ta.run(context.Background(), []string{"secrets", "prune", "--file", path, "--secrets", secrets}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "lab  oldToken  random  removed") {
		t.Errorf("stdout = %q", ta.stdout)
	}
	if pruned := readSecretsAt(t, secrets); pruned.Materials["oldToken"] != nil || len(pruned.Materials) != 6 {
		t.Error("the orphaned material was not removed, or another one was")
	}
}

// TestSecretsPruneKeepsWhatIsDeclaredAgain keeps a material marked orphaned that the cluster's
// images declare again, and the preflight asks for a sync until one clears the mark.
func TestSecretsPruneKeepsWhatIsDeclaredAgain(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"db-a", "acmedb", [][2]string{{"db", "acmedb-metal"}}})
	image := filepath.Join(dir, "images", "acmedb-metal")
	writeDeclarations(t, image, acmedbDeclarations(true))
	s := acmedbSecrets(t)
	secrets := writePlainSecrets(t, dir, s)
	args := func(cmd string) []string { return []string{"secrets", cmd, "--file", path, "--secrets", secrets} }
	if err := ta.run(context.Background(), args("sync")); err != nil {
		t.Fatal(err)
	}
	writeDeclarations(t, image, acmedbDeclarations(false))
	if err := ta.run(context.Background(), args("sync")); err != nil {
		t.Fatal(err)
	}
	writeDeclarations(t, image, acmedbDeclarations(true))
	synced := readSecretsAt(t, secrets)
	if m := synced.Materials["replicationCA"]; m == nil || !m.Orphaned {
		t.Fatalf("replicationCA after the second sync: %v", m)
	}
	if _, err := sdkmaterials.CheckDeclared(synced, "acmedb-metal", acmedbDeclarations(true)); err == nil || !strings.Contains(err.Error(), "replicationCA (x509-ca)") {
		t.Errorf("the preflight of a declared material marked orphaned: %v", err)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), args("prune")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stdout.String(), "declared again") {
		t.Errorf("stdout = %q", ta.stdout)
	}
	if m := readSecretsAt(t, secrets).Materials["replicationCA"]; m == nil || m.Orphaned {
		t.Errorf("the prune removed replicationCA or kept it orphaned: %v", m)
	}
}

func TestSecretsPruneRefusesAClusterWithoutItsImages(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "chalktest", [][2]string{{"cp", "node-metal"}}})
	secrets := writePlainSecrets(t, dir, secretstest.Cluster(t, "lab", time.Now()))
	err := ta.run(context.Background(), []string{"secrets", "prune", "--file", path, "--secrets", secrets})
	if err == nil || !strings.Contains(err.Error(), "the image node-metal is not built yet") {
		t.Errorf("err = %v", err)
	}
}

// TestSecretsSyncRefusesAnImageOfAnotherFlavor refuses a pool's image whose flavor is not its
// cluster's, and a flavored cluster's image without secrets.json.
func TestSecretsSyncRefusesAnImageOfAnotherFlavor(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "chalktest", [][2]string{{"cp", "node-metal"}}})
	image := filepath.Join(dir, "images", "node-metal")
	writeDeclarations(t, image, acmedbDeclarations(false))
	secrets := writePlainSecrets(t, dir, secretstest.Cluster(t, "lab", time.Now()))
	args := []string{"secrets", "sync", "--file", path, "--secrets", secrets}
	err := ta.run(context.Background(), args)
	want := "Cluster lab: the image node-metal of MachinePool cp carries the flavor acmedb, not chalktest; every image of a cluster carries the cluster's flavor"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
	writeDeclarations(t, image, secretstest.Declarations())
	if err := os.Remove(filepath.Join(image, materials.File)); err != nil {
		t.Fatal(err)
	}
	if err := ta.run(context.Background(), args); err == nil || !strings.Contains(err.Error(), "carries no secrets.json") {
		t.Errorf("an image of a flavored cluster without secrets.json: %v", err)
	}
}

// TestApplyStopsForAMissingMaterial refuses a delivery to a node whose image declares a material
// the secrets file lacks, naming chalkctl secrets sync, and delivers nothing.
func TestApplyStopsForAMissingMaterial(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, nil)
	data, _ := json.Marshal(acmedbDeclarations(false))
	sdktest.WriteContract(t, s, imagecontract.SecretsFile, string(data))
	addr := ta.startNode(t, s)
	err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr))
	want := "cluster lab: the image test-metal@abababababab declares materials the secrets file lacks:\n  clusterToken (random). Generate them with chalkctl secrets sync --cluster lab; nothing was delivered"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
	if got := ta.remotes("ApplyConfig"); len(got) != 0 {
		t.Errorf("the node was sent %d deliveries", len(got))
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "systemctl restart") {
			t.Errorf("the node ran %s", c)
		}
	}
}

// TestApplyWarnsOfChangedGenerationParameters warns of a material whose declaration changed
// since it was generated, and delivers all the same.
func TestApplyWarnsOfChangedGenerationParameters(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, nil)
	d := secretstest.Declarations()
	ca := d.Materials["ca"]
	ca.Subject = &materials.Subject{CommonName: "chalktest-ca"}
	d.Materials["ca"] = ca
	data, _ := json.Marshal(d)
	sdktest.WriteContract(t, s, imagecontract.SecretsFile, string(data))
	writeFile(t, filepath.Join(ta.dir, "images", "test-metal", materials.File), string(data))
	addr := ta.startNode(t, s)
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	if want := "chalkctl: warning: cluster lab: material ca: generation parameters changed; rotate to adopt them"; !strings.Contains(ta.stderr.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, ta.stderr)
	}
	if got := ta.remotes("ApplyConfig"); len(got) == 0 {
		t.Error("the node was sent no delivery")
	}
}

// TestEveryWriteMovesTheStoreVersion moves the store version on with each write of a rotation.
func TestEveryWriteMovesTheStoreVersion(t *testing.T) {
	ta := newTestApp(t)
	file, err := ta.openSecrets(context.Background(), flavor.SecretsFlags{Path: filepath.Join(ta.dir, "secrets.json")}, changeFlags{})
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	store := &fileStore{a: ta.app, file: file}
	before := file.secrets.StoreVersion
	for i := 1; i <= 2; i++ {
		if err := store.update(context.Background(), sdkrotation.TransitionNone, func(s *clustersecrets.Secrets) error {
			if s.Rotation == nil {
				return s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, secretstest.Declarations(), time.Now())
			}
			return s.RecordApplied(time.Now())
		}); err != nil {
			t.Fatal(err)
		}
		if got := readSecretsAt(t, filepath.Join(ta.dir, "secrets.json")).StoreVersion; got != before+uint64(i) {
			t.Errorf("write %d: store version %d, want %d", i, got, before+uint64(i))
		}
	}
}

// TestSecretsSyncAcceptsPoolsThatDeclareAlike reads two pools' images whose secrets.json differ
// in key order and whitespace alone as declaring the same materials.
func TestSecretsSyncAcceptsPoolsThatDeclareAlike(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"db-a", "acmedb", [][2]string{{"cp", "node-metal"}, {"gpu", "node-gpu"}}})
	writeDeclarations(t, filepath.Join(dir, "images", "node-metal"), acmedbDeclarations(false))
	gpu := filepath.Join(dir, "images", "node-gpu")
	writeDeclarations(t, gpu, acmedbDeclarations(false))
	writeFile(t, filepath.Join(gpu, materials.File), `{
  "materials": {"clusterToken": {"bytes": 32, "type": "random"}},
  "flavor": "acmedb",
  "apiVersion": "`+materials.APIVersion+`"
}`)
	secrets := writePlainSecrets(t, dir, acmedbSecrets(t))
	if err := ta.run(context.Background(), []string{"secrets", "sync", "--file", path, "--secrets", secrets}); err != nil {
		t.Fatal(err)
	}
	if m := readSecretsAt(t, secrets).Materials["clusterToken"]; m == nil {
		t.Error("the sync generated no clusterToken")
	}
}

// TestSecretsSyncRefusesAnEmptySecretsJSON refuses a flavored image whose secrets.json is empty,
// which declares nothing only by mistake, and marks nothing orphaned.
func TestSecretsSyncRefusesAnEmptySecretsJSON(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "chalktest", [][2]string{{"cp", "node-metal"}}})
	image := filepath.Join(dir, "images", "node-metal")
	writeDeclarations(t, image, secretstest.Declarations())
	writeFile(t, filepath.Join(image, materials.File), "")
	secrets := writePlainSecrets(t, dir, secretstest.Cluster(t, "lab", time.Now()))
	for _, cmd := range []string{"sync", "prune"} {
		err := ta.run(context.Background(), []string{"secrets", cmd, "--file", path, "--secrets", secrets})
		if err == nil || !strings.HasPrefix(err.Error(), "Cluster lab: the image node-metal: ") {
			t.Errorf("secrets %s with an empty secrets.json: %v", cmd, err)
		}
	}
	for name, m := range readSecretsAt(t, secrets).Materials {
		if m.Orphaned {
			t.Errorf("%s is marked orphaned", name)
		}
	}
}

// TestSecretsPruneRefusesAFlavorChange refuses to prune a cluster the secrets file holds with
// another flavor than the cluster files, whose images' declarations are not the file's, and
// removes nothing.
func TestSecretsPruneRefusesAFlavorChange(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "acmedb", [][2]string{{"db", "acmedb-metal"}}})
	writeDeclarations(t, filepath.Join(dir, "images", "acmedb-metal"), acmedbDeclarations(false))
	s := secretstest.Cluster(t, "lab", time.Now())
	s.Materials["oldToken"] = &clustersecrets.Material{Type: materials.Random, Current: clustersecrets.Value{Value: []byte("an old token")}, Orphaned: true}
	secrets := writePlainSecrets(t, dir, s)
	for _, cmd := range []string{"sync", "prune"} {
		err := ta.run(context.Background(), []string{"secrets", cmd, "--file", path, "--secrets", secrets})
		want := "cluster lab: the secrets file holds it as a cluster of the flavor chalktest and the documents as one of the flavor acmedb; a cluster keeps its flavor"
		if err == nil || err.Error() != want {
			t.Errorf("secrets %s: err = %v, want %q", cmd, err, want)
		}
	}
	if readSecretsAt(t, secrets).Materials["oldToken"] == nil {
		t.Error("the prune removed oldToken")
	}
}

// TestCheckDeclaredRefusesAnEmptySecretsJSON refuses to deliver an image whose secrets.json is
// there but empty, as secrets sync does, and delivers one without secrets.json.
func TestCheckDeclaredRefusesAnEmptySecretsJSON(t *testing.T) {
	ta := newTestApp(t)
	c := &cluster{name: "lab"}
	ta.app.declaredWarned = &warnedOnce{}
	if err := ta.app.checkDeclared(c, &ta.secrets, "test-metal", sdk.Contract{Secrets: []byte{}}); err == nil || !strings.HasPrefix(err.Error(), "the image test-metal: parse secrets.json: ") {
		t.Errorf("an empty secrets.json: %v", err)
	}
	if err := ta.app.checkDeclared(c, &ta.secrets, "test-metal", sdk.Contract{}); err != nil {
		t.Errorf("an image without secrets.json: %v", err)
	}
}

// TestSecretsPruneRefusesAClusterWithoutPools refuses to prune a cluster no MachinePool
// names: no image says what it declares, so every orphaned material would go.
func TestSecretsPruneRefusesAClusterWithoutPools(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	path := syncFleet(t, dir, syncCluster{"lab", "chalktest", nil})
	s := secretstest.Cluster(t, "lab", time.Now())
	s.Materials["oldToken"] = &clustersecrets.Material{Type: materials.Random, Current: clustersecrets.Value{Value: []byte("an old token")}, Orphaned: true}
	secrets := writePlainSecrets(t, dir, s)
	err := ta.run(context.Background(), []string{"secrets", "prune", "--file", path, "--secrets", secrets})
	if err == nil || !strings.Contains(err.Error(), "Cluster lab: no MachinePool names an image of it") {
		t.Errorf("err = %v", err)
	}
	if readSecretsAt(t, secrets).Materials["oldToken"] == nil {
		t.Error("the prune removed oldToken")
	}
}

// TestCheckDeclaredWarnsOnceFromParallelDeliveries runs the preflight of one image from
// deliveries side by side, as an unordered config apply does: each warning is given once.
func TestCheckDeclaredWarnsOnceFromParallelDeliveries(t *testing.T) {
	ta := newTestApp(t)
	d := secretstest.Declarations()
	ca := d.Materials["ca"]
	ca.Lifetime = "20y"
	d.Materials["ca"] = ca
	data, _ := json.Marshal(d)
	ct := sdk.Contract{Secrets: data}
	c := &cluster{name: "lab"}
	ta.app.declaredWarned = &warnedOnce{} // as each command's
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := ta.app.checkDeclared(c, &ta.secrets, "test-metal", ct); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := strings.Count(ta.stderr.String(), "generation parameters changed"); n != 1 {
		t.Errorf("%d warnings, want 1:\n%s", n, ta.stderr)
	}
}
