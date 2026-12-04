package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/pki"
)

type nodeRenewFlags struct {
	node          nodeFlags
	ignoreRevoked bool
}

// nodeRenewCommand issues a node a new node certificate from the node CA and delivers it. The node is
// reached even when its certificate expired: its chain is verified without dates, which only
// this command does. The node still verifies chalkctl's certificate as usual.
func (a *app) nodeRenewCommand() *cobra.Command {
	// The certificate names the node's addresses, which only its config gives.
	f := nodeRenewFlags{node: nodeFlags{needs: "node renew"}}
	cmd := a.command(&cobra.Command{
		Use:         "renew <node>",
		Short:       "Issue a node a new node certificate, also once its own expired",
		Long:        nodeRenewLong,
		Example:     nodeRenewExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeRenew(ctx, f, pos) })
	f.node.Register(cmd.Flags())
	f.node.RegisterRuns(cmd.Flags())
	cmd.Flags().BoolVar(&f.ignoreRevoked, "ignore-revoked", false, "renew without asking whether the node is revoked")
	return cmd
}

func (a *app) nodeRenew(ctx context.Context, f nodeRenewFlags, pos []string) error {
	t, err := a.target(ctx, f.node, pos[0])
	if err != nil {
		return err
	}
	// With --ignore-revoked the revocations are refreshed through the other nodes too.
	read := []string{t.name}
	if f.ignoreRevoked {
		read = t.nodes.names()
	}
	ctx, fz, err := a.oneOff(ctx, t.nodes, f.node.NodeFlags, "node renew", read...)
	if err != nil {
		return err
	}
	defer fz.Close()
	var before refreshes
	if f.ignoreRevoked {
		before = a.revokedBefore(ctx, t.nodes, []string{t.name}, false)
	} else {
		if err := a.admitAll(ctx, t, "node renew issues it a node certificate", false); err != nil {
			return err
		}
	}
	names, err := t.cluster.certNames(t.name)
	if err != nil {
		return err
	}
	conn, err := dialNode(t, true)
	if err != nil {
		return err
	}
	defer conn.Close()
	nodeCA, err := t.secrets.NodeCAOf(t.cluster.name)
	if err != nil {
		return err
	}
	cert, err := pki.IssueNode(nodeCA, names, time.Now())
	if err != nil {
		return err
	}
	err = a.deliverNodeCertificate(ctx, conn, t, cert)
	if f.ignoreRevoked {
		// The certificate may have reached the node although its delivery failed.
		err = errors.Join(err, a.refreshAndRecord(ctx, f.node.Secrets, t.nodes, before, recordedOf(t)))
	}
	return err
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
