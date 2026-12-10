package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// loadDocuments reads the cluster files --file or $CHALKOSFILE names, or else
// ./chalkos.yaml, once per command; nil without any.
func (a *app) loadDocuments(ctx context.Context, f flavor.ClusterFlags) (*fleet.Documents, error) {
	path := f.Path()
	if path == "" {
		switch _, err := os.Stat(fleet.DefaultFile); {
		case errors.Is(err, fs.ErrNotExist):
			if f.Cluster != "" {
				return nil, cli.Usagef("--cluster names a cluster of cluster files; pass --file")
			}
			return nil, nil
		case err != nil:
			return nil, err
		}
		path = fleet.DefaultFile
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if docs, ok := a.documents[abs]; ok {
		return docs, nil
	}
	docs, err := fleet.Load(ctx, path, fleet.Options{Filters: []fleet.Filter{a.sdk.NodeDocuments}, Registry: a.registry})
	if err == nil && a.documents != nil {
		a.documents[abs] = docs
	}
	return docs, err
}

// clusterSecrets decides once, before cmd runs, whether its secrets file is the one the Cluster it
// runs on names, and sets --secrets to it then, so every part of the command reads the same
// credentials. The secrets file grants every key of the cluster, so the Cluster's comes last:
// after --secrets and, for a command that takes a client file, after --config, $CHALKOSCONFIG and
// the default client file. A Cluster whose secrets chalkctl does not read is refused then.
func (a *app) clusterSecrets(ctx context.Context, cmd *cobra.Command) error {
	secrets, docs := cmd.Flags().Lookup("secrets"), cmd.Flags().Lookup("file")
	if secrets == nil || docs == nil || secrets.Changed {
		return nil
	}
	if config := cmd.Flags().Lookup("config"); config != nil {
		if config.Changed || os.Getenv("CHALKOSCONFIG") != "" {
			return nil
		}
		if _, err := os.Stat(defaultConfigPath(a.home)); err == nil {
			return nil
		}
	}
	f := flavor.ClusterFlags{File: docs.Value.String()}
	if cluster := cmd.Flags().Lookup("cluster"); cluster != nil {
		f.Cluster = cluster.Value.String()
	}
	// A command reports cluster files it cannot read, and a cluster it cannot choose, itself, as
	// it reads and chooses them too.
	c, err := a.chosenCluster(ctx, f)
	if err != nil || c == nil {
		return nil
	}
	path, err := clusterSecretsPath(c)
	if err != nil || path == "" {
		return err
	}
	return secrets.Value.Set(path)
}

// chosenCluster is the cluster in the cluster files a command runs on, as chooseCluster picks
// it without nodes; nil without cluster files.
func (a *app) chosenCluster(ctx context.Context, f flavor.ClusterFlags) (*fleet.Cluster, error) {
	docs, err := a.loadDocuments(ctx, f)
	if err != nil || docs == nil {
		return nil, err
	}
	return chooseCluster(docs, f, nil)
}

// clusterName is the cluster a command names: the one --cluster names, else, with cluster files,
// the one $CHALKOSCLUSTER names, which they must declare; empty when neither names one.
func clusterName(docs *fleet.Documents, f flavor.ClusterFlags) (string, error) {
	if f.Cluster != "" {
		return f.Cluster, nil
	}
	name := os.Getenv(fleet.ClusterEnv)
	if name == "" || docs == nil {
		return "", nil
	}
	if !slices.Contains(docs.ClusterNames(), name) {
		return "", fmt.Errorf("$%s names the cluster %s, which the cluster files do not declare; they declare %s", fleet.ClusterEnv, name, strs.And(docs.ClusterNames()))
	}
	return name, nil
}

// chooseCluster is the cluster a command runs on: the one clusterName names, else the
// documents' only Cluster (of the flavor f.Flavor names, when set). A node named that a pool of
// another cluster lists is refused, naming that cluster.
func chooseCluster(docs *fleet.Documents, f flavor.ClusterFlags, nodes []string) (*fleet.Cluster, error) {
	name, err := clusterName(docs, f)
	if err != nil {
		return nil, err
	}
	var c *fleet.Cluster
	if name != "" {
		if c, err = docs.Cluster(name); err != nil {
			return nil, err
		}
	} else {
		var candidates []*fleet.Cluster
		for _, name := range docs.ClusterNames() {
			if o, _ := docs.Cluster(name); f.Flavor == "" || o.Spec.Flavor == f.Flavor {
				candidates = append(candidates, o)
			}
		}
		switch len(candidates) {
		case 0:
			return nil, fmt.Errorf("the documents hold no Cluster of the flavor %s", f.Flavor)
		case 1:
			c = candidates[0]
		default:
			var names []string
			for _, o := range candidates {
				names = append(names, o.Name())
			}
			return nil, cli.Usagef("the documents hold the clusters %s; name one with --cluster or $%s", strs.And(names), fleet.ClusterEnv)
		}
	}
	for _, n := range nodes {
		if other, err := docs.NodeCluster(n); err == nil && other != c {
			return nil, fmt.Errorf("%s is a node of cluster %s, not of %s", n, other.Name(), c.Name())
		}
	}
	return c, nil
}

// clusterSecretsPath is the secrets file the Cluster's spec.secrets.file.path names, absolute;
// empty without one. A Cluster whose secrets are elsewhere is refused: chalkctl reads files alone.
func clusterSecretsPath(c *fleet.Cluster) (string, error) {
	src := c.Spec.Secrets
	switch {
	case src == nil:
		return "", nil
	case src.SecretRef != nil:
		return "", fmt.Errorf("Cluster %s: spec.secrets.secretRef names a Kubernetes Secret, which only the chalkos controller reads; give chalkctl the secrets file with --secrets", c.Name())
	case src.OpenBao != nil:
		return "", fmt.Errorf("Cluster %s: spec.secrets.openbao names an OpenBao store, which chalkctl does not read; give chalkctl the secrets file with --secrets", c.Name())
	}
	return c.SecretsFile(), nil
}

// unlocked are the cluster's nodes but those their pool locks, which a run over the whole
// cluster leaves out; it names each locked node on standard error, with what naming it does.
func (a *app) unlocked(c *cluster, what string) []string {
	var nodes []string
	for _, n := range c.NodeNames() {
		if c.Fleet().Pool(n).Spec.Machines[n].Locked {
			fmt.Fprintf(a.stderr, "%s is locked by %s; name it to %s\n", n, c.Fleet().Declaration(n), what)
			continue
		}
		nodes = append(nodes, n)
	}
	return nodes
}

// pickCluster sets f.Cluster to the cluster the command runs on, as chooseCluster picks it for the
// nodes, so every part of the command, and the command lines it prints, name the same one; without
// cluster files it leaves f as it is.
func (a *app) pickCluster(ctx context.Context, f *flavor.ClusterFlags, nodes []string) error {
	docs, err := a.loadDocuments(ctx, *f)
	if err != nil || docs == nil {
		return err
	}
	c, err := chooseCluster(docs, *f, nodes)
	if err != nil {
		return err
	}
	f.Cluster = c.Name()
	return nil
}

// unlockedNodes counts the nodes a run of the cluster f chooses takes without a node named: every
// node of it but the locked ones; none without cluster files.
func (a *app) unlockedNodes(ctx context.Context, f flavor.ClusterFlags) (int, error) {
	c, err := a.chosenCluster(ctx, f)
	if err != nil || c == nil {
		return 0, err
	}
	n := 0
	for _, name := range c.NodeNames() {
		if !c.Pool(name).Spec.Machines[name].Locked {
			n++
		}
	}
	return n, nil
}

// rolloutTrial is the trial of a config apply to the nodes without --try, as
// fleet.Cluster.RolloutOf gives it; 0 without cluster files.
func (c *cluster) rolloutTrial(nodes []string) time.Duration {
	if c.Partial() {
		return 0
	}
	return c.Fleet().RolloutOf(nodes).Trial
}

// rolloutMaxUnavailable is how many of the nodes an upgrade takes down at once without
// --max-unavailable, as fleet.Cluster.RolloutOf gives it; 1 without cluster files.
func (c *cluster) rolloutMaxUnavailable(nodes []string) int {
	if c.Partial() {
		return 1
	}
	return c.Fleet().RolloutOf(nodes).MaxUnavailable
}
