package chalkctl

import (
	"context"
	"fmt"
	"reflect"
	"strconv"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
)

// fileStore is the secrets file as a rotation's Store. chalkctl holds the file's lock while it
// runs, so the version counts the store's own writes; a change by anything else is
// writeSecretsFile's ErrChanged.
type fileStore struct {
	a    *app
	file *secretsFile
	// writes counts the saves since the file was opened.
	writes int
}

var _ sdkrotation.Store = (*fileStore)(nil)

// Load returns a copy of the secrets as chalkctl last read or wrote them.
func (f *fileStore) Load(context.Context) (clustersecrets.Secrets, string, error) {
	s, err := f.file.secrets.Clone()
	return s, strconv.Itoa(f.writes), err
}

// Save writes the secrets file, keeping the version from before a rotation as writeSecretsFile
// does. The transition makes no difference to the file. writeSecretsFile holds the new secrets
// once the main file is written, even when it then fails to write the public half; the version
// moves on with what is held, whether or not it returns an error, so the next Load sees it and a
// retry's Save does not wrongly find a stale version.
func (f *fileStore) Save(_ context.Context, s clustersecrets.Secrets, version string, _ sdkrotation.Transition) error {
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

// update saves a copy of the secrets that change changed.
func (f *fileStore) update(ctx context.Context, t sdkrotation.Transition, change func(s *clustersecrets.Secrets) error) error {
	s, version, err := f.Load(ctx)
	if err != nil {
		return err
	}
	if err := change(&s); err != nil {
		return err
	}
	return f.Save(ctx, s, version, t)
}
