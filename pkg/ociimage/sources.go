package ociimage

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"

	"github.com/chalkos-dev/chalkos/pkg/config"
)

// Reader is who reads images from registries: what the Registry fields ca: cluster and
// clientCertificate: cluster stand for, and the credentials for a host whose Registry gives none.
type Reader struct {
	// Keychain authenticates to a host whose Registry names no username, or whose password the
	// reader does not hold; nil reads anonymously.
	Keychain authn.Keychain
	// ClusterCAs verify a host whose Registry sets ca: cluster. A nil pool verifies nothing.
	ClusterCAs *x509.CertPool
	// Certificate is presented to a host whose Registry sets clientCertificate: cluster; nil
	// presents none.
	Certificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
}

// RegistrySources are where a read or a pull of ref goes, in order: each endpoint of the Mirror of
// ref's registry in regs, then the registry itself. Each source authenticates, verifies and
// presents a certificate as the Registry of its own host says, by any name of the host, with rd
// for what the Registry leaves to the reader. Credentials go only to their own host and the token
// service it names: a mirror never gets those of the registry it mirrors, nor does a host the
// registry redirects to (go-containerregistry sends no Authorization there).
//
// chalkd passes no keychain and holds every password, so it authenticates with Registry documents
// alone. chalkctl and the chalkos controller read documents without the values of Secrets, so a
// Registry's username without a password sends them to their keychain.
func RegistrySources(ref string, regs config.Registries, rd Reader) ([]Source, error) {
	r, err := ParseReference(ref)
	if err != nil {
		return nil, err
	}
	source := func(endpoint, host string) (Source, error) {
		l, _ := regs.Login(host)
		s := Source{Endpoint: endpoint, Auth: authn.Anonymous, Insecure: l.Insecure}
		switch {
		case l.Username != "" && l.Password != "":
			s.Auth = &authn.Basic{Username: l.Username, Password: l.Password}
		case rd.Keychain != nil:
			reg, err := name.NewRegistry(host)
			if err != nil {
				return Source{}, err
			}
			if s.Auth, err = rd.Keychain.Resolve(reg); err != nil {
				return Source{}, fmt.Errorf("the credentials of %s: %w", host, err)
			}
		}
		switch l.CA {
		case "":
		case config.CAFromCluster:
			s.RootCAs = rd.ClusterCAs
			if s.RootCAs == nil {
				s.RootCAs = x509.NewCertPool() // a reader without cluster CAs verifies nothing
			}
		default:
			s.RootCAs = x509.NewCertPool()
			s.RootCAs.AppendCertsFromPEM([]byte(l.CA)) // RegistriesOf parsed it
		}
		if l.ClientCertificate {
			s.Certificate = rd.Certificate
		}
		return s, nil
	}
	var out []Source
	reg := r.Context().RegistryStr()
	for _, e := range regs.Endpoints(reg) {
		u, _ := url.Parse(e) // RegistriesOf checked the endpoint
		s, err := source(e, u.Host)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	s, err := source("", reg)
	if err != nil {
		return nil, err
	}
	return append(out, s), nil
}
