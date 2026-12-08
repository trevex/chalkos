// Package secretstest builds secrets files for tests: those of a cluster of the chalktest flavor
// whose materials are those Declarations declares.
package secretstest

import (
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Flavor is the flavor of the clusters Cluster makes.
const Flavor = "chalktest"

// Declarations are the materials of a chalktest cluster: four CAs of the group cas, a signing key
// and a named symmetric key, a client leaf of the CA ca, and shares that give a coordinator every
// key and the node issuer, and another node the trust of two CAs and its leaf.
func Declarations() *materials.Declarations {
	ca := func(commonName string) materials.Material {
		return materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: commonName}, Algorithm: "ecdsa-p256", Lifetime: "10y", Group: "cas"}
	}
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Flavor:     Flavor,
		Materials: map[string]materials.Material{
			"ca":            ca("chalktest"),
			"proxyCA":       ca("chalktest-proxy"),
			"storeCA":       ca("chalktest-store"),
			"servingCA":     ca("chalktest-serving"),
			"tokenKey":      {Type: materials.SigningKey, Algorithm: "ecdsa-p256"},
			"encryptionKey": {Type: materials.NamedSymmetricKey, Bytes: 32, NameTemplate: "chalkos-{time}"},
		},
		Leaves: map[string]materials.LeafSpec{
			"client": {
				From:     "ca",
				Subject:  materials.Subject{CommonName: "'node:' + node.name", Organizations: []string{"nodes"}},
				Usages:   []string{"client"},
				Lifetime: "1y",
			},
		},
		Shares: []materials.Share{
			{To: "role.coordinator", Key: []string{"ca", "proxyCA", "storeCA", "servingCA", "tokenKey", "encryptionKey", materials.NodeIssuer}},
			{To: "!role.coordinator", Trust: []string{"ca", "servingCA"}, Leaves: []string{"client"}},
		},
	}
}

// Cluster is the secrets of a chalktest cluster of the name, with its node issuer and its six
// materials as Declarations declares them, generated at now.
func Cluster(t testing.TB, cluster string, now time.Time) clustersecrets.Secrets {
	t.Helper()
	s, err := clustersecrets.Generate(cluster, Flavor, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sync(Declarations(), now); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// NodeIssuer is the node issuer of the secrets, with its key.
func NodeIssuer(t testing.TB, s clustersecrets.Secrets) pki.CertKey {
	t.Helper()
	return s.NodeIssuer.Current.CertKey()
}
