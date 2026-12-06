package clustersecrets

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Cluster is a cluster's part of the secrets file.
type Cluster struct {
	// Flavor is the cluster's flavor, as the fleet documents name it; empty for plain images.
	Flavor string `json:"flavor,omitempty"`
	// NodeCA issues the certificates of the cluster's nodes.
	NodeCA Material `json:"nodeCA"`
	// Materials are the managed materials the cluster's images declare, by name.
	Materials map[string]*Material `json:"materials,omitempty"`
	// Rotation records the rotation of the cluster's node CA or of materials that runs, if one
	// does.
	Rotation *Rotation `json:"rotation,omitempty"`
	// PendingRevocations are the revocations whose flavor part failed on the cluster, in name
	// order. The cluster's next command runs them again first.
	PendingRevocations []PendingRevocation `json:"pendingRevocations,omitempty"`
	// Initialized records the cluster's bootstrap, by its flavor's descriptor; nil before it.
	Initialized *Initialized `json:"initialized,omitempty"`
}

// String names the cluster's flavor and materials and never prints a key or a value.
func (c Cluster) String() string {
	return fmt.Sprintf("clustersecrets.Cluster{flavor: %q, materials: [%s], pendingRevocations: %d, redacted}",
		c.Flavor, strings.Join(slices.Sorted(maps.Keys(c.Materials)), " "), len(c.PendingRevocations))
}

// GoString redacts like String.
func (c Cluster) GoString() string { return c.String() }

// own gives s clusters of its own before a method changes them: a copy of Secrets shares the
// clusters with the original, and what the method changes stays out of the original.
func (s *Secrets) own() {
	if s.Clusters == nil {
		return
	}
	clusters := make(map[string]*Cluster, len(s.Clusters))
	for name, c := range s.Clusters {
		if c == nil {
			continue
		}
		copied := *c
		copied.NodeCA = c.NodeCA.clone()
		copied.PendingRevocations = slices.Clone(c.PendingRevocations)
		copied.Rotation = c.Rotation.clone()
		if c.Materials != nil {
			copied.Materials = make(map[string]*Material, len(c.Materials))
			for m, material := range c.Materials {
				if material != nil {
					cm := material.clone()
					copied.Materials[m] = &cm
				}
			}
		}
		clusters[name] = &copied
	}
	s.Clusters = clusters
}

// AddCluster adds a cluster of the flavor with a node CA of its own, signed by the OS CA. While
// the OS CA rotates, before its switch, the new OS CA signs the node CA too, as it signs every
// other cluster's.
func (s *Secrets) AddCluster(name, flavor string, now time.Time) error {
	if _, ok := s.Clusters[name]; ok {
		return fmt.Errorf("the secrets file holds the cluster %s already", name)
	}
	s.own()
	nodeCA, err := pki.NewNodeCA(s.OSCA, name, now)
	if err != nil {
		return err
	}
	material := nodeCAMaterial(nodeCA)
	if r := s.Rotation; r != nil && r.OSCA != nil {
		resigned, err := pki.ResignNodeCA(*r.OSCA, nodeCA, now)
		if err != nil {
			return err
		}
		material.Next = &Value{Certificate: resigned.Certificate, Key: resigned.Key}
	}
	if s.Clusters == nil {
		s.Clusters = map[string]*Cluster{}
	}
	s.Clusters[name] = &Cluster{Flavor: flavor, NodeCA: material}
	s.raiseTrust()
	return nil
}

func nodeCAMaterial(ca pki.CertKey) Material {
	return Material{Type: materials.X509CA, Current: Value{Certificate: ca.Certificate, Key: ca.Key}}
}

// NodeCAOf is the node CA of the cluster, with its key: it issues the certificates of the
// cluster's nodes alone.
func (s Secrets) NodeCAOf(cluster string) (pki.CertKey, error) {
	c, err := s.ClusterOf(cluster)
	if err != nil {
		return pki.CertKey{}, err
	}
	return c.NodeCA.Current.CertKey(), nil
}

// NodeCABundle is the bundle of node CAs the cluster's nodes accept node peers of: the one that
// issues, then the one accepted while it rotates.
func (s Secrets) NodeCABundle(cluster string) (string, error) {
	c, err := s.ClusterOf(cluster)
	if err != nil {
		return "", err
	}
	nodeCA, err := c.Effective(materials.NodeCA)
	if err != nil {
		return "", err
	}
	var accepted []string
	for _, a := range nodeCA.Accepted {
		accepted = append(accepted, a.Certificate)
	}
	return trustBundle(nodeCA.Current.CertKey(), accepted), nil
}

// SetNodeCA gives the cluster the node CA, accepting no other, and raises the trust generation.
func (s *Secrets) SetNodeCA(cluster string, ca pki.CertKey) {
	s.own()
	if c := s.Clusters[cluster]; c != nil {
		c.NodeCA = nodeCAMaterial(ca)
		s.raiseTrust()
	}
}

// ClusterOf is the cluster's part of the file, or an error naming chalkctl secrets sync.
func (s Secrets) ClusterOf(name string) (*Cluster, error) {
	c, ok := s.Clusters[name]
	if !ok || c == nil {
		return nil, fmt.Errorf("the secrets file holds no cluster %s; add it with chalkctl secrets sync --cluster %s", name, name)
	}
	return c, nil
}

// validateClusters checks each cluster's node CA against the OS CA and that it names the cluster,
// and each material by its type.
func (s Secrets) validateClusters() error {
	for _, name := range s.ClusterNames() {
		c := s.Clusters[name]
		if c == nil {
			return fmt.Errorf("clusters.%s is empty", name)
		}
		path := "clusters." + name
		if c.NodeCA.Type != materials.X509CA {
			return fmt.Errorf("%s.nodeCA: the type is %q, want x509-ca", path, c.NodeCA.Type)
		}
		if c.NodeCA.Declaration != "" || c.NodeCA.Orphaned {
			return fmt.Errorf("%s.nodeCA: the node CA is core material, declared by no image", path)
		}
		if err := pki.ValidateNodeCA(c.NodeCA.Current.CertKey(), s.OSCA.Certificate); err != nil {
			return fmt.Errorf("%s.nodeCA: %w", path, err)
		}
		if err := nodeCANames(c.NodeCA.Current.Certificate, name); err != nil {
			return fmt.Errorf("%s.nodeCA: %w", path, err)
		}
		for i, a := range c.NodeCA.Accepted {
			if err := pki.VerifyNodeCA(a.Certificate, s.OSCABundle()); err != nil {
				return fmt.Errorf("%s.nodeCA.accepted[%d]: %w", path, i, err)
			}
			if err := nodeCANames(a.Certificate, name); err != nil {
				return fmt.Errorf("%s.nodeCA.accepted[%d]: %w", path, i, err)
			}
		}
		for _, m := range slices.Sorted(maps.Keys(c.Materials)) {
			if err := validateMaterial(c.Materials[m]); err != nil {
				return fmt.Errorf("%s.materials.%s: %w", path, m, err)
			}
		}
	}
	return nil
}

// nodeCANames checks that a node CA's subject names the cluster: a node CA issues the nodes of one
// cluster, and its subject is how a log line or a refusal names that cluster.
func nodeCANames(certificate, cluster string) error {
	cert, err := pki.ParseCertificate([]byte(certificate))
	if err != nil {
		return err
	}
	if got := pki.NodeCACluster(cert); got != cluster {
		if got == "" {
			return fmt.Errorf("the node CA %q names no cluster", cert.Subject.CommonName)
		}
		return fmt.Errorf("the node CA names the cluster %s", got)
	}
	return nil
}

// validateMaterial checks a material's current and accepted values by its type.
func validateMaterial(m *Material) error {
	if m == nil {
		return errors.New("empty")
	}
	var check func(v Value, current bool) error
	switch m.Type {
	case materials.X509CA:
		check = func(v Value, current bool) error {
			if current {
				return pki.ValidateCA(v.CertKey())
			}
			return pki.ValidateRoot(v.Certificate)
		}
	case materials.SigningKey:
		check = func(v Value, current bool) error {
			if current {
				_, err := parsePrivateKey(v.Key)
				return err
			}
			_, err := parsePublicKey(v.PublicKey)
			return err
		}
	case materials.NamedSymmetricKey:
		check = func(v Value, _ bool) error {
			if err := validKeyName(v.Name); err != nil {
				return err
			}
			key, err := base64.StdEncoding.DecodeString(v.Key)
			if err != nil || len(key) == 0 {
				return errors.New("the key is no base64 of a key")
			}
			return nil
		}
	case materials.Random:
		check = func(v Value, _ bool) error {
			if len(v.Value) == 0 {
				return errors.New("no value")
			}
			return nil
		}
	default:
		return fmt.Errorf("type %q is none of x509-ca, signing-key, named-symmetric-key, random", m.Type)
	}
	if err := check(m.Current, true); err != nil {
		return err
	}
	if m.Next != nil {
		if err := check(*m.Next, true); err != nil {
			return fmt.Errorf("next: %w", err)
		}
	}
	for i, a := range m.Accepted {
		if err := check(a, false); err != nil {
			return fmt.Errorf("accepted[%d]: %w", i, err)
		}
	}
	return nil
}

// parsePrivateKey decodes a PEM PKCS#8 private key.
func parsePrivateKey(data string) (any, error) {
	block, _ := pem.Decode([]byte(data))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("the key is no PEM PRIVATE KEY")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the key does not parse as PKCS#8")
	}
	return key, nil
}

// parsePublicKey decodes a PEM PKIX public key.
func parsePublicKey(data string) (any, error) {
	block, _ := pem.Decode([]byte(data))
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New("the public key is no PEM PUBLIC KEY")
	}
	return x509.ParsePKIXPublicKey(block.Bytes)
}

// validKeyName checks the name of a named symmetric key, which a ciphertext may carry as a prefix
// and chalkctl prints: no colon, space or control character.
func validKeyName(name string) error {
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return r == ':' || unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("the name %q is empty or holds a colon, space or control character", name)
	}
	return nil
}
