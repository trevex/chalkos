package chalkd

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/materials"

	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// trustFor returns the cluster CAs the node is to trust after the request: those of the trust
// bundle delivered, checked as NodeCertificate.ReplaceTrust does, or else its own.
func (s *Server) trustFor(ctx context.Context, delivered *nodev1.TrustBundle) (string, error) {
	switch {
	case delivered == nil:
		return s.clusterCAs(), nil
	case s.Certificate == nil:
		return "", rpc.Errorf(connect.CodeFailedPrecondition, "the node serves no node certificate the cluster CAs would verify")
	}
	if err := s.Certificate.CheckTrust(delivered, peerOf(ctx)...); err != nil {
		return "", err
	}
	return pki.Bundle(string(delivered.GetClusterCa())), nil
}

// checkMaterialsTrust refuses materials of another cluster than the one the node belongs to once
// the delivery is applied, and a node issuer among them that is not one the node trusts: a node
// holds the key of its own cluster's node issuer alone. delivered is the trust bundle of the
// request, nil for the node's own.
func (s *Server) checkMaterialsTrust(m *nodev1.Materials, delivered *nodev1.TrustBundle) error {
	if m == nil {
		return s.checkHeldNodeIssuer(delivered)
	}
	var t *trust
	switch {
	case delivered != nil:
		var err error
		if t, err = trustOf(delivered); err != nil {
			return rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
		}
	case s.Certificate != nil:
		t = s.Certificate.trust.Load()
	default:
		return nil
	}
	return t.checkMaterials(m)
}

// checkHeldNodeIssuer refuses a trust bundle, delivered without materials, that leaves out the node
// issuer the node's materials hold: the node would go on issuing node certificates with a node
// issuer its peers no longer accept. Node issuers are told apart by their keys.
func (s *Server) checkHeldNodeIssuer(delivered *nodev1.TrustBundle) error {
	if delivered == nil {
		return nil
	}
	held, err := materials.Read(materialsDir(s.Paths.StateDir), materials.NodeIssuer)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cert, err := pki.ParseCertificate(held.Cert)
	if err != nil {
		return fmt.Errorf("the node issuer the node's materials hold: %w", err)
	}
	t, err := trustOf(delivered)
	if err != nil {
		return rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
	}
	if !t.issues(cert) {
		return rpc.Errorf(connect.CodeInvalidArgument, "the node's materials hold the node issuer %s, which the trust bundle leaves out; deliver its new node issuer first, with chalkctl config apply --materials", cert.Subject.CommonName)
	}
	return nil
}

// checkMaterials refuses materials of another cluster than the trust's and a node issuer among them
// that is not one of its node issuers.
func (t *trust) checkMaterials(m *nodev1.Materials) error {
	if m == nil || t.cluster == "" {
		return nil
	}
	if m.GetCluster() != t.cluster {
		return rpc.Errorf(connect.CodeFailedPrecondition, "the materials are of cluster %s, but the node belongs to cluster %s", m.GetCluster(), t.cluster)
	}
	for _, mat := range m.GetMaterials() {
		if mat.GetName() != materials.NodeIssuer {
			continue
		}
		cert, err := pki.ParseCertificate(mat.GetCurrent())
		if err != nil {
			return rpc.Errorf(connect.CodeInvalidArgument, "the material nodeIssuer: %w", err)
		}
		if !t.issues(cert) {
			return rpc.Errorf(connect.CodeInvalidArgument, "the material nodeIssuer is %s, which is not a node issuer of cluster %s the node trusts", cert.Subject.CommonName, t.cluster)
		}
	}
	return nil
}

// peerOf returns the verified client certificate of the call, if there is one.
func peerOf(ctx context.Context) []*x509.Certificate {
	if peer := rpc.Peer(ctx); peer != nil {
		return []*x509.Certificate{peer}
	}
	return nil
}

// checkNodeCertificate refuses a delivered node certificate before anything changes, as
// NodeCertificate.Replace would; none delivered passes.
func (s *Server) checkNodeCertificate(chain, key []byte) error {
	if len(chain) == 0 && len(key) == 0 {
		return nil
	}
	if s.Certificate == nil {
		return rpc.Errorf(connect.CodeFailedPrecondition, "the node serves no node certificate to replace")
	}
	if err := s.Certificate.Check(string(chain), string(key), time.Now()); err != nil {
		return rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
	}
	return nil
}
