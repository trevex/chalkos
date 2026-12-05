package clustersecrets

import (
	"encoding/base64"
	"fmt"
	"maps"
	"slices"

	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// EncryptionKeySize is the size of the key the API server encrypts secrets at rest with
// (secretbox).
const EncryptionKeySize = 32

// flavorKubernetes is the flavor of the clusters whose materials the Kubernetes view reads.
const flavorKubernetes = "kubernetes"

// The Kubernetes flavor's materials, as its images declare them.
const (
	materialCA                = "ca"
	materialFrontProxyCA      = "frontProxyCA"
	materialEtcdCA            = "etcdCA"
	materialKubeletServingCA  = "kubeletServingCA"
	materialServiceAccountKey = "serviceAccountKey"
	materialEncryptionKey     = "encryptionKey"
)

// kubernetesMaterials are the Kubernetes flavor's materials and their types.
var kubernetesMaterials = map[string]MaterialType{
	materialCA:                materials.X509CA,
	materialFrontProxyCA:      materials.X509CA,
	materialEtcdCA:            materials.X509CA,
	materialKubeletServingCA:  materials.X509CA,
	materialServiceAccountKey: materials.SigningKey,
	materialEncryptionKey:     materials.NamedSymmetricKey,
}

// KubernetesSecrets are the secrets of a Kubernetes cluster's control plane, as the Kubernetes
// code reads them: a view over the cluster's materials, which KubernetesOf reads and
// SetKubernetes writes back.
type KubernetesSecrets struct {
	// CA issues the API server's certificate, the kubelets' client certificates and the clients'
	// certificates.
	CA pki.CertKey `json:"ca"`
	// FrontProxyCA issues the certificate the API server presents to aggregated API servers.
	FrontProxyCA pki.CertKey `json:"frontProxyCA"`
	// EtcdCA issues etcd's certificates and those of its clients.
	EtcdCA pki.CertKey `json:"etcdCA"`
	// KubeletServingCA issues the kubelets' serving certificates, which the API server alone
	// trusts.
	KubeletServingCA pki.CertKey `json:"kubeletServingCA"`
	// ServiceAccountKey signs service account tokens (ES256), PEM PKCS#8.
	ServiceAccountKey string `json:"serviceAccountKey"`
	// EncryptionKey encrypts secrets in etcd, under the name EncryptionKeyName, which ciphertexts
	// carry.
	EncryptionKey     []byte `json:"encryptionKey"`
	EncryptionKeyName string `json:"encryptionKeyName"`
	// Accepted holds what the components still trust besides the values above while one of them
	// rotates.
	Accepted KubernetesAccepted `json:"accepted,omitzero"`
}

// String names the CAs and never prints a key, so logging the secrets does not leak them.
func (k KubernetesSecrets) String() string {
	return fmt.Sprintf("clustersecrets.KubernetesSecrets{ca: %v, frontProxyCA: %v, etcdCA: %v, kubeletServingCA: %v, serviceAccountKey: redacted, encryptionKey: redacted}",
		k.CA, k.FrontProxyCA, k.EtcdCA, k.KubeletServingCA)
}

// GoString redacts the secrets like String.
func (k KubernetesSecrets) GoString() string {
	return k.String()
}

// caSlot is one Kubernetes CA: the material that holds it, and where the CA and the certificates
// accepted besides it are kept.
type caSlot struct {
	field    string
	ca       *pki.CertKey
	accepted *[]string
}

// caSlots lists the Kubernetes CAs in the order the Kubernetes code names them.
func (k *KubernetesSecrets) caSlots() []caSlot {
	return []caSlot{
		{materialCA, &k.CA, &k.Accepted.CA},
		{materialFrontProxyCA, &k.FrontProxyCA, &k.Accepted.FrontProxyCA},
		{materialEtcdCA, &k.EtcdCA, &k.Accepted.EtcdCA},
		{materialKubeletServingCA, &k.KubeletServingCA, &k.Accepted.KubeletServingCA},
	}
}

// cas names the Kubernetes CAs, each with the prefix.
func (k *KubernetesSecrets) cas(prefix string) []pki.NamedCA {
	var cas []pki.NamedCA
	for _, slot := range k.caSlots() {
		cas = append(cas, pki.NamedCA{Name: prefix + slot.field, CA: *slot.ca})
	}
	return cas
}

// Validate checks that every CA is a CA certificate with its key and a key of its own, and the
// sizes of the keys, naming them as a Kubernetes share does.
func (k *KubernetesSecrets) Validate() error {
	return k.validate("kubernetes.")
}

func (k *KubernetesSecrets) validate(prefix string) error {
	cas := k.cas(prefix)
	for _, ca := range cas {
		if ca.CA == (pki.CertKey{}) {
			return fmt.Errorf("%s is missing", ca.Name)
		}
		if err := pki.ValidateCA(ca.CA); err != nil {
			return fmt.Errorf("%s: %w", ca.Name, err)
		}
	}
	if err := pki.RequireDistinctCAs(cas...); err != nil {
		return err
	}
	if _, err := pki.ParseECKey(k.ServiceAccountKey); err != nil {
		return fmt.Errorf("%s%s: %w", prefix, materialServiceAccountKey, err)
	}
	if len(k.EncryptionKey) != EncryptionKeySize {
		return fmt.Errorf("%s%s must be %d bytes", prefix, materialEncryptionKey, EncryptionKeySize)
	}
	return nil
}

// KubernetesOf reads a Kubernetes cluster's materials as the Kubernetes code reads them.
func (s Secrets) KubernetesOf(cluster string) (KubernetesSecrets, error) {
	c, err := s.ClusterOf(cluster)
	if err != nil {
		return KubernetesSecrets{}, err
	}
	// Each material is read as the nodes receive it: a rotation's next value is accepted in its
	// accept phase.
	get := func(name string) (*Material, error) {
		if m, ok := c.Materials[name]; !ok || m == nil {
			return nil, fmt.Errorf("cluster %s holds no Kubernetes materials; generate them with chalkctl secrets sync --cluster %s", cluster, cluster)
		} else if m.Type != kubernetesMaterials[name] {
			return nil, fmt.Errorf("clusters.%s.materials.%s is %s; Kubernetes reads it as %s", cluster, name, m.Type, kubernetesMaterials[name])
		}
		m, err := c.Effective(name)
		return &m, err
	}
	var k KubernetesSecrets
	for _, slot := range k.caSlots() {
		m, err := get(slot.field)
		if err != nil {
			return KubernetesSecrets{}, err
		}
		*slot.ca = m.Current.CertKey()
		for _, a := range m.Accepted {
			*slot.accepted = append(*slot.accepted, a.Certificate)
		}
	}
	sa, err := get(materialServiceAccountKey)
	if err != nil {
		return KubernetesSecrets{}, err
	}
	k.ServiceAccountKey = sa.Current.Key
	for _, a := range sa.Accepted {
		k.Accepted.ServiceAccountKeys = append(k.Accepted.ServiceAccountKeys, a.PublicKey)
	}
	enc, err := get(materialEncryptionKey)
	if err != nil {
		return KubernetesSecrets{}, err
	}
	if k.EncryptionKey, err = base64.StdEncoding.DecodeString(enc.Current.Key); err != nil {
		return KubernetesSecrets{}, fmt.Errorf("clusters.%s.materials.%s: %w", cluster, materialEncryptionKey, err)
	}
	k.EncryptionKeyName = enc.Current.Name
	for _, a := range enc.Accepted {
		key, err := base64.StdEncoding.DecodeString(a.Key)
		if err != nil {
			return KubernetesSecrets{}, fmt.Errorf("clusters.%s.materials.%s: %w", cluster, materialEncryptionKey, err)
		}
		k.Accepted.EncryptionKeys = append(k.Accepted.EncryptionKeys, EncryptionKey{Name: a.Name, Key: key})
	}
	return k, nil
}

// SetKubernetes writes the view back into the cluster's materials, keeping each material's
// declaration digest and next value: a view read during a rotation's accept phase accepts the next
// values, which it writes back as accepted.
func (s *Secrets) SetKubernetes(cluster string, k KubernetesSecrets) error {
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

// kubernetesClusters are the clusters of the Kubernetes flavor that hold the Kubernetes materials,
// in name order: those the Kubernetes view reads and Validate checks.
func (s Secrets) kubernetesClusters() []string {
	var names []string
	for _, name := range s.ClusterNames() {
		c := s.Clusters[name]
		if c.Flavor != flavorKubernetes {
			continue
		}
		if !slices.ContainsFunc(slices.Collect(maps.Keys(kubernetesMaterials)), func(m string) bool { return c.Materials[m] == nil }) {
			names = append(names, name)
		}
	}
	return names
}

// validateKubernetes checks the Kubernetes view of every Kubernetes cluster that holds its
// materials.
func (s Secrets) validateKubernetes() error {
	for _, name := range s.kubernetesClusters() {
		k, err := s.KubernetesOf(name)
		if err != nil {
			return err
		}
		prefix := "clusters." + name + ".materials."
		if err := k.validate(prefix); err != nil {
			return err
		}
		if err := k.validateAccepted(prefix); err != nil {
			return err
		}
	}
	return nil
}

// KubeconfigCA is the Kubernetes CA of the cluster kubeconfigs' client certificates are issued
// from: the new one once every node accepts it, so a kubeconfig issued during the rotation keeps
// working after its finish, else the issuing one.
func (s Secrets) KubeconfigCA(cluster string) (pki.CertKey, error) {
	k, err := s.KubernetesOf(cluster)
	if err != nil {
		return pki.CertKey{}, err
	}
	if r := s.acceptedEverywhere(cluster); r.covers(materialCA) {
		if next := s.Clusters[cluster].Materials[materialCA].Next; next != nil {
			return next.CertKey(), nil
		}
	}
	return k.CA, nil
}
