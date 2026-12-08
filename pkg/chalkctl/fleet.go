package chalkctl

import (
	"cmp"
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

// loadFleet reads the fleet documents --fleet or $CHALKOSFLEET names, or else
// ./chalkos.yaml, once per command; nil without any.
func (a *app) loadFleet(ctx context.Context, f flavor.ClusterFlags) (*fleet.Set, error) {
	path := f.Path()
	if path == "" {
		switch _, err := os.Stat(fleet.DefaultFile); {
		case errors.Is(err, fs.ErrNotExist):
			if f.Cluster != "" {
				return nil, cli.Usagef("--cluster names a cluster of fleet documents; pass --fleet")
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
	if set, ok := a.fleets[abs]; ok {
		return set, nil
	}
	set, err := fleet.Load(ctx, path, a.sdk.NodeDocuments)
	if err == nil && a.fleets != nil {
		a.fleets[abs] = set
	}
	return set, err
}

// fleetSecrets decides once, before cmd runs, whether its secrets file is the one the Fleet
// names, and sets --secrets to it then, so every part of the command reads the same credentials.
// The secrets file grants every key of the cluster, so the Fleet's comes last: after --secrets
// and, for a command that takes a client file, after --config, $CHALKOSCONFIG and the default
// client file. A Fleet whose secrets chalkctl does not read is refused then.
func (a *app) fleetSecrets(ctx context.Context, cmd *cobra.Command) error {
	secrets, docs := cmd.Flags().Lookup("secrets"), cmd.Flags().Lookup("fleet")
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
	// A command reports fleet documents it cannot read itself, as it reads them too.
	set, err := a.loadFleet(ctx, flavor.ClusterFlags{Fleet: docs.Value.String()})
	if err != nil || set == nil {
		return nil
	}
	path, err := fleetSecretsPath(set)
	if err != nil || path == "" {
		return err
	}
	return secrets.Value.Set(path)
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
	chosen, err := chosenClusters(set, *f, nodes)
	if err != nil {
		return err
	}
	saved := f.Cluster
	defer func() { f.Cluster, f.Picked = saved, false }()
	for _, c := range chosen {
		f.Cluster, f.Picked = c.Name(), saved == ""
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

// chosenClusters are the clusters a command over the fleet runs, in dependsOn order: the one
// --cluster names, else those of the nodes named, else every cluster. A node no pool lists is
// refused, but on a fleet of one cluster, whose refusal names it.
func chosenClusters(set *fleet.Set, f flavor.ClusterFlags, nodes []string) ([]*fleet.Cluster, error) {
	if f.Cluster == "" && len(nodes) == 0 {
		return set.Clusters, nil
	}
	var chosen []*fleet.Cluster
	for _, c := range set.Clusters {
		if f.Cluster == c.Name() || f.Cluster == "" && slices.ContainsFunc(nodes, func(n string) bool { return c.Pool(n) != nil }) {
			chosen = append(chosen, c)
		}
	}
	if f.Cluster != "" && len(chosen) == 0 {
		_, err := set.Cluster(f.Cluster)
		return nil, err
	}
	for _, n := range nodes {
		if _, err := set.NodeCluster(n); err != nil && f.Cluster == "" && len(set.Clusters) != 1 {
			return nil, cli.Usagef("%v", err)
		}
	}
	if len(chosen) == 0 {
		chosen = set.Clusters
	}
	return chosen, nil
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

// unlockedNodes counts the nodes a run of the clusters f chooses takes without a node named: every
// node of each but the locked ones; none without fleet documents.
func (a *app) unlockedNodes(ctx context.Context, f flavor.ClusterFlags) (int, error) {
	set, err := a.loadFleet(ctx, f)
	if err != nil || set == nil {
		return 0, err
	}
	chosen, err := chosenClusters(set, f, nil)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range chosen {
		for _, name := range c.NodeNames() {
			if !c.Pool(name).Spec.Machines[name].Locked {
				n++
			}
		}
	}
	return n, nil
}

// rolloutTrial is the trial a delivery to the nodes takes without --try: the shortest of their
// rollouts' trials when each node's rollout has one, else none.
func (c *cluster) rolloutTrial(nodes []string) time.Duration {
	if c.Partial() || len(nodes) == 0 {
		return 0
	}
	var shortest time.Duration
	for _, n := range nodes {
		if c.Fleet().Pool(n) == nil {
			return 0
		}
		d, err := time.ParseDuration(c.Fleet().Rollout(n).Trial)
		if err != nil {
			return 0
		}
		if shortest == 0 || d < shortest {
			shortest = d
		}
	}
	return shortest
}

// rolloutMaxUnavailable is how many of the nodes an upgrade takes down at once without
// --max-unavailable: the smallest of their rollouts' maxUnavailable, else 1.
func (c *cluster) rolloutMaxUnavailable(nodes []string) int {
	smallest := 0
	if !c.Partial() {
		for _, n := range nodes {
			if c.Fleet().Pool(n) == nil {
				continue
			}
			if m := c.Fleet().Rollout(n).MaxUnavailable; m > 0 && (smallest == 0 || m < smallest) {
				smallest = m
			}
		}
	}
	return max(smallest, 1)
}
