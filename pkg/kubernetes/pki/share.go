// Package pki issues the certificates of a chalkos Kubernetes cluster: the share each node
// receives at install, the control plane's certificates and kubeconfigs, and admin
// kubeconfigs.
package pki

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/jsonfile"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/pki"
)

// Groups and name prefixes Kubernetes gives meaning to.
const (
	NodesGroup        = "system:nodes"
	NodeUserPrefix    = "system:node:"
	ClusterAdminGroup = "chalkos:cluster-admins"
)

// Share is the part of the cluster's Kubernetes secrets one node receives.
type Share struct {
	// Kind is the node's kind; it decides what the share holds.
	Kind string `json:"kind"`
	// CA is the Kubernetes CA: with its key on control-plane nodes, the certificate alone on
	// workers.
	CA pki.CertKey `json:"ca"`
	// KubeletServingCA is the kubelet serving CA: with its key on control-plane nodes, the
	// certificate alone on workers, whose status names it as the issuer of their kubelets' serving
	// certificates.
	KubeletServingCA *pki.CertKey `json:"kubeletServingCA,omitempty"`
	// The rest of the control plane's secrets.
	FrontProxyCA      *pki.CertKey `json:"frontProxyCA,omitempty"`
	EtcdCA            *pki.CertKey `json:"etcdCA,omitempty"`
	ServiceAccountKey string       `json:"serviceAccountKey,omitempty"`
	EncryptionKey     []byte       `json:"encryptionKey,omitempty"`
	// Kubelet is a worker's kubelet client certificate, which the kubelet renews itself.
	Kubelet *pki.CertKey `json:"kubelet,omitempty"`
	// NodeCA is the node CA with its key, with which a control-plane node renews node
	// certificates. Workers do not hold it.
	NodeCA *pki.CertKey `json:"nodeCA,omitempty"`
	// EncryptionKeyName is the name the encryption key encrypts under.
	EncryptionKeyName string `json:"encryptionKeyName,omitempty"`
	// Accepted holds what the node still trusts besides the values above while one of them
	// rotates: on a worker the Kubernetes CAs alone.
	Accepted *clustersecrets.KubernetesAccepted `json:"accepted,omitempty"`
}

// ControlPlaneShare is what a control-plane node receives: every Kubernetes CA with its key, the
// keys, the node CA, and what is accepted besides them.
func ControlPlaneShare(k *clustersecrets.KubernetesSecrets, nodeCA pki.CertKey) Share {
	front, etcd, serving := k.FrontProxyCA, k.EtcdCA, k.KubeletServingCA
	s := Share{
		Kind:              kubernetes.KindControlPlane,
		CA:                k.CA,
		FrontProxyCA:      &front,
		EtcdCA:            &etcd,
		KubeletServingCA:  &serving,
		ServiceAccountKey: k.ServiceAccountKey,
		EncryptionKey:     k.EncryptionKey,
		EncryptionKeyName: k.EncryptionKeyName,
		NodeCA:            &nodeCA,
	}
	if accepted := k.Accepted; !isZero(accepted) {
		s.Accepted = &accepted
	}
	return s
}

// WorkerShare is what a worker receives: the certificates of the Kubernetes CA and the kubelet
// serving CA, those accepted besides them, and a kubelet client certificate for the node, issued
// now.
func WorkerShare(k *clustersecrets.KubernetesSecrets, node string, now time.Time) (Share, error) {
	kubelet, err := IssueKubeletClient(k.CA, node, now)
	if err != nil {
		return Share{}, err
	}
	serving := pki.CertKey{Certificate: k.KubeletServingCA.Certificate}
	s := Share{Kind: kubernetes.KindWorker, CA: pki.CertKey{Certificate: k.CA.Certificate}, KubeletServingCA: &serving, Kubelet: &kubelet}
	if len(k.Accepted.CA)+len(k.Accepted.KubeletServingCA) > 0 {
		s.Accepted = &clustersecrets.KubernetesAccepted{CA: k.Accepted.CA, KubeletServingCA: k.Accepted.KubeletServingCA}
	}
	return s, nil
}

func isZero(a clustersecrets.KubernetesAccepted) bool {
	return len(a.CA)+len(a.FrontProxyCA)+len(a.EtcdCA)+len(a.KubeletServingCA)+len(a.ServiceAccountKeys)+len(a.EncryptionKeys) == 0
}

// secrets returns the share as the Kubernetes secrets it holds, without the CAs and keys it
// lacks.
func (s Share) secrets() clustersecrets.KubernetesSecrets {
	k := clustersecrets.KubernetesSecrets{CA: s.CA, ServiceAccountKey: s.ServiceAccountKey, EncryptionKey: s.EncryptionKey, EncryptionKeyName: s.EncryptionKeyName}
	if s.FrontProxyCA != nil {
		k.FrontProxyCA = *s.FrontProxyCA
	}
	if s.EtcdCA != nil {
		k.EtcdCA = *s.EtcdCA
	}
	if s.KubeletServingCA != nil {
		k.KubeletServingCA = *s.KubeletServingCA
	}
	if s.Accepted != nil {
		k.Accepted = *s.Accepted
	}
	return k
}

// CABundle is the Kubernetes CAs the node trusts, the one that issues first; FrontProxyCABundle,
// EtcdCABundle and KubeletServingCABundle are the front-proxy, etcd and kubelet serving CAs a
// control plane trusts.
func (s Share) CABundle() string { return s.secrets().CABundle() }

func (s Share) FrontProxyCABundle() string { return s.secrets().FrontProxyCABundle() }

func (s Share) EtcdCABundle() string { return s.secrets().EtcdCABundle() }

func (s Share) KubeletServingCABundle() string { return s.secrets().KubeletServingCABundle() }

// ServiceAccountPublicKeys are the public keys the API server accepts tokens of, the signing
// key's first.
func (s Share) ServiceAccountPublicKeys() ([]string, error) {
	return s.secrets().ServiceAccountPublicKeys()
}

// EncryptionKeys are the keys the API server decrypts with, the one that encrypts first.
func (s Share) EncryptionKeys() []clustersecrets.EncryptionKey {
	return s.secrets().EncryptionKeys()
}

// ShareFor returns the share of a node of the kind from the cluster's materials in the secrets
// file.
func ShareFor(s *clustersecrets.Secrets, cluster, kind, node string, now time.Time) (Share, error) {
	k, err := s.KubernetesOf(cluster)
	if err != nil {
		return Share{}, err
	}
	switch kind {
	case kubernetes.KindControlPlane:
		return ControlPlaneShare(&k, s.NodeCA()), nil
	case kubernetes.KindWorker:
		return WorkerShare(&k, node, now)
	}
	return Share{}, fmt.Errorf("unknown Kubernetes kind %q", kind)
}

// IssueKubeletClient issues the client certificate a node's kubelet authenticates with.
func IssueKubeletClient(ca pki.CertKey, node string, now time.Time) (pki.CertKey, error) {
	if node == "" {
		return pki.CertKey{}, errors.New("no node name")
	}
	return pki.IssueLeaf(ca, pki.Leaf{CommonName: NodeUserPrefix + node, Organization: []string{NodesGroup}, Client: true}, now)
}

// ParseShare decodes and validates a share. It refuses unknown fields and data after the share:
// a share is only ever what Encode wrote.
func ParseShare(data []byte) (Share, error) {
	var s Share
	switch err := jsonfile.DecodeStrict(data, &s); {
	case errors.Is(err, jsonfile.ErrTrailingData):
		return Share{}, errors.New("parse the Kubernetes share: data after the share")
	case err != nil:
		return Share{}, fmt.Errorf("parse the Kubernetes share: %w", err)
	}
	if err := s.Validate(); err != nil {
		return Share{}, err
	}
	return s, nil
}

// Validate checks that the share holds what its kind needs, and nothing a worker must not hold.
func (s Share) Validate() error {
	switch s.Kind {
	case kubernetes.KindControlPlane:
		if s.FrontProxyCA == nil || s.EtcdCA == nil || s.KubeletServingCA == nil || s.NodeCA == nil || s.Kubelet != nil {
			return errors.New("a control-plane share holds the front-proxy, etcd, kubelet serving and node CAs and no kubelet certificate")
		}
		k := s.secrets()
		if err := k.Validate(); err != nil {
			return fmt.Errorf("Kubernetes share: %w", err)
		}
		if err := pki.ValidateCA(*s.NodeCA); err != nil {
			return fmt.Errorf("Kubernetes share: nodeCA: %w", err)
		}
		if nodeCA, err := pki.ParseCertificate([]byte(s.NodeCA.Certificate)); err != nil || !pki.IsNodeCA(nodeCA) {
			return errors.New("Kubernetes share: nodeCA is not a node CA")
		}
		if err := s.validateAccepted(); err != nil {
			return err
		}
	case kubernetes.KindWorker:
		if s.CA.Key != "" || s.FrontProxyCA != nil || s.EtcdCA != nil || s.NodeCA != nil || s.ServiceAccountKey != "" || s.EncryptionKey != nil || s.EncryptionKeyName != "" {
			return errors.New("a worker share holds no CA key, node CA, service account key or encryption key")
		}
		if a := s.Accepted; a != nil && (len(a.FrontProxyCA)+len(a.EtcdCA)+len(a.ServiceAccountKeys)+len(a.EncryptionKeys) > 0) {
			return errors.New("a worker share accepts the Kubernetes and kubelet serving CAs alone")
		}
		if err := s.validateAccepted(); err != nil {
			return err
		}
		ca, err := pki.ParseOneCertificate(s.CA.Certificate)
		if err != nil {
			return fmt.Errorf("Kubernetes share: ca: %w", err)
		}
		if s.KubeletServingCA == nil || s.KubeletServingCA.Key != "" {
			return errors.New("a worker share holds the kubelet serving CA's certificate without its key")
		}
		if err := pki.ValidateRoot(s.KubeletServingCA.Certificate); err != nil {
			return fmt.Errorf("Kubernetes share: kubeletServingCA: %w", err)
		}
		if s.Kubelet == nil {
			return errors.New("a worker share holds a kubelet client certificate")
		}
		cert, _, err := s.Kubelet.Parse()
		if err != nil {
			return fmt.Errorf("Kubernetes share: kubelet: %w", err)
		}
		roots := x509.NewCertPool()
		roots.AddCert(ca)
		name, err := VerifyKubeletClient(cert, roots, cert.NotBefore)
		if err != nil {
			return fmt.Errorf("Kubernetes share: %w", err)
		}
		if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
			return fmt.Errorf("Kubernetes share: the kubelet certificate's node name %q is invalid: %s", name, strings.Join(errs, "; "))
		}
	default:
		return fmt.Errorf("Kubernetes share: unknown kind %q", s.Kind)
	}
	return nil
}

// VerifyKubeletClient checks that cert is a kubelet client certificate that roots issued and that
// is valid at at, and returns the node it is for.
func VerifyKubeletClient(cert *x509.Certificate, roots *x509.CertPool, at time.Time) (string, error) {
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, CurrentTime: at}); err != nil {
		return "", fmt.Errorf("the kubelet certificate does not verify against the CA: %w", err)
	}
	// Any other group, system:masters above all, would give the kubelet more than the node
	// authorizer allows a node.
	if !slices.Equal(cert.Subject.Organization, []string{NodesGroup}) {
		return "", fmt.Errorf("the kubelet certificate's groups are %q, want only %q", cert.Subject.Organization, NodesGroup)
	}
	name, ok := strings.CutPrefix(cert.Subject.CommonName, NodeUserPrefix)
	if !ok || name == "" {
		return "", fmt.Errorf("the kubelet certificate is for %q, not a node", cert.Subject.CommonName)
	}
	return name, nil
}

// validateAccepted checks what the share accepts besides the values that issue, the name of the
// key that encrypts, accepted or not, and that no CA it accepts shares a key with one that issues
// or with the node CA.
func (s Share) validateAccepted() error {
	k := s.secrets()
	if err := k.ValidateAccepted(); err != nil {
		return fmt.Errorf("Kubernetes share: %w", err)
	}
	cas := []pki.NamedCA{{Name: "ca", CA: s.CA}}
	if s.FrontProxyCA != nil {
		cas = append(cas, pki.NamedCA{Name: "frontProxyCA", CA: *s.FrontProxyCA}, pki.NamedCA{Name: "etcdCA", CA: *s.EtcdCA})
	}
	if s.KubeletServingCA != nil {
		cas = append(cas, pki.NamedCA{Name: "kubeletServingCA", CA: *s.KubeletServingCA})
	}
	if s.NodeCA != nil {
		cas = append(cas, pki.NamedCA{Name: "nodeCA", CA: *s.NodeCA})
	}
	for _, list := range []struct {
		name  string
		certs []string
	}{{"accepted.ca", k.Accepted.CA}, {"accepted.frontProxyCA", k.Accepted.FrontProxyCA}, {"accepted.etcdCA", k.Accepted.EtcdCA}, {"accepted.kubeletServingCA", k.Accepted.KubeletServingCA}} {
		for i, c := range list.certs {
			cas = append(cas, pki.NamedCA{Name: fmt.Sprintf("%s[%d]", list.name, i), CA: pki.CertKey{Certificate: c}})
		}
	}
	if err := pki.RequireDistinctCAs(cas...); err != nil {
		return fmt.Errorf("Kubernetes share: %w", err)
	}
	return nil
}

// ValidateFor validates the share and checks that a worker's kubelet certificate is for
// nodeName, so a node never runs its kubelet as another node.
func (s Share) ValidateFor(nodeName string) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if s.Kind == kubernetes.KindWorker {
		if node := s.Node(); node != nodeName {
			return fmt.Errorf("Kubernetes share: the kubelet certificate is for node %q, not %q", node, nodeName)
		}
	}
	return nil
}

// Node returns the node name a worker's kubelet certificate is for; empty on a control plane.
func (s Share) Node() string {
	if s.Kubelet == nil {
		return ""
	}
	cert, err := pki.ParseCertificate([]byte(s.Kubelet.Certificate))
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(cert.Subject.CommonName, NodeUserPrefix)
}

// Encode returns the share as chalkd stores it.
func (s Share) Encode() ([]byte, error) {
	return json.Marshal(s)
}

// String redacts the share, so logging it or an error wrapping it never leaks a key.
func (s Share) String() string {
	return fmt.Sprintf("kubernetes.Share{kind: %s, redacted}", s.Kind)
}

// GoString redacts the share like String.
func (s Share) GoString() string {
	return s.String()
}
