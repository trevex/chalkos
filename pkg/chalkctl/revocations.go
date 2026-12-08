package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
)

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

// sayPushed prints what pushes of a trust bundle reached.
func (a *app) sayPushed(r runsetup.PushReport) {
	for _, line := range r.Lines() {
		fmt.Fprintln(a.stdout, line)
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

// secretsCluster is the name of the cluster c in the secrets file, as deliver.SecretsCluster.
func secretsCluster(c *cluster, s clustersecrets.Secrets) string {
	if c == nil {
		return deliver.SecretsCluster(nil, s)
	}
	return deliver.SecretsCluster(c.Cluster, s)
}
