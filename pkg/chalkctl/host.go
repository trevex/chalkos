package chalkctl

import (
	"context"
	"crypto/tls"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/pki"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// host is chalkctl's environment as its flavor plugins use it.
type host struct{ a *app }

var _ flavor.Host = host{}

func (h host) Stdout() io.Writer        { return h.a.stdout }
func (h host) Stderr() io.Writer        { return h.a.stderr }
func (h host) Table() *tabwriter.Writer { return h.a.table() }

func (h host) Confirm(ctx context.Context, what, typed string) error {
	return h.a.confirm(ctx, what, typed)
}

func (h host) Command(cmd *cobra.Command, run func(flavor.Host, context.Context, []string) error) *cobra.Command {
	return h.a.command(cmd, func(a *app, ctx context.Context, args []string) error { return run(host{a}, ctx, args) })
}

func (h host) Cluster(ctx context.Context, f flavor.ClusterFlags) (flavor.Cluster, error) {
	c, err := h.a.loadCluster(ctx, f)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Target addresses the node with the secrets file or a client file.
func (h host) Target(ctx context.Context, f flavor.NodeFlags, name string) (flavor.Target, error) {
	t, err := h.a.clientTarget(ctx, nodeFlags{NodeFlags: f}, name)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Nodes reaches the nodes with the secrets file or a client file.
func (h host) Nodes(ctx context.Context, f flavor.NodeFlags, via string) (sdkflavor.Nodes, error) {
	return h.a.reach(ctx, nodeFlags{NodeFlags: f}, via, true)
}

// Fence takes the run lock and a one-off's token over the nodes of read, every node the flags
// reach without them.
func (h host) Fence(ctx context.Context, f flavor.NodeFlags, one, what string, read []string) (context.Context, func(), error) {
	s, err := h.a.reach(ctx, nodeFlags{NodeFlags: f}, one, true)
	if err != nil {
		return ctx, nil, err
	}
	if read == nil {
		read = s.names()
	}
	ctx, fz, err := h.a.oneOff(ctx, s, f, what, read...)
	if err != nil {
		return ctx, nil, err
	}
	return ctx, fz.Close, nil
}

func (h host) Secrets(ctx context.Context, f flavor.SecretsFlags) (clustersecrets.Secrets, error) {
	return h.a.loadSecrets(ctx, f)
}

// ClientTLS is the TLS config of the secrets file or a client file.
func (h host) ClientTLS(ctx context.Context, f flavor.NodeFlags) (*tls.Config, pki.Role, error) {
	c, err := h.a.loadCredentials(ctx, f.Secrets, f.Config)
	if err != nil {
		return nil, "", err
	}
	roots, err := c.roots()
	if err != nil {
		return nil, "", err
	}
	return &tls.Config{Certificates: []tls.Certificate{*c.cert}, RootCAs: roots, MinVersion: tls.VersionTLS12}, c.role(), nil
}

// The methods below make a cluster, a target and a nodeSet what plugins see of them.
var (
	_ flavor.Cluster  = (*cluster)(nil)
	_ flavor.Target   = (*target)(nil)
	_ sdkflavor.Nodes = nodeSet{}
)

func (c *cluster) Name() string { return c.name }

func (c *cluster) InventoryName() string {
	if c.Partial() {
		return ""
	}
	return c.inv.Name
}

// Documents returns the documents the cluster holds for the node, not a copy: plugins only read
// them.
func (c *cluster) Documents(name string) ([]config.Document, error) {
	if c.Partial() {
		return nil, nil
	}
	nc, err := c.config(name)
	if err != nil {
		return nil, err
	}
	return nc.Documents, nil
}

func (t *target) Name() string                                { return t.name }
func (t *target) Cluster() flavor.Cluster                     { return t.cluster }
func (t *target) Dial() (*client.Conn, error)                 { return dialInstalled(t) }
func (t *target) Call(fn func(conn *client.Conn) error) error { return callNode(t, fn) }
func (t *target) Nodes() sdkflavor.Nodes                      { return t.nodes }

func (s nodeSet) Cluster() sdkflavor.Cluster { return s.cluster }
