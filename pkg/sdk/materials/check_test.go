package materials_test

import (
	"slices"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
)

func acmedb() *materials.Declarations {
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Flavor:     "acmedb",
		Materials: map[string]materials.Material{
			"replicationCA": {Type: materials.X509CA, Subject: &materials.Subject{CommonName: "acmedb replication"}, Algorithm: "ecdsa-p256", Lifetime: "5y"},
			"clusterToken":  {Type: materials.Random, Bytes: 32},
		},
	}
}

func TestCheckDeclaredRefusesMissingMaterials(t *testing.T) {
	s := secretstest.Cluster(t, "lab", time.Now())
	if err := s.AddCluster("db-a", "acmedb", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, err := sdkmaterials.CheckDeclared(s, "db-a", "acmedb-metal@9f86d081884c", acmedb())
	want := "cluster db-a: the image acmedb-metal@9f86d081884c declares materials the secrets file lacks:\n" +
		"  clusterToken (random), replicationCA (x509-ca). Generate them with chalkctl secrets sync --cluster db-a; nothing was delivered"
	if err == nil || err.Error() != want {
		t.Errorf("CheckDeclared = %v, want %q", err, want)
	}
	if _, err := s.Sync([]clustersecrets.ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: acmedb()}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if warnings, err := sdkmaterials.CheckDeclared(s, "db-a", "acmedb-metal@9f86d081884c", acmedb()); err != nil || len(warnings) != 0 {
		t.Errorf("after the sync: %v, %v", warnings, err)
	}
	if warnings, err := sdkmaterials.CheckDeclared(s, "lab", "worker-metal@0123456789ab", nil); err != nil || warnings != nil {
		t.Errorf("an image without declarations: %v, %v", warnings, err)
	}
}

func TestCheckDeclaredWarnsOfChangedGenerationParameters(t *testing.T) {
	s := secretstest.Cluster(t, "lab", time.Now())
	d := secretstest.Declarations()
	ca := d.Materials["ca"]
	ca.Lifetime = "20y"
	d.Materials["ca"] = ca
	warnings, err := sdkmaterials.CheckDeclared(s, "lab", "worker-metal@0123456789ab", d)
	if want := []string{"cluster lab: material ca: generation parameters changed; rotate to adopt them"}; err != nil || !slices.Equal(warnings, want) {
		t.Errorf("CheckDeclared = %q, %v, want %q", warnings, err, want)
	}
}

func TestCheckDeclaredRefusesAnotherType(t *testing.T) {
	s := secretstest.Cluster(t, "lab", time.Now())
	if _, err := s.Sync([]clustersecrets.ClusterDeclarations{{Name: "db-a", Flavor: "acmedb", Declarations: acmedb()}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	d := acmedb()
	d.Materials["clusterToken"] = materials.Material{Type: materials.SigningKey, Algorithm: "ed25519"}
	_, err := sdkmaterials.CheckDeclared(s, "db-a", "acmedb-metal@9f86d081884c", d)
	want := "cluster db-a: the image acmedb-metal@9f86d081884c declares materials the secrets file holds as another type:\n" +
		"  clusterToken (signing-key; random in the secrets file). A material keeps its type, so declare a new name; nothing was delivered"
	if err == nil || err.Error() != want {
		t.Errorf("CheckDeclared = %v, want %q", err, want)
	}
}
