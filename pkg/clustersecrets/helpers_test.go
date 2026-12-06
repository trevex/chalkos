package clustersecrets

import (
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

var now = time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

// testDeclarations are the materials of a chalktest cluster, as secretstest.Declarations declares
// them: four CAs of the group cas, a signing key and a named symmetric key.
func testDeclarations() *materials.Declarations {
	ca := func(commonName string) materials.Material {
		return materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: commonName}, Algorithm: "ecdsa-p256", Lifetime: "10y", Group: "cas"}
	}
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Flavor:     "chalktest",
		Materials: map[string]materials.Material{
			"ca":            ca("chalktest"),
			"proxyCA":       ca("chalktest-proxy"),
			"storeCA":       ca("chalktest-store"),
			"servingCA":     ca("chalktest-serving"),
			"tokenKey":      {Type: materials.SigningKey, Algorithm: "ecdsa-p256"},
			"encryptionKey": {Type: materials.NamedSymmetricKey, Bytes: 32, NameTemplate: "chalkos-{time}"},
		},
	}
}

// addDeclared adds the cluster of the flavor to the secrets with a value of every declared
// material, generated at now.
func addDeclared(t testing.TB, s *Secrets, cluster, flavor string, d *materials.Declarations) {
	t.Helper()
	if err := s.AddCluster(cluster, flavor, now); err != nil {
		t.Fatal(err)
	}
	c := s.Clusters[cluster]
	c.Materials = map[string]*Material{}
	for name, m := range d.Materials {
		v, err := GenerateValue(m, now)
		if err != nil {
			t.Fatal(err)
		}
		c.Materials[name] = &Material{Type: m.Type, Current: v, Declaration: m.Digest()}
	}
}

// generate is a secrets file with the chalktest cluster lab.
func generate(t testing.TB) Secrets {
	t.Helper()
	s, err := Generate(now)
	if err != nil {
		t.Fatal(err)
	}
	addDeclared(t, &s, "lab", "chalktest", testDeclarations())
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// labMaterial is the material of the cluster lab with the name.
func labMaterial(s Secrets, name string) *Material {
	return s.Clusters["lab"].Materials[name]
}

// labNodeCA is the node CA of the cluster lab.
func labNodeCA(t testing.TB, s Secrets) pki.CertKey {
	t.Helper()
	ca, err := s.NodeCAOf("lab")
	if err != nil {
		t.Fatal(err)
	}
	return ca
}
