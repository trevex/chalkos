package runsetup

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// Renews reports whether a run renews the node certificates of the cluster from Secrets' node
// issuer: not without Secrets, nor without cluster files, which give the names a certificate is
// for, nor for a cluster whose flavor holds the node issuer to renew its nodes' certificates
// itself, as Kubernetes shares it with its control planes: an image of the cluster that shares
// nodeIssuer with its key, or one whose contract cannot be read.
func (s *Setup) Renews() bool {
	if s.Secrets == nil || s.Cluster.Partial() {
		return false
	}
	for _, name := range s.Cluster.NodeNames() {
		ct, err := s.Cluster.ImageContract(name)
		if err != nil {
			return false
		}
		d, err := ct.Declarations()
		if err != nil {
			return false
		}
		if d != nil && slices.ContainsFunc(d.Shares, func(sh materials.Share) bool { return slices.Contains(sh.Key, materials.NodeIssuer) }) {
			return false
		}
	}
	return true
}

// Renewer issues node certificates from the node issuer of its Setup's Secrets, for a run to renew
// those in their renewal window. A run uses one only where its Setup's Renews holds; without
// Secrets, Renew refuses every node.
type Renewer struct {
	Setup *Setup
	// IgnoreRevoked skips a revoked node's renewal, as a run that reaches revoked nodes does,
	// where the run otherwise fails the node.
	IgnoreRevoked bool
}

var _ engine.Renewer = Renewer{}

// Renew refuses a node whose current certificate was issued before its name's cutoff, as
// deliver.CheckCutoff refuses to reach it: a revoked node gets no certificate that passes the
// cutoff. With IgnoreRevoked it skips the node's renewal instead. The certificate is the one the
// node authenticates with, not the dates its status reports, which a revoked node could make up.
func (r Renewer) Renew(ctx context.Context, node string) ([]byte, []byte, error) {
	cert, key, _, err := r.renew(ctx, node)
	return cert, key, err
}

// renew is Renew that also returns the certificate that passed the cutoff check, nil when the
// node's name has no cutoff.
func (r Renewer) renew(ctx context.Context, node string) (cert, key []byte, checked *x509.Certificate, err error) {
	s := r.Setup
	if s.Secrets == nil {
		return nil, nil, nil, fmt.Errorf("%s: no secrets store holds the node issuer its certificate is issued from", node)
	}
	names, err := s.Cluster.CertNames(node)
	if err != nil {
		return nil, nil, nil, err
	}
	if cutoff, ok := s.Secrets.CutoffOf(node); ok {
		if err := s.Nodes.Call(ctx, node, func(conn *client.Conn) error {
			checked, err = authenticated(ctx, conn)
			return err
		}); err != nil {
			return nil, nil, nil, err
		}
		issued := pki.IssuedAt(checked)
		if issued.Before(cutoff) && r.IgnoreRevoked {
			return nil, nil, nil, &engine.NotRenewed{Reason: node + " is revoked; its certificate is not renewed (--ignore-revoked)"}
		}
		if issued.Before(cutoff) {
			return nil, nil, nil, fmt.Errorf("%s is revoked: its certificate was issued %s, before the cutoff %s; a run renews no revoked node's certificate",
				node, issued.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339))
		}
	}
	now := time.Now()
	if err := sdk.IssuableName(*s.Secrets, node, now); err != nil {
		return nil, nil, nil, err
	}
	issued, err := pki.IssueNode(s.Secrets.NodeIssuer.Current.CertKey(), names, now)
	if err != nil {
		return nil, nil, nil, err
	}
	return []byte(issued.Certificate), []byte(issued.Key), checked, nil
}

// authenticated is the certificate the node on conn authenticates with, read after a call
// because the TLS handshake happens with the first one.
func authenticated(ctx context.Context, conn *client.Conn) (*x509.Certificate, error) {
	if _, err := conn.Info(ctx, &nodev1.InfoRequest{}); err != nil {
		return nil, err
	}
	return conn.PeerCertificates()[0], nil
}

// RenewNode issues the node a new node certificate from the node issuer of Secrets, refusing a
// revoked node and a retired name as Renewer does, and delivers it under the token ctx carries.
// Where the name has a cutoff, only the node that presents the certificate that passed it gets
// the new key, though the delivery dials the node anew. It returns the new certificate.
func (s *Setup) RenewNode(ctx context.Context, node string) (*x509.Certificate, error) {
	cert, key, checked, err := Renewer{Setup: s}.renew(ctx, node)
	if err != nil {
		return nil, err
	}
	leaf, err := pki.ParseCertificate(cert)
	if err != nil {
		return nil, err
	}
	err = s.Nodes.Call(ctx, node, func(conn *client.Conn) error {
		if checked != nil {
			peer, err := authenticated(ctx, conn)
			if err != nil {
				return err
			}
			if !peer.Equal(checked) {
				return errors.New("the node answering the delivery presents another certificate than the one checked against its name's cutoff; its new key is not sent")
			}
		}
		_, err := DeliverNodeCertificate(ctx, conn, node, cert, key)
		return err
	})
	return leaf, err
}

// DeliverNodeCertificate gives the node on conn a new node certificate and its key, PEM.
func DeliverNodeCertificate(ctx context.Context, conn *client.Conn, node string, cert, key []byte) (*nodev1.ApplyConfigResponse, error) {
	resp, err := conn.ApplyConfig(client.Unbounded(ctx), &nodev1.ApplyConfigRequest{NodeCertificate: cert, NodeKey: key})
	if err != nil {
		return nil, &flavor.NodeError{Node: node, Err: fmt.Errorf("deliver the node certificate of %s: %w", node, err), Named: true}
	}
	return resp, nil
}
