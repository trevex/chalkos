// Package clientfile reads and writes client files: a user's certificate of a cluster CA, with
// the cluster CAs that verify the cluster's nodes, as chalkctl client new writes them.
package clientfile

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/jsonfile"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Version is the version of the client file this package reads and writes.
const Version = 4

// Config is a client file: a user's certificate from a cluster's CA, with what is needed to verify
// the cluster's nodes, for operating the cluster without the secrets file.
type Config struct {
	Version int `json:"version"`
	// Name is the user's name, the certificate's Common Name, and Role the role its Organization
	// grants.
	Name string   `json:"name"`
	Role pki.Role `json:"role"`
	// Certificate and Key are PEM.
	Certificate string `json:"certificate"`
	Key         string `json:"key"`
	// Cluster is the cluster the file is of, which its cluster CAs name.
	Cluster string `json:"cluster"`
	// ClusterCA holds the PEM certificates of the cluster CAs nodes' certificates chain to: the
	// one that issued the certificate, and while it rotates the other one.
	ClusterCA string `json:"clusterCA"`
}

// New issues the user name a client certificate of the role from the cluster CA clusterCA
// for a new key, valid for validity and never beyond the cluster CA, for the cluster whose nodes
// chain to the cluster CAs trusted.
func New(name string, role pki.Role, clusterCA pki.CertKey, trusted, cluster string, validity time.Duration, now time.Time) (Config, error) {
	ck, err := pki.IssueClient(clusterCA, name, role, validity, now)
	if err != nil {
		return Config{}, err
	}
	c := Config{
		Version: Version, Name: name, Role: role, Certificate: ck.Certificate, Key: ck.Key,
		Cluster: cluster, ClusterCA: pki.Bundle(clusterCA.Certificate, trusted),
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Read reads and checks a client file. Its dates are not checked: the caller says when
// the certificate expires.
func Read(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var version struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &version); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if version.Version != Version {
		return Config{}, fmt.Errorf("%s: %w", path, versionError(version.Version))
	}
	var c Config
	switch err := jsonfile.DecodeStrict(data, &c); {
	case errors.Is(err, jsonfile.ErrTrailingData):
		return Config{}, fmt.Errorf("parse %s: data after the client file", path)
	case err != nil:
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// versionError says that a client file of another version is not read, and what replaces it.
func versionError(v int) error {
	return fmt.Errorf("client file version %d is not supported (want %d); issue a new one with chalkctl client new --cluster <cluster>", v, Version)
}

// Validate checks the version, that every cluster CA of the file names its cluster, that the
// certificate belongs to the key, that a cluster CA of the file issued it itself for clients, and
// that it grants the role and names the user the file says.
func (c Config) Validate() error {
	if c.Version != Version {
		return versionError(c.Version)
	}
	if c.Name == "" {
		return errors.New("a client file names the user")
	}
	cert, _, err := (pki.CertKey{Certificate: c.Certificate, Key: c.Key}).Parse()
	if err != nil {
		return fmt.Errorf("the certificate: %w", err)
	}
	if c.Cluster == "" {
		return errors.New("a client file names its cluster")
	}
	cas, err := pki.ValidateClusterCABundle(c.ClusterCA)
	if err != nil {
		return fmt.Errorf("the cluster CA: %w", err)
	}
	for _, ca := range cas {
		if pki.ClusterCACluster(ca) != c.Cluster {
			return fmt.Errorf("the cluster CA %s is not one of cluster %s", ca.Subject.CommonName, c.Cluster)
		}
	}
	roots, err := pki.BundlePool(c.ClusterCA)
	if err != nil {
		return fmt.Errorf("the cluster CA: %w", err)
	}
	chains, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, CurrentTime: cert.NotBefore})
	if err != nil {
		return fmt.Errorf("the certificate does not verify against the cluster CA: %w", err)
	}
	if role, ok := pki.ClientRole(chains); !ok || role != c.Role || role == pki.RoleNode {
		return fmt.Errorf("the certificate grants the role %q, not %q", role, c.Role)
	}
	if cert.Subject.CommonName != c.Name {
		return fmt.Errorf("the certificate is for %q, not %q", cert.Subject.CommonName, c.Name)
	}
	return nil
}

// Leaf returns the client certificate.
func (c Config) Leaf() (*x509.Certificate, error) {
	return pki.ParseCertificate([]byte(c.Certificate))
}

// TLSCertificate returns the certificate with its key, as a client presents it.
func (c Config) TLSCertificate() (*tls.Certificate, error) {
	cert, err := tls.X509KeyPair([]byte(c.Certificate), []byte(c.Key))
	if err != nil {
		return nil, errors.New("the client file's certificate does not match its key")
	}
	return &cert, nil
}

// Encode returns the client file.
func (c Config) Encode() ([]byte, error) {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// String names the user and never prints the key.
func (c Config) String() string {
	return fmt.Sprintf("client.Config{name: %s, role: %s, key: redacted}", c.Name, c.Role)
}

// GoString redacts the file like String.
func (c Config) GoString() string {
	return c.String()
}
