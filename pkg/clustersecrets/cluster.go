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

	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// Cluster is a cluster's part of the secrets file.
type Cluster struct {
	// Flavor is the cluster's flavor, as the fleet documents name it; empty for plain images.
	Flavor string `json:"flavor,omitempty"`
	// NodeCA issues the certificates of the cluster's nodes.
	NodeCA Material `json:"nodeCA"`
	// Materials are the managed materials the cluster's images declare, by name.
	Materials map[string]*Material `json:"materials,omitempty"`
	// PendingRevocations are the revocations a command run with --ignore-revoked did not
	// refresh, in node order. They outlast a rotation, as commands outside one refresh too.
	PendingRevocations []Unrefreshed `json:"pendingRevocations,omitempty"`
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

// AddCluster adds a cluster of the flavor with its node CA: the node CA the other clusters hold,
// or a new one signed by the OS CA for the first.
func (s *Secrets) AddCluster(name, flavor string, now time.Time) error {
	if _, ok := s.Clusters[name]; ok {
		return fmt.Errorf("the secrets file holds the cluster %s already", name)
	}
	s.own()
	nodeCA := s.NodeCA()
	if nodeCA == (pki.CertKey{}) {
		var err error
		if nodeCA, err = pki.NewNodeCA(s.OSCA, now); err != nil {
			return err
		}
	}
	if s.Clusters == nil {
		s.Clusters = map[string]*Cluster{}
	}
	s.Clusters[name] = &Cluster{Flavor: flavor, NodeCA: nodeCAMaterial(nodeCA)}
	return nil
}

func nodeCAMaterial(ca pki.CertKey) Material {
	return Material{Type: materials.X509CA, Current: Value{Certificate: ca.Certificate, Key: ca.Key}}
}

// NodeCA is the node CA, which every cluster holds alike; empty without clusters.
func (s Secrets) NodeCA() pki.CertKey {
	for _, name := range s.ClusterNames() {
		return s.Clusters[name].NodeCA.Current.CertKey()
	}
	return pki.CertKey{}
}

// SetNodeCA gives every cluster the node CA.
func (s *Secrets) SetNodeCA(ca pki.CertKey) {
	s.own()
	for _, c := range s.Clusters {
		c.NodeCA = nodeCAMaterial(ca)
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

// validateClusters checks each cluster's node CA against the OS CA, that every cluster holds the
// same one, and each material by its type.
func (s Secrets) validateClusters() error {
	first := ""
	for _, name := range s.ClusterNames() {
		c := s.Clusters[name]
		if c == nil {
			return fmt.Errorf("clusters.%s is empty", name)
		}
		path := "clusters." + name
		if c.NodeCA.Type != materials.X509CA {
			return fmt.Errorf("%s.nodeCA: the type is %q, want x509-ca", path, c.NodeCA.Type)
		}
		if len(c.NodeCA.Accepted) > 0 || c.NodeCA.Declaration != "" || c.NodeCA.Orphaned {
			return fmt.Errorf("%s.nodeCA: the node CA holds its current value alone", path)
		}
		if err := pki.ValidateNodeCA(c.NodeCA.Current.CertKey(), s.OSCA.Certificate); err != nil {
			return fmt.Errorf("%s.nodeCA: %w", path, err)
		}
		if first == "" {
			first = name
		} else if c.NodeCA.Current.CertKey() != s.Clusters[first].NodeCA.Current.CertKey() {
			return fmt.Errorf("%s.nodeCA: every cluster holds the same node CA", path)
		}
		for _, m := range slices.Sorted(maps.Keys(c.Materials)) {
			if err := validateMaterial(c.Materials[m]); err != nil {
				return fmt.Errorf("%s.materials.%s: %w", path, m, err)
			}
		}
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
