// Package fencefile is the file on STATE that holds the newest fencing token a node accepted, as
// chalkd reads and raises it and an install seeds it.
package fencefile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
)

// Path is the fence file's path on STATE. It survives upgrades, image and config rollbacks and
// volume resets.
const Path = "chalkd/fence.json"

// Record is the newest fencing token a node accepted.
type Record struct {
	Cluster    string    `json:"cluster"`
	Generation uint64    `json:"generation"`
	Accepted   time.Time `json:"accepted"`
	Executor   string    `json:"executor,omitempty"`
}

// Token is the record's token as the chalkos-fence header carries it: cluster/generation.
func (r Record) Token() string { return r.Cluster + "/" + strconv.FormatUint(r.Generation, 10) }

// Read reads the fence file of the STATE mounted at stateDir; nil without one. An error names the
// file.
func Read(stateDir string) (*Record, error) {
	path := filepath.Join(stateDir, Path)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

// Write replaces the fence file of the STATE mounted at stateDir with r, synced.
func Write(stateDir string, r Record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(stateDir, Path), data, 0o600)
}
