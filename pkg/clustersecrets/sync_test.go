package clustersecrets

import (
	"encoding/json"
	"github.com/trevex/chalkos/pkg/pki"
	"slices"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/materials"
)

// acmeDeclarations are a third party's: a replication CA and a cluster token.
func acmeDeclarations() *materials.Declarations {
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Flavor:     "acmedb",
		Materials: map[string]materials.Material{
			"replicationCA": {Type: materials.X509CA, Subject: &materials.Subject{CommonName: "acmedb replication"}, Algorithm: "ecdsa-p256", Lifetime: "5y"},
			"clusterToken":  {Type: materials.Random, Bytes: 32},
		},
	}
}

// what lists the changes as "<cluster> <material> <what>".
func what(changes []Change) []string {
	var out []string
	for _, c := range changes {
		out = append(out, strings.Join(slices.DeleteFunc([]string{c.Cluster, c.Material, c.What}, func(s string) bool { return s == "" }), " "))
	}
	return out
}

func TestSyncAddsClustersAndMaterials(t *testing.T) {
	s := generate(t)
	changes, err := s.Sync([]ClusterDeclarations{
		{Name: "db-a", Flavor: "acmedb", Declarations: acmeDeclarations()},
		{Name: "lab", Flavor: "kubernetes", Declarations: kubernetesDeclarations()},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"db-a nodeCA generated", "db-a clusterToken generated", "db-a replicationCA generated"}
	if !slices.Equal(what(changes), want) {
		t.Errorf("changes %v, want %v", what(changes), want)
	}
	if changes[0] != (Change{Cluster: "db-a", Material: "nodeCA", Type: "x509-ca", Description: "x509-ca", What: "generated"}) {
		t.Errorf("the node CA's change is %+v", changes[0])
	}
	if changes[1].Description != "random, 32 bytes" || changes[2].Description != "x509-ca, CN acmedb replication" {
		t.Errorf("descriptions %q and %q", changes[1].Description, changes[2].Description)
	}
	c := s.Clusters["db-a"]
	if c.Flavor != "acmedb" || pki.ValidateNodeCA(c.NodeCA.Current.CertKey(), s.OSCA.Certificate) != nil {
		t.Errorf("db-a is of %q with another node CA", c.Flavor)
	}
	token := c.Materials["clusterToken"]
	if len(token.Current.Value) != 32 || token.Declaration != acmeDeclarations().Materials["clusterToken"].Digest() {
		t.Errorf("clusterToken = %v, declared %s", token, token.Declaration)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if !AnyChanged(changes) {
		t.Error("the changes changed nothing")
	}
	again, err := s.Sync([]ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: acmeDeclarations()}}, now)
	if err != nil || len(again) != 0 {
		t.Errorf("a second sync: %v, %v", what(again), err)
	}
}

func TestSyncOrphansAndDeclaresAgain(t *testing.T) {
	s := generate(t)
	if _, err := s.Sync([]ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: acmeDeclarations()}}, now); err != nil {
		t.Fatal(err)
	}
	token := s.Clusters["db-a"].Materials["clusterToken"].Current
	without := acmeDeclarations()
	delete(without.Materials, "clusterToken")
	changes, err := s.Sync([]ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: without}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"db-a clusterToken orphaned"}; !slices.Equal(what(changes), want) {
		t.Errorf("changes %v, want %v", what(changes), want)
	}
	if !s.Clusters["db-a"].Materials["clusterToken"].Orphaned {
		t.Error("clusterToken is not orphaned")
	}
	changes, err = s.Sync([]ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: acmeDeclarations()}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"db-a clusterToken declared again"}; !slices.Equal(what(changes), want) {
		t.Errorf("changes %v, want %v", what(changes), want)
	}
	m := s.Clusters["db-a"].Materials["clusterToken"]
	if m.Orphaned || string(m.Current.Value) != string(token.Value) {
		t.Error("declared again, clusterToken is orphaned or has a new value")
	}
}

func TestSyncReportsChangedGenerationParameters(t *testing.T) {
	s := generate(t)
	before := s.Clusters["lab"].Materials["ca"]
	changed := kubernetesDeclarations()
	ca := changed.Materials["ca"]
	ca.Subject = &materials.Subject{CommonName: "kubernetes-ca"}
	changed.Materials["ca"] = ca
	changes, err := s.Sync([]ClusterDeclarations{{Name: "lab", Flavor: "kubernetes", Declarations: changed}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"lab ca rotate to adopt"}; !slices.Equal(what(changes), want) {
		t.Fatalf("changes %v, want %v", what(changes), want)
	}
	if !strings.HasPrefix(changes[0].Detail, "generation parameters changed (declaration sha256:") {
		t.Errorf("detail %q", changes[0].Detail)
	}
	after := s.Clusters["lab"].Materials["ca"]
	if after.Current.Certificate != before.Current.Certificate || after.Declaration != before.Declaration {
		t.Error("the sync changed the CA or its declaration")
	}
	if AnyChanged(changes) {
		t.Error("a rotation to adopt counts as a change of the file")
	}
	if adopt := s.Adopt("lab", changed); len(adopt) != 1 || adopt[0].Material != "ca" {
		t.Errorf("Adopt = %v", adopt)
	}
}

func TestSyncRefusesAChangedType(t *testing.T) {
	s := generate(t)
	before, _ := json.Marshal(s)
	changed := kubernetesDeclarations()
	changed.Materials["ca"] = materials.Material{Type: materials.SigningKey, Algorithm: "ed25519"}
	_, err := s.Sync([]ClusterDeclarations{
		{Name: "db-a", Flavor: "acmedb", Declarations: acmeDeclarations()},
		{Name: "lab", Flavor: "kubernetes", Declarations: changed},
	}, now)
	want := "cluster lab: material ca is x509-ca in the secrets file and signing-key in the image's declarations; a material keeps its type, so declare a new name"
	if err == nil || err.Error() != want {
		t.Errorf("Sync = %v, want %q", err, want)
	}
	if after, _ := json.Marshal(s); string(after) != string(before) {
		t.Error("a refused sync changed the file")
	}
}

// TestSyncRefusesAnInvalidFile refuses declarations that decode but generate a file ReadJSON
// rejects, such as a Kubernetes encryption key of 16 bytes, and changes nothing.
func TestSyncRefusesAnInvalidFile(t *testing.T) {
	s := generate(t)
	before, _ := json.Marshal(s)
	short := kubernetesDeclarations()
	short.Materials["encryptionKey"] = materials.Material{Type: materials.NamedSymmetricKey, Bytes: 16, NameTemplate: "chalkos-{time}"}
	_, err := s.Sync([]ClusterDeclarations{{Name: "k8s-b", Flavor: "kubernetes", Declarations: short}}, now)
	if err == nil || !strings.Contains(err.Error(), "encryptionKey") {
		t.Errorf("Sync = %v, want an error naming encryptionKey", err)
	}
	if after, _ := json.Marshal(s); string(after) != string(before) {
		t.Error("a refused sync changed the file")
	}
}

func TestSyncWithoutDeclarations(t *testing.T) {
	s := generate(t)
	before, _ := json.Marshal(s.Clusters["lab"])
	changes, err := s.Sync([]ClusterDeclarations{{Name: "lab", Flavor: "kubernetes"}, {Name: "edge", Flavor: "router"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"edge nodeCA generated", "edge declarations not read", "lab declarations not read"}; !slices.Equal(what(changes), want) {
		t.Errorf("changes %v, want %v", what(changes), want)
	}
	if after, _ := json.Marshal(s.Clusters["lab"]); string(after) != string(before) {
		t.Error("a sync without declarations changed lab")
	}
	if _, err := s.Sync([]ClusterDeclarations{{Name: "edge", Flavor: "kubernetes"}}, now); err == nil {
		t.Error("a cluster changed its flavor")
	}
}

func TestPrune(t *testing.T) {
	s := generate(t)
	s.Clusters["lab"].Materials["oldToken"] = &Material{Type: "random", Current: Value{Value: []byte("old")}, Orphaned: true}
	changes := s.Prune("lab", kubernetesDeclarations())
	if len(changes) != 1 || changes[0] != (Change{Cluster: "lab", Material: "oldToken", Type: "random", Description: "random", What: "removed"}) {
		t.Errorf("Prune = %+v", changes)
	}
	if _, ok := s.Clusters["lab"].Materials["oldToken"]; ok || len(s.Clusters["lab"].Materials) != 6 {
		t.Errorf("after the prune: %d materials", len(s.Clusters["lab"].Materials))
	}
	if changes := s.Prune("lab", kubernetesDeclarations()); len(changes) != 0 {
		t.Errorf("a second prune: %v", changes)
	}
}

func TestMissing(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("db-a", "acmedb", now); err != nil {
		t.Fatal(err)
	}
	missing := s.Missing("db-a", acmeDeclarations())
	if want := []string{"db-a clusterToken missing", "db-a replicationCA missing"}; !slices.Equal(what(missing), want) {
		t.Errorf("Missing = %v, want %v", what(missing), want)
	}
	if missing[0].Type != "random" || missing[0].Description != "random, 32 bytes" || missing[1].Description != "x509-ca, CN acmedb replication" {
		t.Errorf("Missing = %+v", missing)
	}
	if missing := s.Missing("lab", kubernetesDeclarations()); len(missing) != 0 {
		t.Errorf("Missing of lab = %v", missing)
	}
	if missing := s.Missing("nope", acmeDeclarations()); len(missing) != 2 {
		t.Errorf("Missing of a cluster the file lacks = %v", missing)
	}
}

// TestMissingReportsAnotherType reports a material the file holds as another type than the
// declared one apart from a missing one: a sync cannot fix it.
func TestMissingReportsAnotherType(t *testing.T) {
	s := generate(t)
	if _, err := s.Sync([]ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: acmeDeclarations()}}, now); err != nil {
		t.Fatal(err)
	}
	d := acmeDeclarations()
	d.Materials["clusterToken"] = materials.Material{Type: materials.SigningKey, Algorithm: "ed25519"}
	missing := s.Missing("db-a", d)
	if want := []string{"db-a clusterToken of another type"}; !slices.Equal(what(missing), want) {
		t.Fatalf("Missing = %v, want %v", what(missing), want)
	}
	if missing[0].Type != "signing-key" || missing[0].Detail != "random in the secrets file" || missing[0].Changed() {
		t.Errorf("Missing = %+v", missing[0])
	}
}

// TestPruneKeepsWhatIsDeclaredAgain keeps a material marked orphaned that the declarations declare
// again, clearing the mark, and Missing names it until a sync does.
func TestPruneKeepsWhatIsDeclaredAgain(t *testing.T) {
	s := generate(t)
	if _, err := s.Sync([]ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: acmeDeclarations()}}, now); err != nil {
		t.Fatal(err)
	}
	without := acmeDeclarations()
	delete(without.Materials, "clusterToken")
	if _, err := s.Sync([]ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: without}}, now); err != nil {
		t.Fatal(err)
	}
	if missing := s.Missing("db-a", acmeDeclarations()); len(missing) != 1 || missing[0].Material != "clusterToken" {
		t.Errorf("Missing of a declared material marked orphaned = %v", what(missing))
	}
	changes := s.Prune("db-a", acmeDeclarations())
	if want := []string{"db-a clusterToken declared again"}; !slices.Equal(what(changes), want) {
		t.Errorf("Prune = %v, want %v", what(changes), want)
	}
	if m := s.Clusters["db-a"].Materials["clusterToken"]; m == nil || m.Orphaned {
		t.Errorf("clusterToken after the prune: %v", m)
	}
}
