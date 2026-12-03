package chalkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/fleet"
	"github.com/trevex/chalkos/pkg/strs"
)

// loadFleet reads the fleet documents --inventory or $CHALKOSINVENTORY names, or else
// ./chalkos.yaml; nil without any.
func (a *app) loadFleet(ctx context.Context, f flavor.ClusterFlags) (*fleet.Set, error) {
	path := f.Path()
	if path == "" {
		switch _, err := os.Stat(fleet.DefaultFile); {
		case errors.Is(err, fs.ErrNotExist):
			if f.Cluster != "" {
				return nil, cli.Usagef("--cluster names a cluster of fleet documents; pass --inventory")
			}
			return nil, nil
		case err != nil:
			return nil, err
		}
		path = fleet.DefaultFile
	}
	return fleet.Load(ctx, path, a.sdk.NodeDocuments)
}

// chooseCluster is the cluster a command that operates one cluster runs on: the one --cluster
// names, else the cluster of the nodes it names, else the fleet's only cluster (of the flavor
// f.Flavor names, when set).
func chooseCluster(set *fleet.Set, f flavor.ClusterFlags, nodes []string) (*fleet.Cluster, error) {
	if f.Cluster != "" {
		c, err := set.Cluster(f.Cluster)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			if other, err := set.NodeCluster(n); err == nil && other != c {
				return nil, fmt.Errorf("%s is a node of cluster %s, not of %s", n, other.Name(), c.Name())
			}
		}
		return c, nil
	}
	var named []*fleet.Cluster
	for _, n := range nodes {
		if c, err := set.NodeCluster(n); err == nil && !slices.Contains(named, c) {
			named = append(named, c)
		}
	}
	switch {
	case len(named) == 1:
		return named[0], nil
	case len(named) > 1:
		return nil, cli.Usagef("%s are nodes of the clusters %s; name the nodes of one cluster, or pass --cluster", strs.And(nodes), strs.And(clusterNames(named)))
	}
	candidates := set.Clusters
	if f.Flavor != "" {
		candidates = slices.DeleteFunc(slices.Clone(candidates), func(c *fleet.Cluster) bool { return c.Spec.Flavor != f.Flavor })
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("the fleet has no cluster of the flavor %s", f.Flavor)
	}
	return nil, cli.Usagef("the fleet has the clusters %s; name one with --cluster", strs.And(clusterNames(candidates)))
}

// clusterNames are the names of the clusters.
func clusterNames(clusters []*fleet.Cluster) []string {
	var names []string
	for _, c := range clusters {
		names = append(names, c.Name())
	}
	return names
}

// perCluster runs run once per cluster of a command over the fleet: the cluster --cluster names,
// else those of the nodes named, else every cluster, in dependsOn order. run gets the named nodes
// of its cluster, none when none were named, and f names its cluster while it runs. With more
// than one cluster, and unless quiet, a header line goes before each cluster's output. Without
// fleet documents it runs once, on the partial cluster.
func (a *app) perCluster(ctx context.Context, f *flavor.ClusterFlags, nodes []string, quiet bool, run func(nodes []string) error) error {
	set, err := a.loadFleet(ctx, *f)
	if err != nil {
		return err
	}
	if set == nil {
		return run(nodes)
	}
	var chosen []*fleet.Cluster
	switch {
	case f.Cluster != "" || len(nodes) > 0:
		for _, name := range set.ClusterNames() {
			c, _ := set.Cluster(name)
			if f.Cluster == name || f.Cluster == "" && slices.ContainsFunc(nodes, func(n string) bool { return c.Pool(n) != nil }) {
				chosen = append(chosen, c)
			}
		}
		if f.Cluster != "" && len(chosen) == 0 {
			_, err := set.Cluster(f.Cluster)
			return err
		}
		for _, n := range nodes {
			// A node of no cluster: a fleet of one cluster names it in that cluster's refusal.
			if _, err := set.NodeCluster(n); err != nil && f.Cluster == "" && len(set.Clusters) != 1 {
				return err
			}
		}
		if len(chosen) == 0 {
			chosen = set.Clusters
		}
	default:
		chosen = set.Clusters
	}
	saved := f.Cluster
	defer func() { f.Cluster = saved }()
	for _, c := range chosen {
		f.Cluster = c.Name()
		if len(chosen) > 1 && !quiet {
			fmt.Fprintf(a.stdout, "cluster %s (%s)\n", c.Name(), cmp.Or(c.Spec.Flavor, "plain"))
		}
		mine := slices.DeleteFunc(slices.Clone(nodes), func(n string) bool { return c.Pool(n) == nil })
		if len(nodes) > 0 && len(chosen) == 1 {
			// The nodes of no cluster, or of another than --cluster's: loadCluster names them.
			mine = nodes
		}
		if err := run(mine); err != nil {
			if len(chosen) > 1 {
				return fmt.Errorf("cluster %s: %w", c.Name(), err)
			}
			return err
		}
	}
	return nil
}

// fleetSecretsPath is the secrets file the Fleet names, absolute; empty when it names none. A
// Fleet whose secrets are elsewhere is refused: chalkctl reads files alone.
func fleetSecretsPath(set *fleet.Set) (string, error) {
	src := set.Fleet.Spec.Secrets
	switch {
	case src == nil:
		return "", nil
	case src.SecretRef != nil:
		return "", fmt.Errorf("Fleet %s: spec.secrets.secretRef names a Kubernetes Secret, which only the chalkos controller reads; give chalkctl the secrets file with --secrets", set.Fleet.Name)
	case src.OpenBao != nil:
		return "", fmt.Errorf("Fleet %s: spec.secrets.openbao names an OpenBao store, which chalkctl does not read; give chalkctl the secrets file with --secrets", set.Fleet.Name)
	case src.File == nil:
		return "", nil
	}
	return src.File.Path, nil
}
