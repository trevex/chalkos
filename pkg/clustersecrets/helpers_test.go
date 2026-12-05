package clustersecrets

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

var now = time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

// kubernetesDeclarations are the Kubernetes flavor's materials as its images declare them.
func kubernetesDeclarations() *materials.Declarations {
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

// generate is a secrets file with the Kubernetes cluster lab.
func generate(t testing.TB) Secrets {
	t.Helper()
	s, err := Generate(now)
	if err != nil {
		t.Fatal(err)
	}
	addDeclared(t, &s, "lab", "kubernetes", kubernetesDeclarations())
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// kube is the Kubernetes view of the cluster lab.
func kube(t testing.TB, s Secrets) KubernetesSecrets {
	t.Helper()
	k, err := s.KubernetesOf("lab")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// editKube changes the Kubernetes view of the cluster lab.
func editKube(t testing.TB, s *Secrets, edit func(k *KubernetesSecrets)) {
	t.Helper()
	k := kube(t, *s)
	edit(&k)
	if err := s.setKubernetes("lab", k); err != nil {
		t.Fatal(err)
	}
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

// setKubernetes writes the view back into the cluster's materials, as secretstest.SetKubernetes
// does for the tests outside this package.
func (s *Secrets) setKubernetes(cluster string, k KubernetesSecrets) error {
	if _, err := s.ClusterOf(cluster); err != nil {
		return err
	}
	s.own()
	c := s.Clusters[cluster]
	if c.Materials == nil {
		c.Materials = map[string]*Material{}
	}
	set := func(name string, current Value, accepted []Value) {
		m := c.Materials[name]
		if m == nil {
			m = &Material{Type: kubernetesMaterials[name]}
			c.Materials[name] = m
		}
		m.Current, m.Accepted = current, accepted
	}
	for _, slot := range k.caSlots() {
		var accepted []Value
		for _, a := range *slot.accepted {
			accepted = append(accepted, Value{Certificate: a})
		}
		set(slot.field, Value{Certificate: slot.ca.Certificate, Key: slot.ca.Key}, accepted)
	}
	var accepted []Value
	for _, a := range k.Accepted.ServiceAccountKeys {
		accepted = append(accepted, Value{PublicKey: a})
	}
	set(materialServiceAccountKey, Value{Key: k.ServiceAccountKey}, accepted)
	accepted = nil
	for _, a := range k.Accepted.EncryptionKeys {
		accepted = append(accepted, Value{Name: a.Name, Key: base64.StdEncoding.EncodeToString(a.Key)})
	}
	set(materialEncryptionKey, Value{Name: k.EncryptionKeyName, Key: base64.StdEncoding.EncodeToString(k.EncryptionKey)}, accepted)
	return nil
}
