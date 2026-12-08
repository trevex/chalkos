package chalkd

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/nodetrust"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// publishTimeout bounds the restarts that follow a new node certificate.
const publishTimeout = 2 * time.Minute

// nodeDir is where chalkd keeps the node's public trust and certificate for the flavor's services,
// below the loader's run directory: /run/chalkos/node on a node.
func (s *Server) nodeDir() string {
	return filepath.Join(s.Loader.RunDir, filepath.Base(nodetrust.Dir))
}

// PublishNode writes the node's public trust and certificate for the flavor's services, and has
// the node certificate call nodeChanged whenever either changes. A node without a certificate, in
// maintenance mode, publishes nothing.
func (s *Server) PublishNode() error {
	if s.Certificate == nil {
		return nil
	}
	s.Certificate.OnChange(s.nodeChanged)
	return s.writePublicTrust()
}

// writePublicTrust writes the node's cluster CAs, trust and certificate chain to nodeDir.
func (s *Server) writePublicTrust() error {
	var chain strings.Builder
	for _, der := range s.Certificate.Current().TLS.Certificate {
		chain.WriteString(pki.EncodeCertificate(der))
	}
	return nodetrust.Write(s.nodeDir(), s.Certificate.ClusterCA(), s.Certificate.PublicTrust(), chain.String())
}

// nodeChanged publishes the node's new trust or certificate. A new certificate, as a renewal or a
// delivery brings, also renews the copies the units granted node read as credentials, and
// restarts those units, which read credentials only when they start.
func (s *Server) nodeChanged(certificate bool) {
	if err := s.writePublicTrust(); err != nil {
		log.Printf("publish the node's trust: %v", err)
	}
	if !certificate {
		return
	}
	changed, err := s.Loader.GrantMaterials()
	if err != nil {
		log.Printf("grant the node certificate: %v", err)
		return
	}
	if len(changed) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	s.restartGranted(ctx, changed, nil)
}
