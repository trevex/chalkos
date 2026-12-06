package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/phase"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// retiredListed refuses a cluster whose fleet documents list a retired name: a retired name is
// never issued again, so no command reaches or delivers to a node of that name.
func retiredListed(c *cluster, s clustersecrets.Secrets) error {
	if c.Partial() {
		return nil
	}
	for _, name := range c.NodeNames() {
		if s.IsRetired(name) {
			return fmt.Errorf("%s is retired, but %s; remove it from the fleet documents", name, listedBy(c, name))
		}
	}
	return nil
}

// listedBy names the pool of the fleet documents that lists the node, as
// "StaticMachinePool lab lists it".
func listedBy(c *cluster, name string) string {
	if p := c.fc.Pool(name); p != nil {
		return fmt.Sprintf("%s %s lists it", fleet.KindStaticMachinePool, p.Name)
	}
	return "the fleet documents list it"
}

// revokedPeer is a node whose node certificate, as it presents it, was issued before its name's
// cutoff.
type revokedPeer struct {
	issued, cutoff time.Time
}

// checkCutoff refuses the node t reached over conn while its name has a cutoff and the node
// certificate it presents was issued before it, unless ignore, as --ignore-revoked asks; with
// ignore it returns the node as revoked. A node of a name without a cutoff, or reached without the
// secrets file, passes.
func checkCutoff(ctx context.Context, t *target, conn *client.Conn, ignore bool) (*revokedPeer, error) {
	if t.creds.secrets == nil {
		return nil, nil
	}
	cutoff, ok := t.secrets.CutoffOf(t.name)
	if !ok {
		return nil, nil
	}
	if len(conn.PeerCertificates()) == 0 {
		if _, err := conn.Info(ctx, &nodev1.InfoRequest{}); err != nil {
			return nil, flavor.Named(t.name, err)
		}
	}
	issued := pki.IssuedAt(conn.PeerCertificates()[0])
	if !issued.Before(cutoff) {
		return nil, nil
	}
	if !ignore {
		return nil, fmt.Errorf("%s is revoked: its certificate was issued %s, before the cutoff %s; pass --ignore-revoked to reach it",
			t.name, issued.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339))
	}
	return &revokedPeer{issued: issued, cutoff: cutoff}, nil
}

// moveCutoff moves the cutoff of the revoked node t past a certificate issued at issued, in the
// secrets file sf names, and says so: a certificate a command hands a revoked node with
// --ignore-revoked leaves it revoked. It returns the secrets as written, whose trust bundle the
// delivery carries.
func (a *app) moveCutoff(ctx context.Context, sf flavor.SecretsFlags, t *target, issued time.Time) (clustersecrets.Secrets, error) {
	path, err := a.secretsPath(ctx, sf)
	if err != nil {
		return clustersecrets.Secrets{}, err
	}
	if path == "-" {
		return clustersecrets.Secrets{}, fmt.Errorf("%s is revoked, and the certificate it would get moves its cutoff, which the secrets file from standard input can't be written back with; name the file with --secrets", t.name)
	}
	var e clustersecrets.Revocation
	moved := false
	s, err := a.updateSecrets(ctx, sf, func(s *clustersecrets.Secrets) error {
		e, moved, err = s.MoveCutoff(t.name, issued)
		if err == nil && !moved {
			return errUnchanged
		}
		return err
	})
	if err != nil {
		return s, err
	}
	// The file as read back is kept even when another command moved the cutoff already: its
	// lists are the ones pushed and delivered.
	t.secrets = s
	if t.creds.secrets != nil {
		*t.creds.secrets = s
	}
	if moved {
		fmt.Fprintf(a.stderr, "chalkctl: %s stays revoked: its cutoff moves to %s, past the certificate it gets (trust generation %d)\n",
			t.name, e.IssuedBefore.UTC().Format(time.RFC3339), s.TrustGeneration)
	}
	return s, nil
}

// revokeEntry runs the revoke phase of the descriptor of the cluster's images for the revocation
// of name, on the cluster s reaches, under the fence ctx carries, and prints what each action
// answered. A cluster whose descriptor has no revoke phase does nothing.
func (a *app) revokeEntry(ctx context.Context, s nodeSet, secrets clustersecrets.Secrets, name string, retired bool) error {
	if s.cluster.Partial() {
		return nil
	}
	b, err := clusterBundle(s.cluster)
	if err != nil || b == nil || b.Descriptor == nil || len(b.Descriptor.Phases["revoke"].Actions) == 0 {
		return err
	}
	entry := map[string]any{"name": name, "issuedBefore": time.Time{}, "retired": retired}
	if cutoff, ok := secrets.CutoffOf(name); ok {
		entry["issuedBefore"] = cutoff
	}
	return a.runActions(ctx, s, b, "revoke", fmt.Sprintf("revoke-%s-%d", name, time.Now().UnixNano()), orchestration.PlaceRevoke, "", map[string]any{"entry": entry})
}

// runActions runs the actions of the descriptor's phase on the cluster s reaches, under the fence
// ctx carries, as the run of the ID, and prints each answer as "<flavor> (<cluster>): <phase>
// <answer>".
func (a *app) runActions(ctx context.Context, s nodeSet, b *orchestration.Bundle, ph, run string, place orchestration.Place, target string, extra map[string]any) error {
	comp, err := orchestration.Compile(b)
	if err != nil {
		return err
	}
	r := &phase.Runner{Compiled: comp, Cluster: s.cluster.name, Run: run, Call: s.Call, Say: func(format string, args ...any) {
		fmt.Fprintf(a.stdout, "%s (%s): %s %s\n", b.Descriptor.Flavor, s.cluster.name, ph, fmt.Sprintf(format, args...))
	}}
	for _, name := range s.cluster.NodeNames() {
		docs, err := s.cluster.Documents(name)
		if err != nil {
			return err
		}
		r.Nodes = append(r.Nodes, phase.Node{Name: name, Documents: docs})
	}
	return r.Actions(ctx, ph, place, b.Descriptor.Phases[ph].Actions, target, extra)
}

// runPending runs the cluster's pending revocations under the fence ctx carries, as a command of
// the cluster does first, and has clear drop those that succeed from the secrets file. One that
// fails again stays pending, with a warning: it does not stop the command.
func (a *app) runPending(ctx context.Context, s nodeSet, clear func(names []string) error) {
	if s.creds == nil || s.creds.secrets == nil || s.cluster.Partial() {
		return
	}
	pending := s.creds.secrets.PendingOf(s.cluster.name)
	if len(pending) == 0 {
		return
	}
	var done []string
	for _, p := range pending {
		if err := a.revokeEntry(ctx, s, *s.creds.secrets, p.Name, p.Retired); err != nil {
			fmt.Fprintf(a.stderr, "chalkctl: warning: the pending revocation of %s on cluster %s failed again: %v\n", p.Name, s.cluster.name, err)
			continue
		}
		done = append(done, p.Name)
	}
	if len(done) == 0 {
		return
	}
	if err := clear(done); err != nil {
		fmt.Fprintf(a.stderr, "chalkctl: warning: the pending revocations of %s succeeded, but the secrets file still records them: %v\n", strs.And(done), err)
	}
}

// clearPending drops names from the cluster's pending revocations in the secrets file sf names.
func (a *app) clearPending(ctx context.Context, sf flavor.SecretsFlags, s nodeSet, names []string) error {
	path, err := a.secretsPath(ctx, sf)
	if err != nil {
		return err
	}
	if path == "-" {
		return errors.New("the secrets file from standard input can't be written back")
	}
	secrets, err := a.updateSecrets(context.WithoutCancel(ctx), sf, func(secrets *clustersecrets.Secrets) error {
		changed := false
		for _, name := range names {
			changed = secrets.ClearPending(s.cluster.name, name) || changed
		}
		if !changed {
			return errUnchanged
		}
		return nil
	})
	if err != nil {
		return err
	}
	*s.creds.secrets = secrets
	return nil
}

// errUnchanged is a change of the secrets file that leaves it as it is: updateSecretsFile writes
// nothing for it.
var errUnchanged = errors.New("the secrets file is unchanged")

// updateSecrets changes the secrets file sf names in place, as updateSecretsFile does.
func (a *app) updateSecrets(ctx context.Context, sf flavor.SecretsFlags, change func(s *clustersecrets.Secrets) error) (clustersecrets.Secrets, error) {
	file, err := a.openSecretsPerWrite(ctx, sf, changeFlags{})
	if err != nil {
		return clustersecrets.Secrets{}, err
	}
	defer file.Close()
	return a.updateSecretsFile(ctx, file, change)
}

// updateSecretsFile locks the file, opened with openSecretsPerWrite, for this write alone, reads
// it again, has change edit it and writes it, as a rotation saves: a rotation of another cluster
// may have written it since it was read. A change that returns errUnchanged writes nothing. It
// returns the secrets as the file holds them afterwards.
//
// change first edits the file as it is now, read without the lock, which a write replaces in one
// step: one that returns errUnchanged then, or an error, neither locks nor writes the file, so a
// command that changes nothing runs from a file it can't write, as one in the Nix store. A change
// it is to write runs again under the lock.
func (a *app) updateSecretsFile(ctx context.Context, file *secretsFile, change func(s *clustersecrets.Secrets) error) (clustersecrets.Secrets, error) {
	if file.perWrite {
		data, err := os.ReadFile(file.path)
		if err != nil {
			return file.secrets, fmt.Errorf("read the secrets file: %w", err)
		}
		s, err := (&fileStore{a: a, ctx: ctx, file: file}).codec(ctx).Decode(data)
		if err != nil {
			return file.secrets, err
		}
		if err := change(&s); errors.Is(err, errUnchanged) {
			return s, nil
		} else if err != nil {
			return file.secrets, err
		}
	}
	var unchanged clustersecrets.Secrets
	err := (&fileStore{a: a, ctx: ctx, file: file}).write(ctx, func(s *clustersecrets.Secrets) error {
		err := change(s)
		if errors.Is(err, errUnchanged) {
			unchanged = *s
		}
		return err
	})
	if errors.Is(err, errUnchanged) {
		return unchanged, nil
	}
	return file.secrets, err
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
// when the secrets file holds several clusters: the materials it holds for the node's cluster
// would be read as none.
func requireSecretsCluster(c *cluster, s clustersecrets.Secrets, node string) error {
	if names := s.ClusterNames(); (c == nil || c.name == "") && len(names) > 1 {
		return fmt.Errorf("the secrets file holds the clusters %s, and no fleet documents name the cluster of %s; pass --fleet, and --cluster to pick one",
			strs.And(names), node)
	}
	return nil
}
