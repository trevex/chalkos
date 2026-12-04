package clustersecrets

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/pki"
)

func TestKubernetesOfACluster(t *testing.T) {
	s := generate(t)
	k := kube(t, s)
	for name, ca := range map[string]pki.CertKey{"ca": k.CA, "frontProxyCA": k.FrontProxyCA, "etcdCA": k.EtcdCA, "kubeletServingCA": k.KubeletServingCA} {
		cert, _, err := ca.Parse()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !cert.IsCA || cert.NotAfter.Sub(cert.NotBefore) < pki.CAValidity {
			t.Errorf("%s: IsCA %v, valid %v", name, cert.IsCA, cert.NotAfter.Sub(cert.NotBefore))
		}
	}
	if _, err := pki.ParseECKey(k.ServiceAccountKey); err != nil {
		t.Errorf("service account key: %v", err)
	}
	if len(k.EncryptionKey) != EncryptionKeySize || !strings.HasPrefix(k.EncryptionKeyName, "chalkos-") {
		t.Errorf("encryption key %s has %d bytes", k.EncryptionKeyName, len(k.EncryptionKey))
	}
}

// TestKubernetesViewRoundTrip reads a cluster's materials, accepted values of each kind among
// them, as the Kubernetes view and writes the view back without a change.
func TestKubernetesViewRoundTrip(t *testing.T) {
	s := generate(t)
	other := generate(t)
	ok := kube(t, other)
	sa, err := pki.ServiceAccountPublicKey(ok.ServiceAccountKey)
	if err != nil {
		t.Fatal(err)
	}
	editKube(t, &s, func(k *KubernetesSecrets) {
		k.Accepted = KubernetesAccepted{
			CA: []string{ok.CA.Certificate}, FrontProxyCA: []string{ok.FrontProxyCA.Certificate},
			EtcdCA: []string{ok.EtcdCA.Certificate}, KubeletServingCA: []string{ok.KubeletServingCA.Certificate},
			ServiceAccountKeys: []string{sa}, EncryptionKeys: []EncryptionKey{{Name: "old", Key: ok.EncryptionKey}},
		}
	})
	before, err := json.Marshal(s.Clusters["lab"].Materials)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range s.Clusters["lab"].Materials {
		if m.Declaration == "" || len(m.Accepted) != 1 {
			t.Fatalf("material %v lost its declaration or holds %d accepted values", m, len(m.Accepted))
		}
	}
	k := kube(t, s)
	if k.Accepted.EtcdCA[0] != ok.EtcdCA.Certificate || k.Accepted.ServiceAccountKeys[0] != sa || k.Accepted.EncryptionKeys[0].Name != "old" ||
		string(k.Accepted.EncryptionKeys[0].Key) != string(ok.EncryptionKey) {
		t.Errorf("the view reads accepted %v", k.Accepted)
	}
	if err := s.SetKubernetes("lab", k); err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(s.Clusters["lab"].Materials)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("writing the view back changed the materials:\n%s\n%s", before, after)
	}
}

func TestKubernetesOfAClusterWithoutMaterials(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "kubernetes", now); err != nil {
		t.Fatal(err)
	}
	_, err := s.KubernetesOf("edge")
	if want := "cluster edge holds no Kubernetes materials; generate them with chalkctl secrets sync --cluster edge"; err == nil || err.Error() != want {
		t.Errorf("KubernetesOf = %v, want %q", err, want)
	}
	_, err = s.KubernetesOf("nope")
	if want := "the secrets file holds no cluster nope; add it with chalkctl secrets sync --cluster nope"; err == nil || err.Error() != want {
		t.Errorf("KubernetesOf = %v, want %q", err, want)
	}
}

func TestValidateRejectsKubernetesMismatch(t *testing.T) {
	leaf, err := pki.SelfSigned("leaf", now)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(k *KubernetesSecrets){
		"etcd CA not a CA":     func(k *KubernetesSecrets) { k.EtcdCA = leaf },
		"short encryption key": func(k *KubernetesSecrets) { k.EncryptionKey = k.EncryptionKey[:16] },
		"service account key":  func(k *KubernetesSecrets) { k.ServiceAccountKey = "not a key" },
	} {
		s := generate(t)
		editKube(t, &s, edit)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidateRejectsSharedCAs(t *testing.T) {
	for _, tc := range []struct {
		name, a, b string
		edit       func(s *Secrets, k *KubernetesSecrets)
	}{
		{"etcd CA is the Kubernetes CA", "clusters.lab.materials.ca", "clusters.lab.materials.etcdCA", func(_ *Secrets, k *KubernetesSecrets) { k.EtcdCA = k.CA }},
		{"front-proxy CA is the Kubernetes CA", "clusters.lab.materials.ca", "clusters.lab.materials.frontProxyCA", func(_ *Secrets, k *KubernetesSecrets) { k.FrontProxyCA = k.CA }},
		{"kubelet serving CA is the Kubernetes CA", "clusters.lab.materials.ca", "clusters.lab.materials.kubeletServingCA", func(_ *Secrets, k *KubernetesSecrets) { k.KubeletServingCA = k.CA }},
		{"etcd CA is the OS CA", "osCA", "clusters.lab.materials.etcdCA", func(s *Secrets, k *KubernetesSecrets) { k.EtcdCA = s.OSCA }},
		{"Kubernetes CA is the node CA", "nodeCA", "clusters.lab.materials.ca", func(s *Secrets, k *KubernetesSecrets) { k.CA = labNodeCA(t, *s) }},
	} {
		s := generate(t)
		editKube(t, &s, func(k *KubernetesSecrets) { tc.edit(&s, k) })
		err := s.Validate()
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, tc.a) || !strings.Contains(msg, tc.b) {
			t.Errorf("%s: error %q does not name %s and %s", tc.name, msg, tc.a, tc.b)
		}
		if strings.Contains(msg, "PRIVATE KEY") || strings.Contains(msg, "CERTIFICATE") {
			t.Errorf("%s: error contains key material: %q", tc.name, msg)
		}
	}

	// Two clusters share no CA either.
	s := generate(t)
	k := kube(t, s)
	addDeclared(t, &s, "edge", "kubernetes", kubernetesDeclarations())
	if err := s.SetKubernetes("edge", k); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "clusters.edge.materials.ca") {
		t.Errorf("two clusters with one Kubernetes CA: %v", err)
	}

	k.EtcdCA = k.CA
	if err := k.Validate(); err == nil {
		t.Error("KubernetesSecrets.Validate accepted an etcd CA that is the Kubernetes CA")
	}
}
