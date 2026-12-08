package chalkctl

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
)

type nodeRenewFlags struct {
	node          nodeFlags
	ignoreRevoked bool
}

// nodeRenewCommand issues a node a new node certificate from its cluster's node CA and delivers
// it, or, without a node, every node of the cluster whose certificate is in its renewal window. The
// node is reached even when its certificate expired: its chain is verified without dates, which
// only this command and node certificate do. The node still verifies chalkctl's certificate as
// usual.
func (a *app) nodeRenewCommand() *cobra.Command {
	// The certificate names the node's addresses, which only its config gives.
	f := nodeRenewFlags{node: nodeFlags{needs: "node renew"}}
	cmd := a.command(&cobra.Command{
		Use:         "renew [<node>]",
		Short:       "Issue a node, or the due nodes of a cluster, a new node certificate, also once its own expired",
		Long:        nodeRenewLong,
		Example:     nodeRenewExample,
		Args:        cli.RangeArgs(0, 1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeRenew(ctx, f, pos) })
	f.node.Register(cmd.Flags())
	f.node.RegisterRuns(cmd.Flags())
	cmd.Flags().BoolVar(&f.ignoreRevoked, "ignore-revoked", false, "renew a node whose certificate its name's cutoff revokes; the cutoff moves past the new certificate, so it stays revoked")
	return cmd
}

func (a *app) nodeRenew(ctx context.Context, f nodeRenewFlags, pos []string) error {
	if len(pos) == 1 {
		t, err := a.target(ctx, f.node, pos[0])
		if err != nil {
			return err
		}
		return a.renewNodes(ctx, f, t.nodes, []string{t.name}, false)
	}
	s, err := a.reach(ctx, f.node, "", false)
	if err != nil {
		return err
	}
	var due []string
	now := time.Now()
	for _, name := range s.names() {
		leaf, err := servedCertificate(ctx, s, name)
		if err != nil {
			return err
		}
		if at := pki.RenewAt(leaf); now.Before(at) {
			fmt.Fprintf(a.stdout, "%s: not due until %s\n", name, at.UTC().Format(time.RFC3339))
			continue
		}
		due = append(due, name)
	}
	if len(due) == 0 {
		return nil
	}
	return a.renewNodes(ctx, f, s, due, true)
}

// servedCertificate is the node certificate the node presents, read without dates as node renew
// reaches a node.
func servedCertificate(ctx context.Context, s nodeSet, name string) (*x509.Certificate, error) {
	t, err := s.target(name)
	if err != nil {
		return nil, err
	}
	conn, err := dialNode(t, true)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if _, err := conn.Info(ctx, &nodev1.InfoRequest{}); err != nil {
		return nil, flavor.Named(name, err)
	}
	return conn.PeerCertificates()[0], nil
}

// renewNodes issues each node of names a new node certificate from the node CA of its cluster and
// delivers it, one node after the other, as a one-off over those nodes; due says the certificates
// were due, and with it each renewal names when.
func (a *app) renewNodes(ctx context.Context, f nodeRenewFlags, s nodeSet, names []string, due bool) error {
	if err := deliver.RetiredListed(s.cluster.Cluster, *s.creds.secrets); err != nil {
		return err
	}
	// With --ignore-revoked a moved cutoff is pushed to the other nodes too.
	read := names
	if f.ignoreRevoked {
		read = s.names()
	}
	ctx, fz, err := a.oneOff(ctx, s, f.node.NodeFlags, "node renew", read...)
	if err != nil {
		return err
	}
	defer fz.Close()
	var errs []error
	for _, name := range names {
		t, err := s.target(name)
		if err == nil {
			err = a.renewNode(ctx, f, t, due)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// renewNode renews the node t's certificate.
func (a *app) renewNode(ctx context.Context, f nodeRenewFlags, t *target, due bool) error {
	names, err := t.cluster.CertNames(t.name)
	if err != nil {
		return err
	}
	now := time.Now()
	if err := sdk.IssuableName(t.secrets, t.name, now); err != nil {
		return err
	}
	conn, err := dialNode(t, true)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Info(ctx, &nodev1.InfoRequest{}); err != nil {
		return flavor.Named(t.name, err)
	}
	revoked, err := deliver.CheckCutoff(ctx, conn, t.creds.secrets, t.name, f.ignoreRevoked)
	if err != nil {
		return err
	}
	nodeCA, err := t.secrets.NodeCAOf(t.cluster.name)
	if err != nil {
		return err
	}
	dueFrom := pki.RenewAt(conn.PeerCertificates()[0])
	cert, err := pki.IssueNode(nodeCA, names, now)
	if err != nil {
		return err
	}
	if revoked != nil {
		// The cutoff moves past the new certificate before the node gets it.
		leaf, err := pki.ParseCertificate([]byte(cert.Certificate))
		if err != nil {
			return err
		}
		if _, err := a.moveCutoff(ctx, f.node.Secrets, t, pki.IssuedAt(leaf)); err != nil {
			return err
		}
		// The other nodes refuse the new certificate only once they hold the moved cutoff, so
		// they get it first; one that does not answer gets it with its next delivery.
		r, err := runsetup.PushTrust(ctx, t.nodes, t.nodes.cluster.name, t.secrets, t.nodes.names())
		if err != nil {
			return err
		}
		a.sayPushed(r)
		if err := r.Refused(); err != nil {
			return err
		}
	}
	err = a.deliverNodeCertificate(ctx, conn, t, cert)
	// The renewal is reported once the node took the certificate.
	if err == nil && due {
		fmt.Fprintf(a.stdout, "renewed %s: its certificate was due from %s\n", t.name, dueFrom.UTC().Format(time.RFC3339))
	}
	return err
}

// nodeCertificateCommand prints the certificate a node presents: its subject and issuer, when it
// starts, when it was issued, when it expires and when it is renewed.
func (a *app) nodeCertificateCommand() *cobra.Command {
	var f nodeFlags
	var output flavor.Output
	cmd := a.command(&cobra.Command{
		Use:         "certificate <node>",
		Short:       "Show the node certificate a node presents",
		Long:        nodeCertificateLong,
		Example:     nodeCertificateExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.Reader}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error {
		return a.nodeCertificate(ctx, f, output, pos[0])
	})
	f.RegisterClient(cmd.Flags())
	output.Register(cmd.Flags())
	return cmd
}

// certificateView is what node certificate prints.
type certificateView struct {
	Subject   string    `json:"subject"`
	Issuer    string    `json:"issuer"`
	NotBefore time.Time `json:"notBefore"`
	IssuedAt  time.Time `json:"issuedAt"`
	NotAfter  time.Time `json:"notAfter"`
	RenewAt   time.Time `json:"renewAt"`
}

func (a *app) nodeCertificate(ctx context.Context, f nodeFlags, output flavor.Output, name string) error {
	t, err := a.clientTarget(ctx, f, name)
	if err != nil {
		return err
	}
	// An expired certificate is shown too, as node renew reaches its node.
	conn, err := dialNode(t, true)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Info(ctx, &nodev1.InfoRequest{}); err != nil {
		return flavor.Named(name, err)
	}
	leaf := conn.PeerCertificates()[0]
	v := certificateView{
		Subject: leaf.Subject.String(), Issuer: leaf.Issuer.String(), NotBefore: leaf.NotBefore.UTC(),
		IssuedAt: pki.IssuedAt(leaf).UTC(), NotAfter: leaf.NotAfter.UTC(), RenewAt: pki.RenewAt(leaf).UTC(),
	}
	if output.JSON() {
		return flavor.WriteJSON(a.stdout, v)
	}
	skew := strings.TrimSuffix(pki.ClockSkew.String(), "0m0s")
	fmt.Fprintf(a.stdout, "subject     %s\nissuer      %s\n", v.Subject, v.Issuer)
	fmt.Fprintf(a.stdout, "notBefore   %s   (backdated %s for clock skew)\n", v.NotBefore.Format(time.RFC3339), skew)
	fmt.Fprintf(a.stdout, "issuedAt    %s   (notBefore + %s)\n", v.IssuedAt.Format(time.RFC3339), skew)
	fmt.Fprintf(a.stdout, "notAfter    %s   renewal from %s\n", v.NotAfter.Format(time.RFC3339), v.RenewAt.Format(time.RFC3339))
	return nil
}

// deliverNodeCertificate delivers the node certificate cert to the node t and says until when it
// is valid.
func (a *app) deliverNodeCertificate(ctx context.Context, conn *client.Conn, t *target, cert pki.CertKey) error {
	resp, err := conn.ApplyConfig(client.Unbounded(ctx), &nodev1.ApplyConfigRequest{
		NodeCertificate: []byte(cert.Certificate),
		NodeKey:         []byte(cert.Key),
	})
	if err != nil {
		return &flavor.NodeError{Node: t.name, Err: fmt.Errorf("deliver the node certificate of %s: %w", t.name, err), Named: true}
	}
	a.warnDelivery(t.name, resp)
	leaf, err := pki.ParseCertificate([]byte(cert.Certificate))
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s serves a new node certificate; it expires %s\n", t.name, leaf.NotAfter.UTC().Format(time.RFC3339))
	return nil
}
