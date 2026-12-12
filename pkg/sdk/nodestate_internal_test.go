package sdk

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A write that fails leaves no files behind: the directory goes when writeState made it, its
// files when it was there empty.
func TestWriteStateCleansUp(t *testing.T) {
	failed := errors.New("disk full")
	for name, existed := range map[string]bool{"made": false, "existed": true} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "state")
			if existed {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			err := writeState(dir, func() error {
				if err := os.MkdirAll(filepath.Join(dir, "chalkd"), 0o700); err != nil {
					return err
				}
				return failed
			})
			if !errors.Is(err, failed) {
				t.Errorf("writeState = %v", err)
			}
			entries, err := os.ReadDir(dir)
			if existed && (err != nil || len(entries) > 0) {
				t.Errorf("the directory holds %v, %v", entries, err)
			}
			if !existed && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the directory is still there: %v", err)
			}
		})
	}
}
