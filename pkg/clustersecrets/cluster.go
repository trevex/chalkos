package clustersecrets

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// own gives s maps, slices and records of its own before a method changes them: a copy of
// Secrets shares them with the original, and what the method changes stays out of the original.
func (s *Secrets) own() {
	s.CA, s.NodeIssuer = s.CA.clone(), s.NodeIssuer.clone()
	s.PendingRevocations = slices.Clone(s.PendingRevocations)
	s.Rotation = s.Rotation.clone()
	if s.Initialized != nil {
		i := *s.Initialized
		s.Initialized = &i
	}
	if s.Materials != nil {
		m := make(map[string]*Material, len(s.Materials))
		for name, material := range s.Materials {
			if material != nil {
				c := material.clone()
				m[name] = &c
			}
		}
		s.Materials = m
	}
}

// CheckCluster refuses secrets of another cluster than the one named.
func (s Secrets) CheckCluster(cluster string) error {
	if s.Cluster != cluster {
		return fmt.Errorf("the secrets file is cluster %s's, not %s's", s.Cluster, cluster)
	}
	return nil
}

// NodeIssuerBundle is the bundle of node issuers the cluster's nodes accept node peers of: the one
// that issues, then the one accepted while it rotates.
func (s Secrets) NodeIssuerBundle() (string, error) {
	m, err := s.Effective(materials.NodeIssuer)
	if err != nil {
		return "", err
	}
	var accepted []string
	for _, a := range m.Accepted {
		accepted = append(accepted, a.Certificate)
	}
	return trustBundle(m.Current.CertKey(), accepted), nil
}

// validateCA checks the cluster CA: core material, a root that names the cluster, and its next
// and accepted values roots naming it too.
func (s Secrets) validateCA() error {
	if err := validateCore(s.CA); err != nil {
		return fmt.Errorf("ca: %w", err)
	}
	names := func(path, certificate string) error {
		cert, err := pki.ParseCertificate([]byte(certificate))
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if got := pki.ClusterCACluster(cert); got != s.Cluster {
			if got == "" {
				return fmt.Errorf("%s: the cluster CA %q names no cluster", path, cert.Subject.CommonName)
			}
			return fmt.Errorf("%s: the cluster CA names the cluster %s", path, got)
		}
		return nil
	}
	if err := pki.ValidateRoot(s.CA.Current.Certificate); err != nil {
		return fmt.Errorf("ca: %w", err)
	}
	if err := names("ca", s.CA.Current.Certificate); err != nil {
		return err
	}
	if n := s.CA.Next; n != nil {
		if err := pki.ValidateRoot(n.Certificate); err != nil {
			return fmt.Errorf("ca.next: %w", err)
		}
		if err := names("ca.next", n.Certificate); err != nil {
			return err
		}
	}
	for i, a := range s.CA.Accepted {
		if err := pki.ValidateRoot(a.Certificate); err != nil {
			return fmt.Errorf("ca.accepted[%d]: %w", i, err)
		}
		if err := names(fmt.Sprintf("ca.accepted[%d]", i), a.Certificate); err != nil {
			return err
		}
	}
	return nil
}

// validateNodeIssuer checks the node issuer: core material that a cluster CA of the file issued
// and that names the cluster, as do those it accepts.
func (s Secrets) validateNodeIssuer() error {
	if err := validateCore(s.NodeIssuer); err != nil {
		return fmt.Errorf("nodeIssuer: %w", err)
	}
	if err := pki.ValidateNodeIssuer(s.NodeIssuer.Current.CertKey(), s.CABundle()); err != nil {
		return fmt.Errorf("nodeIssuer: %w", err)
	}
	if err := issuerNames(s.NodeIssuer.Current.Certificate, s.Cluster); err != nil {
		return fmt.Errorf("nodeIssuer: %w", err)
	}
	for i, a := range s.NodeIssuer.Accepted {
		if err := pki.VerifyNodeIssuer(a.Certificate, s.CABundle()); err != nil {
			return fmt.Errorf("nodeIssuer.accepted[%d]: %w", i, err)
		}
		if err := issuerNames(a.Certificate, s.Cluster); err != nil {
			return fmt.Errorf("nodeIssuer.accepted[%d]: %w", i, err)
		}
	}
	return nil
}

// validateCore checks a CA of the file's own: an x509-ca no image declares, whose current and
// next values are CAs with their keys. The caller checks what it accepts.
func validateCore(m Material) error {
	if m.Type != materials.X509CA {
		return fmt.Errorf("the type is %q, want x509-ca", m.Type)
	}
	if m.Declaration != "" || m.Orphaned {
		return errors.New("core material, declared by no image")
	}
	if err := pki.ValidateCA(m.Current.CertKey()); err != nil {
		return err
	}
	if m.Next != nil {
		if err := pki.ValidateCA(m.Next.CertKey()); err != nil {
			return fmt.Errorf("next: %w", err)
		}
	}
	return nil
}

// issuerNames checks that a node issuer's subject names the cluster: it issues the nodes of one
// cluster, and its subject is how a log line or a refusal names that cluster.
func issuerNames(certificate, cluster string) error {
	cert, err := pki.ParseCertificate([]byte(certificate))
	if err != nil {
		return err
	}
	if got := pki.NodeIssuerCluster(cert); got != cluster {
		if got == "" {
			return fmt.Errorf("the node issuer %q names no cluster", cert.Subject.CommonName)
		}
		return fmt.Errorf("the node issuer names the cluster %s", got)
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
