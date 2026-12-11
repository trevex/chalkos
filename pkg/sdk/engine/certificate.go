package engine

import (
	"context"
	"crypto/x509"
	"errors"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// Renewer issues node certificates for a run: the engine renews a node's certificate within its
// renewal window after the node's other steps, when the cluster's flavor holds no node issuer to
// renew them itself.
type Renewer interface {
	// Renew issues the node a certificate and key, PEM, in place of the one it holds: a renewer
	// refuses a node whose certificate its trust revokes. checked is the certificate the node
	// presented to that check, nil where the renewer checked none; the run then delivers the new
	// key only to a node that presents it.
	Renew(ctx context.Context, node string) (cert, key []byte, checked *x509.Certificate, err error)
}

// CheckPeer refuses the node on conn unless it presents checked, the certificate a renewer checked
// against the node's revocation cutoff: a later connection by the node's name may reach another
// instance that the cluster still trusts but the check never saw, which must not get the new key.
func CheckPeer(ctx context.Context, conn *client.Conn, checked *x509.Certificate) error {
	// The TLS handshake happens with the first call.
	if _, err := conn.Info(ctx, &nodev1.InfoRequest{}); err != nil {
		return err
	}
	if peer := conn.PeerCertificates(); len(peer) == 0 || !peer[0].Equal(checked) {
		return errors.New("the node answering the delivery presents another certificate than the one checked against its name's cutoff; its new key is not sent")
	}
	return nil
}

// NotRenewed is the error a Renewer returns to leave a node's certificate as it is: the run warns
// with Reason and goes on with the node and the others.
type NotRenewed struct{ Reason string }

func (e *NotRenewed) Error() string { return e.Reason }

// renewAfter renews the node's certificate once its steps are done, unless the run leaves it on
// trial, when chalkd takes no other delivery. A node that refuses the certificate for its state,
// as one that runs no config, keeps its old one with a warning: the next run renews it.
func (e *Engine) renewAfter(ctx context.Context, n *node) error {
	e.mu.Lock()
	r := e.nodeRecord(n.name)
	onTrial := r != nil && r.State == Trial
	e.mu.Unlock()
	if onTrial {
		return nil
	}
	err := e.ensureCertificate(ctx, n)
	if connect.CodeOf(err) == connect.CodeFailedPrecondition {
		if _, fenced := Fenced(err); !fenced {
			e.warn("%s: node certificate not renewed: %v; the next run renews it", n.name, err)
			return nil
		}
	}
	return err
}

// ensureCertificate gives the node a new node certificate when the one its status reports, as the
// plan read it, is within its renewal window, two thirds into its lifetime as pki.RenewAt has it.
// A node whose status names no dates, a run without a Renewer and a node the Renewer answers
// NotRenewed for are left alone. A resume reads the node's status anew, so a certificate the
// resumed run delivered is not due and is not issued again.
func (e *Engine) ensureCertificate(ctx context.Context, n *node) error {
	if e.Renewer == nil {
		return nil
	}
	// A plan that did not read the node's status, as a delivery to one node's, reads it here.
	if n.status == nil {
		if err := e.call(ctx, n.name, flavor.Fetch(&n.status, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
			return conn.Status(ctx, &nodev1.StatusRequest{})
		})); err != nil {
			return err
		}
	}
	var cert *nodev1.CertificateStatus
	for _, c := range n.status.GetCertificates() {
		if c.GetName() == client.NameNode {
			cert = c
		}
	}
	if cert.GetNotBefore() == nil || cert.GetNotAfter() == nil {
		return nil
	}
	due := pki.RenewAt(&x509.Certificate{NotBefore: cert.GetNotBefore().AsTime(), NotAfter: cert.GetNotAfter().AsTime()})
	if time.Now().Before(due) {
		return nil
	}
	chain, key, checked, err := e.Renewer.Renew(ctx, n.name)
	if skip := (*NotRenewed)(nil); errors.As(err, &skip) {
		e.warn("%s", skip.Reason)
		return nil
	}
	if err != nil {
		return flavor.Named(n.name, err)
	}
	leaf, err := pki.ParseCertificate(chain)
	if err != nil {
		return flavor.Named(n.name, err)
	}
	e.mu.Lock()
	state := Pending
	if r := e.nodeRecord(n.name); r != nil {
		state = r.State
	}
	e.mu.Unlock()
	if err := e.dispatch(ctx, n, state, "ensure-certificate", &Expect{Certificate: pki.Fingerprint(leaf.Raw)}); err != nil {
		return err
	}
	err = e.call(ctx, n.name, func(conn *client.Conn) error {
		if checked != nil {
			if err := CheckPeer(ctx, conn, checked); err != nil {
				return err
			}
		}
		_, err := conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{NodeCertificate: chain, NodeKey: key})
		return err
	})
	if _, fenced := Fenced(err); fenced {
		e.noteFenced(err)
	}
	if err != nil {
		return flavor.Named(n.name, err)
	}
	e.say("%s: renewed its node certificate, due since %s", n.name, due.UTC().Format(time.RFC3339))
	return nil
}
