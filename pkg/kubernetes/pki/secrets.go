// Package pki issues the certificates of a chalkos Kubernetes cluster from the materials its nodes
// hold: the control plane's certificates and kubeconfigs, the kubelets' client certificates, and
// admin kubeconfigs.
package pki

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// Groups and name prefixes Kubernetes gives meaning to.
const (
	NodesGroup        = "system:nodes"
	NodeUserPrefix    = "system:node:"
	ClusterAdminGroup = "chalkos:cluster-admins"
)

// The Kubernetes images' materials, as modules/node/kubernetes/secrets.nix declares them.
const (
	MaterialCA                = "ca"
	MaterialFrontProxyCA      = "frontProxyCA"
	MaterialEtcdCA            = "etcdCA"
	MaterialKubeletServingCA  = "kubeletServingCA"
	MaterialServiceAccountKey = "serviceAccountKey"
	MaterialEncryptionKey     = "encryptionKey"
	MaterialKubeletClient     = "kubeletClient"
)

// Secrets are the Kubernetes materials a node holds, as its role's shares give them: every CA
// with its key, the keys and the node CA on a control plane; the Kubernetes and kubelet serving
// CAs' certificates and a kubelet client certificate on a worker.
type Secrets struct {
	// CA is the Kubernetes CA: with its key on control-plane nodes, the certificate alone on
	// workers.
	CA pki.CertKey
	// KubeletServingCA is the kubelet serving CA: with its key on control-plane nodes, the
	// certificate alone on workers, whose status names it as the issuer of their kubelets' serving
	// certificates.
	KubeletServingCA *pki.CertKey
	// The rest of the control plane's secrets.
	FrontProxyCA      *pki.CertKey
	EtcdCA            *pki.CertKey
	ServiceAccountKey string
	EncryptionKey     []byte
	// Kubelet is a worker's kubelet client certificate, which the kubelet renews itself.
	Kubelet *pki.CertKey
	// NodeCA is the node CA with its key, with which a control-plane node renews node
	// certificates. Workers do not hold it.
	NodeCA *pki.CertKey
	// EncryptionKeyName is the name the encryption key encrypts under.
	EncryptionKeyName string
	// Accepted holds what the node still trusts besides the values above while one of them
	// rotates: on a worker the Kubernetes CAs alone.
	Accepted *clustersecrets.KubernetesAccepted
}

// ReadSecrets reads the node's Kubernetes materials through read, which returns an error wrapping
// fs.ErrNotExist for a material the node does not hold, and validates them as the kind of node
// their keys make it.
func ReadSecrets(read func(name string) (materials.Files, error)) (Secrets, error) {
	var s Secrets
	var a clustersecrets.KubernetesAccepted
	get := func(name string, need bool) (materials.Files, bool, error) {
		f, err := read(name)
		switch {
		case errors.Is(err, fs.ErrNotExist) && !need:
			return f, false, nil
		case err != nil:
			return f, false, fmt.Errorf("Kubernetes materials: %w", err)
		}
		return f, true, nil
	}
	ca := func(name string, need bool, accepted *[]string) (*pki.CertKey, error) {
		f, ok, err := get(name, need)
		if !ok {
			return nil, err
		}
		if accepted != nil {
			if *accepted, err = splitPEM(name, f.Accepted); err != nil {
				return nil, err
			}
		}
		return &pki.CertKey{Certificate: string(f.Cert), Key: string(f.Key)}, nil
	}
	main, err := ca(MaterialCA, true, &a.CA)
	if err != nil {
		return Secrets{}, err
	}
	s.CA = *main
	if s.KubeletServingCA, err = ca(MaterialKubeletServingCA, true, &a.KubeletServingCA); err != nil {
		return Secrets{}, err
	}
	if s.FrontProxyCA, err = ca(MaterialFrontProxyCA, false, &a.FrontProxyCA); err != nil {
		return Secrets{}, err
	}
	if s.EtcdCA, err = ca(MaterialEtcdCA, false, &a.EtcdCA); err != nil {
		return Secrets{}, err
	}
	if s.NodeCA, err = ca(materials.NodeCA, false, nil); err != nil {
		return Secrets{}, err
	}
	if s.Kubelet, err = ca(MaterialKubeletClient, false, nil); err != nil {
		return Secrets{}, err
	}
	sa, ok, err := get(MaterialServiceAccountKey, false)
	if err != nil {
		return Secrets{}, err
	}
	if ok {
		s.ServiceAccountKey = string(sa.Key)
		if a.ServiceAccountKeys, err = splitPEM(MaterialServiceAccountKey, sa.Accepted); err != nil {
			return Secrets{}, err
		}
	}
	enc, ok, err := get(MaterialEncryptionKey, false)
	if err != nil {
		return Secrets{}, err
	}
	if ok {
		s.EncryptionKey, s.EncryptionKeyName = enc.KeyBytes, enc.Name
		keys, err := enc.AcceptedKeys()
		if err != nil {
			return Secrets{}, fmt.Errorf("Kubernetes materials: %s: %w", MaterialEncryptionKey, err)
		}
		for _, k := range keys {
			a.EncryptionKeys = append(a.EncryptionKeys, clustersecrets.EncryptionKey{Name: k.Name, Key: k.Key})
		}
	}
	if !isZero(a) {
		s.Accepted = &a
	}
	return s, nil
}

// splitPEM splits PEM data into its blocks, each encoded alone.
func splitPEM(name string, data []byte) ([]string, error) {
	var out []string
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			if len(strings.TrimSpace(string(rest))) > 0 {
				return nil, fmt.Errorf("Kubernetes materials: %s: the accepted values hold data that is no PEM", name)
			}
			return out, nil
		}
		out = append(out, string(pem.EncodeToMemory(block)))
	}
}

// Kind is the kind of node the materials are materials of: a control plane's hold the Kubernetes
// CA's key, a worker's do not.
func (s Secrets) Kind() string {
	if s.CA.Key != "" {
		return kubernetes.KindControlPlane
	}
	return kubernetes.KindWorker
}

func isZero(a clustersecrets.KubernetesAccepted) bool {
	return len(a.CA)+len(a.FrontProxyCA)+len(a.EtcdCA)+len(a.KubeletServingCA)+len(a.ServiceAccountKeys)+len(a.EncryptionKeys) == 0
}

// secrets returns the materials as the Kubernetes secrets they hold, without the CAs and keys
// they lack.
func (s Secrets) secrets() clustersecrets.KubernetesSecrets {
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
func (s Secrets) CABundle() string { return s.secrets().CABundle() }

func (s Secrets) FrontProxyCABundle() string { return s.secrets().FrontProxyCABundle() }

func (s Secrets) EtcdCABundle() string { return s.secrets().EtcdCABundle() }

func (s Secrets) KubeletServingCABundle() string { return s.secrets().KubeletServingCABundle() }

// ServiceAccountPublicKeys are the public keys the API server accepts tokens of, the signing
// key's first.
func (s Secrets) ServiceAccountPublicKeys() ([]string, error) {
	return s.secrets().ServiceAccountPublicKeys()
}

// EncryptionKeys are the keys the API server decrypts with, the one that encrypts first.
func (s Secrets) EncryptionKeys() []clustersecrets.EncryptionKey {
	return s.secrets().EncryptionKeys()
}

// IssueKubeletClient issues the client certificate a node's kubelet authenticates with.
func IssueKubeletClient(ca pki.CertKey, node string, now time.Time) (pki.CertKey, error) {
	if node == "" {
		return pki.CertKey{}, errors.New("no node name")
	}
	return pki.IssueLeaf(ca, pki.Leaf{CommonName: NodeUserPrefix + node, Organization: []string{NodesGroup}, Client: true}, now)
}

// Validate checks that the materials hold what a node of the kind needs, and nothing a worker must
// not hold, and that a worker's kubelet certificate is for node, so a node never runs its kubelet
// as another node.
func (s Secrets) Validate(kind, node string) error {
	switch kind {
	case kubernetes.KindControlPlane:
		if s.FrontProxyCA == nil || s.EtcdCA == nil || s.KubeletServingCA == nil || s.NodeCA == nil || s.Kubelet != nil {
			return errors.New("a control plane holds the front-proxy, etcd, kubelet serving and node CAs and no kubelet certificate")
		}
		k := s.secrets()
		if err := k.Validate(); err != nil {
			return fmt.Errorf("Kubernetes materials: %w", err)
		}
		if err := pki.ValidateCA(*s.NodeCA); err != nil {
			return fmt.Errorf("Kubernetes materials: nodeCA: %w", err)
		}
		if nodeCA, err := pki.ParseCertificate([]byte(s.NodeCA.Certificate)); err != nil || !pki.IsNodeCA(nodeCA) {
			return errors.New("Kubernetes materials: nodeCA is not a node CA")
		}
		if err := s.validateAccepted(); err != nil {
			return err
		}
	case kubernetes.KindWorker:
		if s.CA.Key != "" || s.FrontProxyCA != nil || s.EtcdCA != nil || s.NodeCA != nil || s.ServiceAccountKey != "" || s.EncryptionKey != nil || s.EncryptionKeyName != "" {
			return errors.New("a worker holds no CA key, node CA, service account key or encryption key")
		}
		if a := s.Accepted; a != nil && (len(a.FrontProxyCA)+len(a.EtcdCA)+len(a.ServiceAccountKeys)+len(a.EncryptionKeys) > 0) {
			return errors.New("a worker accepts the Kubernetes and kubelet serving CAs alone")
		}
		if err := s.validateAccepted(); err != nil {
			return err
		}
		ca, err := pki.ParseOneCertificate(s.CA.Certificate)
		if err != nil {
			return fmt.Errorf("Kubernetes materials: ca: %w", err)
		}
		if s.KubeletServingCA == nil || s.KubeletServingCA.Key != "" {
			return errors.New("a worker holds the kubelet serving CA's certificate without its key")
		}
		if err := pki.ValidateRoot(s.KubeletServingCA.Certificate); err != nil {
			return fmt.Errorf("Kubernetes materials: kubeletServingCA: %w", err)
		}
		if s.Kubelet == nil {
			return errors.New("a worker holds a kubelet client certificate")
		}
		cert, _, err := s.Kubelet.Parse()
		if err != nil {
			return fmt.Errorf("Kubernetes materials: kubelet: %w", err)
		}
		roots := x509.NewCertPool()
		roots.AddCert(ca)
		name, err := VerifyKubeletClient(cert, roots, cert.NotBefore)
		if err != nil {
			return fmt.Errorf("Kubernetes materials: %w", err)
		}
		if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
			return fmt.Errorf("Kubernetes materials: the kubelet certificate's node name %q is invalid: %s", name, strings.Join(errs, "; "))
		}
		if node != "" && name != node {
			return fmt.Errorf("Kubernetes materials: the kubelet certificate is for node %q, not %q", name, node)
		}
	default:
		return fmt.Errorf("Kubernetes materials: unknown kind %q", kind)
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

// validateAccepted checks what the materials accept besides the values that issue, the name of the
// key that encrypts, accepted or not, and that no CA they accept shares a key with one that issues
// or with the node CA.
func (s Secrets) validateAccepted() error {
	k := s.secrets()
	if err := k.ValidateAccepted(); err != nil {
		return fmt.Errorf("Kubernetes materials: %w", err)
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
		return fmt.Errorf("Kubernetes materials: %w", err)
	}
	return nil
}

// Node returns the node name a worker's kubelet certificate is for; empty on a control plane.
func (s Secrets) Node() string {
	if s.Kubelet == nil {
		return ""
	}
	cert, err := pki.ParseCertificate([]byte(s.Kubelet.Certificate))
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(cert.Subject.CommonName, NodeUserPrefix)
}

// String redacts the materials, so logging them or an error wrapping them never leaks a key.
func (s Secrets) String() string {
	return fmt.Sprintf("kubernetes.Secrets{kind: %s, redacted}", s.Kind())
}

// GoString redacts the materials like String.
func (s Secrets) GoString() string {
	return s.String()
}
