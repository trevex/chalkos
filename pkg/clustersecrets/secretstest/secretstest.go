// Package secretstest builds secrets files for tests: a fleet's core material with a Kubernetes
// cluster whose materials are those the Kubernetes images declare, and the materials a node of it
// receives.
package secretstest

import (
	"testing"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkmaterials "github.com/trevex/chalkos/pkg/sdk/materials"
)

// KubernetesDeclarations are the Kubernetes images' secrets.json, as modules/node/kubernetes
// declares it; TestKubernetesDeclarationsMatchTheImage compares them with a built image's.
func KubernetesDeclarations() *materials.Declarations {
	ca := func(commonName string) materials.Material {
		return materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: commonName}, Algorithm: "ecdsa-p256", Lifetime: "10y", Group: "cas"}
	}
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Flavor:     "kubernetes",
		Materials: map[string]materials.Material{
			"ca":                ca("kubernetes"),
			"frontProxyCA":      ca("front-proxy-ca"),
			"etcdCA":            ca("etcd-ca"),
			"kubeletServingCA":  ca("kubelet-serving-ca"),
			"serviceAccountKey": {Type: materials.SigningKey, Algorithm: "ecdsa-p256"},
			"encryptionKey":     {Type: materials.NamedSymmetricKey, Bytes: 32, NameTemplate: "chalkos-{time}"},
		},
		Leaves: map[string]materials.LeafSpec{
			"kubeletClient": {
				From:     "ca",
				Subject:  materials.Subject{CommonName: "'system:node:' + node.name", Organizations: []string{"system:nodes"}},
				Usages:   []string{"client"},
				Lifetime: "1y",
			},
		},
		Shares: []materials.Share{
			{To: "role.coordinator", Key: []string{"ca", "frontProxyCA", "etcdCA", "kubeletServingCA", "serviceAccountKey", "encryptionKey", materials.NodeCA}},
			{To: "!role.coordinator", Trust: []string{"ca", "kubeletServingCA"}, Leaves: []string{"kubeletClient"}},
		},
	}
}

// Kubernetes is a secrets file with a Kubernetes cluster of the name, its node CA and its six
// materials as the Kubernetes images declare them, generated at now.
func Kubernetes(t testing.TB, cluster string, now time.Time) clustersecrets.Secrets {
	t.Helper()
	s, err := clustersecrets.Generate(now)
	if err != nil {
		t.Fatal(err)
	}
	AddKubernetes(t, &s, cluster, now)
	return s
}

// AddKubernetes adds a Kubernetes cluster of the name to the secrets, with its materials
// generated at now.
func AddKubernetes(t testing.TB, s *clustersecrets.Secrets, cluster string, now time.Time) {
	t.Helper()
	if _, err := s.Sync([]clustersecrets.ClusterDeclarations{{Name: cluster, Flavor: "kubernetes", Declarations: KubernetesDeclarations()}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

// KubernetesSecrets are the Kubernetes view of a cluster's materials generated at now, as a
// Kubernetes share is cut from.
func KubernetesSecrets(t testing.TB, now time.Time) *clustersecrets.KubernetesSecrets {
	t.Helper()
	k, err := Kubernetes(t, "test", now).KubernetesOf("test")
	if err != nil {
		t.Fatal(err)
	}
	return &k
}

// KubernetesMaterials are the materials a node of the kind and name receives, cut at now as the
// Kubernetes images' shares give them from the Kubernetes view k and the node CA.
func KubernetesMaterials(t testing.TB, k clustersecrets.KubernetesSecrets, nodeCA pki.CertKey, kind, node string, now time.Time) *nodev1.Materials {
	t.Helper()
	s := clustersecrets.Secrets{Clusters: map[string]*clustersecrets.Cluster{"lab": {Flavor: "kubernetes"}}}
	s.SetNodeCA("lab", nodeCA)
	if err := s.SetKubernetes("lab", k); err != nil {
		t.Fatal(err)
	}
	n := sdkmaterials.Node{Name: node, Role: sdkflavor.Role{Names: []string{kind}}}
	if kind == "controlplane" {
		n.Role.Coordinator = true
	}
	ms, err := sdkmaterials.Cut(s, "lab", KubernetesDeclarations(), n, now)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// NodeCA is the node CA of the secrets' cluster: the one cluster they hold, or lab.
func NodeCA(t testing.TB, s clustersecrets.Secrets) pki.CertKey {
	t.Helper()
	cluster := "lab"
	if names := s.ClusterNames(); len(names) == 1 {
		cluster = names[0]
	}
	ca, err := s.NodeCAOf(cluster)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}
