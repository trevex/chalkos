package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	sdkrotation "github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
)

// fileStore is the secrets file as a rotation's Store.
//
// A file changed in place is locked for each write alone: Load reads it again, and Save writes
// the rotation's part of it, the cluster's entry or the OS CA's for the OS CA's rotation, into the
// file as it is then, so rotations of other clusters and commands that change other clusters write
// between its saves. The version is the digest of that part, which only a run of the same target
// or a hand edit moves on.
//
// A file read from standard input or written elsewhere stays locked for the command's life: the
// version then counts the store's own writes, and a change by anything else is writeSecretsFile's
// ErrChanged.
type fileStore struct {
	a    *app
	ctx  context.Context
	file *secretsFile
	// cluster is the target's cluster, "" for the OS CA's rotation; resume is the command that
	// continues the rotation.
	cluster, resume string
	// writes counts the saves since the file was opened, without per-write locking.
	writes int
	// read is the store version of the copy the rotation last loaded.
	readVersion uint64
}

var _ sdkrotation.Store = (*fileStore)(nil)

func (f *fileStore) codec(ctx context.Context) secretsCodec {
	return secretsCodec{ctx: ctx, a: f.a, sf: f.file.flags, f: f.file}
}

// Load returns a copy of the secrets: as the file holds them now, or as chalkctl last read or
// wrote them while it holds the file.
func (f *fileStore) Load(context.Context) (clustersecrets.Secrets, string, error) {
	if !f.file.perWrite {
		s, err := f.file.secrets.Clone()
		return s, strconv.Itoa(f.writes), err
	}
	s, err := clustersecrets.ReadLocked(f.a.secretsWait(f.ctx, f.file.path), f.file.path, f.codec(f.ctx))
	if err != nil {
		return clustersecrets.Secrets{}, "", err
	}
	f.file.secrets, f.readVersion = s, s.StoreVersion
	c, err := s.Clone()
	return c, clustersecrets.Part(s, f.cluster), err
}

// Save writes the secrets file, keeping the version from before a rotation as writeSecretsFile
// does. The transition makes no difference to the file.
//
// Without per-write locking, writeSecretsFile holds the new secrets once the main file is written,
// even when it then fails to write the public half; the version moves on with what is held,
// whether or not it returns an error, so the next Load sees it and a retry's Save does not
// wrongly find a stale version.
func (f *fileStore) Save(_ context.Context, s clustersecrets.Secrets, version string, _ sdkrotation.Transition) error {
	if !f.file.perWrite {
		if version != strconv.Itoa(f.writes) {
			return fmt.Errorf("%s: %w", f.file.path, sdkrotation.ErrConflict)
		}
		held := f.file.secrets
		err := f.a.writeSecretsFile(f.file, s)
		if !reflect.DeepEqual(held, f.file.secrets) {
			f.writes++
		}
		return err
	}
	return f.write(f.ctx, func(fresh *clustersecrets.Secrets) error {
		merged, err := clustersecrets.Merge(*fresh, s, f.cluster, version, f.readVersion)
		if pe, ok := errors.AsType[*clustersecrets.PartChangedError](err); ok {
			part := "the OS CA"
			if pe.Cluster != "" {
				part = "cluster " + pe.Cluster
			}
			return fmt.Errorf("%s of %s changed since this rotation read it (store version %d → %d); run %s: %w",
				part, filepath.Base(f.file.path), pe.Read, pe.Have, f.resume, sdkrotation.ErrConflict)
		}
		if err != nil {
			return err
		}
		*fresh = merged
		return nil
	})
}

// write locks the file, has change edit the secrets it holds then, and writes them with the store
// version moved on, and their public half while the lock is held.
func (f *fileStore) write(ctx context.Context, change func(fresh *clustersecrets.Secrets) error) error {
	var written clustersecrets.Secrets
	rotating := false
	err := clustersecrets.Update(f.a.secretsWait(ctx, f.file.path), f.file.path, f.codec(ctx), func(fresh *clustersecrets.Secrets) error {
		rotating = fresh.Rotating()
		version := fresh.StoreVersion
		if err := change(fresh); err != nil {
			return err
		}
		fresh.StoreVersion = version + 1
		written = *fresh
		return nil
	})
	if errors.Is(err, clustersecrets.ErrChanged) {
		return fmt.Errorf("%s changed while chalkctl wrote it and was left as it is; look at what changed it, then run the command again", f.file.path)
	}
	// The codec's Written holds what was written once the main file is.
	if written.Version == 0 || f.file.secrets.StoreVersion != written.StoreVersion {
		return err
	}
	f.readVersion, f.file.duringRotation = written.StoreVersion, rotating
	if f.file.format != clustersecrets.FormatJSON {
		f.a.sayRecipients(f.file.out, f.file.recipients)
	}
	return f.a.warnUnsynced(err)
}

// update saves a copy of the secrets that change changed: with per-write locking, change edits the
// file as it is then, as it changes another part than the rotation's own. It records what was
// done already, as the pending revocations that ran again, so ctx ending, as on Ctrl-C, does not
// end its wait for the file's lock.
func (f *fileStore) update(ctx context.Context, t sdkrotation.Transition, change func(s *clustersecrets.Secrets) error) error {
	if f.file.perWrite {
		return f.write(context.WithoutCancel(ctx), change)
	}
	s, version, err := f.Load(ctx)
	if err != nil {
		return err
	}
	if err := change(&s); err != nil {
		return err
	}
	return f.Save(ctx, s, version, t)
}
