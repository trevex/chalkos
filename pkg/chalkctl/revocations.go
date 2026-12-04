package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/strs"
)

// revocationFlavor is a plugin chalkctl knows whose SDK flavor lists revoked nodes, with the flavor's
// name and the plugin's wording of its errors.
type revocationFlavor struct {
	name string
	sdkflavor.Revocation
	advice flavor.RevocationAdvice
}

// revocationOf is the plugin's SDK flavor's Revocation with the plugin's wording; false for a
// flavor without one.
func revocationOf(p flavor.Plugin) (revocationFlavor, bool) {
	r, ok := p.Flavor().(sdkflavor.Revocation)
	if !ok {
		return revocationFlavor{}, false
	}
	adv, _ := p.(flavor.RevocationAdvice)
	return revocationFlavor{p.Flavor().Name(), r, adv}, true
}

// revocationFlavors are the plugins whose SDK flavors implement Revocation, in the plugins' order.
func (a *app) revocationFlavors() []revocationFlavor {
	var list []revocationFlavor
	for _, p := range a.flavors {
		if f, ok := revocationOf(p); ok {
			list = append(list, f)
		}
	}
	return list
}

// wordError is err in the plugin's words, and with --fleet for a partial cluster.
func (f revocationFlavor) wordError(err error) error {
	if err == nil {
		return nil
	}
	if f.advice != nil {
		err = f.advice.RevocationError(err)
	}
	if p, ok := errors.AsType[*sdkflavor.PartialClusterError](err); ok {
		return fmt.Errorf("%w; pass --fleet", p.Err)
	}
	return err
}

// refreshedLine is the line that says what the flavor's Refresh did to a revocation, in the
// plugin's words.
func (f revocationFlavor) refreshedLine(r sdkflavor.Refreshed) string {
	if f.advice != nil {
		return f.advice.RefreshedLine(r)
	}
	if r.Again {
		return fmt.Sprintf("revoked node %s again (%s): the %s flavor no longer listed it", r.Node, sdkflavor.RevokedSince(r.Since), f.name)
	}
	return fmt.Sprintf("refreshed the revocation of %s: revoked %s", r.Node, sdkflavor.RevokedSince(r.Since))
}

// admit refuses to hand t what does says while the plugin p's SDK flavor lists t as revoked,
// while no node says which nodes are, or while the secrets file records t's revocation by the
// flavor as not refreshed: the list may have dropped it by its expiry since, while what it was
// handed is valid. With install, t is about to be installed. A flavor without Revocation admits
// every node.
func (a *app) admit(ctx context.Context, p flavor.Plugin, t *target, does string, install bool) error {
	f, ok := revocationOf(p)
	if !ok {
		return nil
	}
	var nodes sdkflavor.Nodes = t.nodes
	if !install {
		// The target is reached where the command reaches it, the others where the fleet documents
		// say.
		nodes = targetFirst{t}
	}
	if err := f.Admit(ctx, nodes, t.name, does, install); err != nil {
		return f.wordError(err)
	}
	if !slices.Contains(t.secrets.UnrefreshedOf(secretsCluster(t.cluster, t.secrets)), t.name) {
		return nil
	}
	if f.advice != nil {
		return f.advice.UnrefreshedError(t.name, does)
	}
	return fmt.Errorf("the secrets file records the revocation of %s by the %s flavor as not refreshed; %s only once it is refreshed", t.name, f.name, does)
}

// admitAll is admit by every plugin.
func (a *app) admitAll(ctx context.Context, t *target, does string, install bool) error {
	for _, p := range a.flavors {
		if err := a.admit(ctx, p, t, does, install); err != nil {
			return err
		}
	}
	return nil
}

// targetFirst reaches t where the command reaches it and the cluster's other nodes where the
// fleet documents say.
type targetFirst struct{ t *target }

func (n targetFirst) Cluster() sdkflavor.Cluster { return n.t.cluster }

func (n targetFirst) Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
	if node == n.t.name {
		return n.t.Call(fn)
	}
	return n.t.nodes.Call(ctx, node, fn)
}

func (n targetFirst) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return sdkflavor.ViaFirst(ctx, n.Call, names, next, fn)
}

// refreshes are the revocations a command run with --ignore-revoked has the flavors refresh once
// it handed out what it delivers, by flavor name.
type refreshes map[string][]sdkflavor.Revoked

// with is rs with the revocations of more added, each node once per flavor: one listed as revoked
// in either is Listed.
func (rs refreshes) with(more refreshes) refreshes {
	all := refreshes{}
	for name, list := range rs {
		all[name] = slices.Clone(list)
	}
	for name, list := range more {
		for _, r := range list {
			i := slices.IndexFunc(all[name], func(have sdkflavor.Revoked) bool { return have.Node == r.Node })
			if i < 0 {
				all[name] = append(all[name], r)
				continue
			}
			all[name][i].Listed = all[name][i].Listed || r.Listed
		}
	}
	return all
}

// revokedBefore reads, before a command run with --ignore-revoked hands names anything, which of
// them each flavor lists as revoked; install is set for nodes about to be installed. A flavor that
// cannot say reads its list again for each name once they were handed what they got.
func (a *app) revokedBefore(ctx context.Context, nodes sdkflavor.Nodes, names []string, install bool) refreshes {
	rs := refreshes{}
	for _, f := range a.revocationFlavors() {
		listed, err := f.Revoked(ctx, nodes, names, install)
		if err != nil {
			listed = nil
			for _, name := range names {
				listed = append(listed, sdkflavor.Revoked{Node: name})
			}
		}
		rs[f.name] = listed
	}
	return rs
}

// recorded are the revocations the secrets file records as not refreshed for a cluster, with the
// cluster's name and flavor, which lists them.
type recorded struct {
	cluster, flavor string
	list            []clustersecrets.Unrefreshed
}

// recordedIn are the revocations the secrets record as not refreshed for the cluster.
func recordedIn(s clustersecrets.Secrets, cluster string) recorded {
	r := recorded{cluster: cluster, list: s.PendingOf(cluster)}
	if c := s.Clusters[cluster]; c != nil {
		r.flavor = c.Flavor
	}
	return r
}

// recordedOf are the revocations t's secrets record as not refreshed for its cluster.
func recordedOf(t *target) recorded {
	return recordedIn(t.secrets, secretsCluster(t.cluster, t.secrets))
}

// secretsCluster is the name of the cluster c in the secrets file: its name in the fleet
// documents, or, without them, the secrets file's only cluster; empty when there is none to take.
// requireSecretsCluster refuses the case of several.
func secretsCluster(c *cluster, s clustersecrets.Secrets) string {
	if c != nil && c.name != "" {
		return c.name
	}
	if names := s.ClusterNames(); len(names) == 1 {
		return names[0]
	}
	return ""
}

// requireSecretsCluster refuses a node of a cluster without a name, as without fleet documents,
// when the secrets file holds several clusters: the revocations it records and the materials it
// holds for the node's cluster would be read as none.
func requireSecretsCluster(c *cluster, s clustersecrets.Secrets, node string) error {
	if names := s.ClusterNames(); (c == nil || c.name == "") && len(names) > 1 {
		return fmt.Errorf("the secrets file holds the clusters %s, and no fleet documents name the cluster of %s; pass --fleet, and --cluster to pick one",
			strs.And(names), node)
	}
	return nil
}

// withRecorded adds to rs the revocations the secrets file records as not refreshed, each once, as
// revocations of the flavor of their cluster.
func (rs refreshes) withRecorded(rec recorded) refreshes {
	all := refreshes{}
	for name, list := range rs {
		all[name] = slices.Clone(list)
	}
	for _, u := range rec.list {
		list := all[rec.flavor]
		i := slices.IndexFunc(list, func(r sdkflavor.Revoked) bool { return r.Node == u.Node })
		switch {
		case i < 0:
			all[rec.flavor] = append(list, sdkflavor.Revoked{Node: u.Node, Listed: u.Listed})
		case u.Listed:
			// The node was listed as revoked when an earlier command handed it something.
			list[i].Listed, list[i].Later = true, false
		}
	}
	return all
}

// refreshRevocations has each flavor refresh its revocations in rs and those recorded as not
// refreshed, through nodes, and writes what each refreshed to stdout. A revocation Later is left
// without a try, with a warning. It returns the revocations tried, each with the time recorded
// gives it, and those left, as the secrets file records them, and the flavors' errors, which say
// what to run.
func (a *app) refreshRevocations(ctx context.Context, nodes sdkflavor.Nodes, rs refreshes, rec recorded) (tried, left []clustersecrets.Unrefreshed, err error) {
	rs = rs.withRecorded(rec)
	var errs []error
	for _, f := range a.revocationFlavors() {
		var now []sdkflavor.Revoked
		for _, r := range rs[f.name] {
			u := clustersecrets.Unrefreshed{Node: r.Node, Listed: r.Listed}
			if i := slices.IndexFunc(rec.list, func(v clustersecrets.Unrefreshed) bool { return v.Node == u.Node }); i >= 0 {
				u.Recorded = rec.list[i].Recorded
			}
			tried = append(tried, u)
			if r.Later {
				left = append(left, u)
				fmt.Fprintf(a.stderr, "chalkctl: warning: whether %s is revoked is read once it is back from its install: the secrets file records its revocation as not refreshed until then, and chalkctl refreshes it before it prunes the revoked nodes\n", r.Node)
				continue
			}
			now = append(now, r)
		}
		if len(now) == 0 {
			continue
		}
		refreshed, failed, err := f.Refresh(ctx, nodes, now)
		for _, r := range refreshed {
			fmt.Fprintln(a.stdout, f.refreshedLine(r))
		}
		for _, r := range failed {
			left = append(left, clustersecrets.Unrefreshed{Node: r.Node, Listed: r.Listed})
		}
		if err != nil {
			errs = append(errs, f.wordError(err))
		}
	}
	return tried, left, errors.Join(errs...)
}

// refreshAndRecord refreshes rs and the revocations recorded as not refreshed, through nodes,
// and records in the secrets file sf names which are left. It fails while one is left.
func (a *app) refreshAndRecord(ctx context.Context, sf flavor.SecretsFlags, nodes sdkflavor.Nodes, rs refreshes, rec recorded) error {
	tried, left, err := a.refreshRevocations(ctx, nodes, rs, rec)
	if len(rec.list) == 0 && len(left) == 0 {
		return err
	}
	if rerr := a.recordRefreshes(ctx, sf, rec.cluster, tried, left); rerr != nil {
		if len(left) == 0 {
			// Every revocation is refreshed; the next retry finds them refreshed and drops them.
			fmt.Fprintf(a.stderr, "chalkctl: warning: %v; a refresh retried with the secrets file clears the record\n", rerr)
			return nil
		}
		return errors.Join(err, rerr)
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, recordedNote)
	}
	return nil
}

// recordedNote says what the record of the revocations not refreshed does.
const recordedNote = "the secrets file records the revocations not refreshed; chalkctl prunes none of a cluster's revoked nodes while it records one, and refreshes them again first"

// recordRefreshes records in the secrets file sf names that the revocations tried of the cluster
// were refreshed but for those left, keeping what other commands recorded since the record was read, which the
// times tried carries tell apart. The secrets file
// from standard input records nothing: it fails while one is left, or while it records one tried.
func (a *app) recordRefreshes(ctx context.Context, sf flavor.SecretsFlags, cluster string, tried, left []clustersecrets.Unrefreshed) error {
	if sf.Path == "-" {
		if len(left) > 0 {
			return errors.New("the secrets file from standard input cannot record the revocations not refreshed; refresh them before the revoked nodes are pruned")
		}
		s, err := a.loadSecrets(ctx, sf)
		if err != nil {
			return err
		}
		var kept []string
		for _, u := range tried {
			if slices.ContainsFunc(s.PendingOf(cluster), func(r clustersecrets.Unrefreshed) bool { return r.Node == u.Node }) {
				kept = append(kept, u.Node)
			}
		}
		if len(kept) == 0 {
			return nil
		}
		return fmt.Errorf("the secrets file from standard input cannot be written back, so its record of the revocations not refreshed still holds %s", strs.And(kept))
	}
	file, err := a.openSecrets(ctx, sf, changeFlags{})
	if err != nil {
		return fmt.Errorf("record the revocations not refreshed: %w", err)
	}
	defer file.Close()
	// The record is no part of the public half.
	file.publicOut = ""
	s := file.secrets
	if !s.RecordRefreshes(cluster, tried, left, time.Now()) {
		return nil
	}
	if err := a.writeSecretsFile(file, s); err != nil {
		return fmt.Errorf("record the revocations not refreshed: %w", err)
	}
	return nil
}

// RetryRefresh refreshes the revocations the secrets file records as not refreshed for the
// cluster of nodes, only node's when node is set.
func (h host) RetryRefresh(ctx context.Context, f flavor.NodeFlags, nodes sdkflavor.Nodes, node string) error {
	rec, err := h.recorded(ctx, f, nodes.Cluster().Name(), func(u clustersecrets.Unrefreshed) bool { return node == "" || u.Node == node })
	if err != nil || len(rec.list) == 0 {
		return err
	}
	return h.a.refreshAndRecord(ctx, f.Secrets, nodes, refreshes{}, rec)
}

// Unrevoked drops the revocation of node from those the secrets file records as not refreshed
// for the cluster the flags name.
func (h host) Unrevoked(ctx context.Context, f flavor.NodeFlags, node string) error {
	c, err := h.a.loadCluster(ctx, f.ClusterFlags, node)
	if err != nil {
		return err
	}
	rec, err := h.recorded(ctx, f, c.name, func(u clustersecrets.Unrefreshed) bool { return u.Node == node })
	if err != nil || len(rec.list) == 0 {
		return err
	}
	return h.a.recordRefreshes(ctx, f.Secrets, rec.cluster, rec.list, nil)
}

// recorded are the revocations the secrets file records as not refreshed for the cluster that
// keep accepts; none when the command authenticates with a client file.
func (h host) recorded(ctx context.Context, f flavor.NodeFlags, name string, keep func(clustersecrets.Unrefreshed) bool) (recorded, error) {
	if f.Secrets.Path == "" || f.Config != "" {
		return recorded{}, nil
	}
	s, err := h.a.loadSecrets(ctx, f.Secrets)
	if err != nil {
		return recorded{}, err
	}
	if err := requireSecretsCluster(&cluster{name: name}, s, "the node"); err != nil {
		return recorded{}, err
	}
	rec := recordedIn(s, secretsCluster(&cluster{name: name}, s))
	rec.list = slices.DeleteFunc(slices.Clone(rec.list), func(u clustersecrets.Unrefreshed) bool { return !keep(u) })
	return rec, nil
}
