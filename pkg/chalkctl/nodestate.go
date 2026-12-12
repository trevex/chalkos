package chalkctl

import (
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/constants"
	"github.com/chalkos-dev/chalkos/pkg/fencefile"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
)

type nodeStateFlags struct {
	node flavor.NodeFlags
	out  string
}

func (a *app) nodeStateCommand() *cobra.Command {
	var f nodeStateFlags
	cmd := a.command(&cobra.Command{
		Use:         "state <node>",
		Short:       "Write a container node's installed state into a directory",
		Long:        nodeStateLong,
		Example:     nodeStateExample,
		Args:        cli.ExactArgs(1),
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.nodeState(ctx, f, pos[0]) })
	fs := cmd.Flags()
	f.node.ClusterFlags.Register(fs)
	f.node.Secrets.Cluster = &f.node.ClusterFlags
	f.node.Secrets.Register(fs)
	f.node.RegisterRuns(fs)
	fs.StringVar(&f.out, "out", "", "directory to write the state into, which the container mounts at /state; it must not exist or be empty")
	_ = cmd.MarkFlagRequired("out")
	return cmd
}

// nodeState writes into f.out the state an install leaves on the node called name, whose image
// is of the container platform, from the cluster files and the secrets file.
func (a *app) nodeState(ctx context.Context, f nodeStateFlags, name string) error {
	c, err := a.loadCluster(ctx, f.node.ClusterFlags, name)
	if err != nil {
		return err
	}
	if err := c.RequireNodes("node state"); err != nil {
		return err
	}
	if err := c.Node(name); err != nil {
		return err
	}
	nc, md, err := c.Image(name)
	if err != nil {
		return err
	}
	if md.Platform != constants.ContainerPlatform {
		return fmt.Errorf("node %s runs the image %s, built for %s: node state writes the state of container nodes alone; install the node with chalkctl install", name, nc.ImageName, md.Platform)
	}
	rootHash, _ := hex.DecodeString(md.RootHash) // c.Image's Resolve checked it
	// The node starts with the fence the cluster's last command took, as an install seeds it, so it
	// refuses older executors from its first start.
	rec, _, err := a.readRecord(f.node, runsName(c))
	if err != nil {
		return err
	}
	if err := a.checkHandover(rec, runsName(c), f.node); err != nil {
		return err
	}
	secrets, err := a.loadSecrets(ctx, f.node.Secrets)
	if err != nil {
		return err
	}
	now := time.Now()
	if err := sdk.IssuableName(secrets, name, now); err != nil {
		return err
	}
	ct, err := c.ImageContract(name)
	if err != nil {
		return err
	}
	if err := a.checkDeclared(c, &secrets, nc.ImageName, ct); err != nil {
		return err
	}
	d, docs, err := c.Delivery(ctx, name, ct)
	if err != nil {
		return err
	}
	a.warnUnpinned(name, d)
	r := sdk.InstallRequest{Node: name, Documents: docs, Secrets: secrets, Flavors: c.flavors, Now: now}
	s := sdk.NodeStateDir{Path: f.out, RootHash: rootHash}
	if rec != nil && rec.Fence.Generation > 0 {
		s.Fence = &fencefile.Record{Cluster: rec.Fence.Cluster, Generation: rec.Fence.Generation, Executor: cmp.Or(rec.Fence.Executor, a.executor), Accepted: now}
	}
	if err := sdk.NodeState(s, r, ct, d); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s: wrote an installed state for image %s (%s, root hash %s), config %s to %s\n", name, nc.ImageName, md.Platform, md.RootHash[:12], d.Version, f.out)
	return nil
}
