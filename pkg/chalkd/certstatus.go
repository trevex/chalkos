package chalkd

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// clusterCAs returns the cluster CAs the node trusts.
func (s *Server) clusterCAs() string {
	if s.Certificate != nil {
		return s.Certificate.ClusterCA()
	}
	return string(s.readClusterCA())
}

// trust lists what the node trusts and issues with, by fingerprint.
func (s *Server) trust() []*nodev1.TrustStatus {
	var list []*nodev1.TrustStatus
	if fps, err := pki.Fingerprints(s.clusterCAs()); err == nil {
		list = append(list, &nodev1.TrustStatus{Name: client.NameClusterCA, Fingerprints: fps})
	}
	if s.Certificate != nil {
		if nodeIssuers := s.Certificate.NodeIssuers(); len(nodeIssuers) > 0 {
			// The first node issuer of the trust bundle is the one that issues.
			st := &nodev1.TrustStatus{Name: client.NameNodeIssuer, Issuing: pki.Fingerprint(nodeIssuers[0].Raw)}
			for _, ca := range nodeIssuers {
				st.Fingerprints = append(st.Fingerprints, pki.Fingerprint(ca.Raw))
			}
			list = append(list, st)
		}
	}
	return list
}

// certificates lists every certificate the node holds or issues with what needs doing about it.
func (s *Server) certificates(now time.Time) []*nodev1.CertificateStatus {
	var list []*nodev1.CertificateStatus
	add := func(name string, cert, issuer *x509.Certificate, problem string) {
		list = append(list, certificateStatus(name, cert, issuer, problem))
	}
	if s.Certificate != nil {
		leaf := s.Certificate.Current().Leaf
		problem := leafProblem(leaf, now)
		switch {
		case s.Renewal != nil && s.Renewal.Problem() != "":
			problem = s.Renewal.Problem()
		case problem != "" && (s.Renewal == nil || s.Renewal.Renew == nil):
			// Only a node whose image has an issuer renews it itself.
			problem = cannotRenew(leaf, now, s.nodeName())
		}
		var issuer *x509.Certificate
		if chain := s.Certificate.Current().TLS.Certificate; len(chain) > 1 {
			issuer, _ = x509.ParseCertificate(chain[1])
		}
		add(client.NameNode, leaf, issuer, problem)
	}
	if clusterCAs, err := pki.ParseBundle(s.clusterCAs()); err == nil {
		for _, clusterCA := range clusterCAs {
			problem := caProblem(clusterCA, now, pki.CAWarning)
			if problem != "" {
				problem = client.NameClusterCA + " " + problem
			}
			add(client.NameClusterCA, clusterCA, clusterCA, problem)
		}
	}
	return list
}

func (s *Server) readClusterCA() []byte {
	data, _ := os.ReadFile(filepath.Join(s.Paths.StateDir, installstate.Dir, installstate.CAFile))
	return data
}
