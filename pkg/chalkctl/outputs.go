package chalkctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/operation"
	sdkrotation "github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
)

// outputsRecord is what chalkctl run wrote to files of a cluster's operations whose outputs
// derive from its materials, as runs/<cluster>.outputs.json beside its run record: each run's
// files, arguments and the material versions it read, so a rotation can say which are stale and
// how to refresh them. It is read and written under the cluster's run lock.
type outputsRecord struct {
	Cluster string        `json:"cluster"`
	Outputs []outputEntry `json:"outputs"`

	path string
}

// outputEntry is one run's outputs. Files are absolute paths by output name.
type outputEntry struct {
	Operation string                      `json:"operation"`
	Args      map[string]any              `json:"args,omitempty"`
	Files     map[string]string           `json:"files"`
	Materials []operation.MaterialVersion `json:"materials"`
	Ran       time.Time                   `json:"ran"`
	Expires   time.Time                   `json:"expires,omitzero"`
}

// readOutputs reads the cluster's outputs record in the run directory dir; an empty one where
// there is none.
func readOutputs(dir, cluster string) (*outputsRecord, error) {
	path := filepath.Join(dir, cluster+".outputs.json")
	rec := &outputsRecord{Cluster: cluster}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, rec); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	rec.path = path
	return rec, nil
}

// put records e, replacing the entry of the same operation that wrote the same files.
func (rec *outputsRecord) put(e outputEntry) {
	rec.Outputs = slices.DeleteFunc(rec.Outputs, func(o outputEntry) bool {
		return o.Operation == e.Operation && maps.Equal(o.Files, e.Files)
	})
	rec.Outputs = append(rec.Outputs, e)
}

// forget drops the entries that wrote path, and returns them.
func (rec *outputsRecord) forget(path string) []outputEntry {
	var gone []outputEntry
	rec.Outputs = slices.DeleteFunc(rec.Outputs, func(o outputEntry) bool {
		if slices.Contains(slices.Collect(maps.Values(o.Files)), path) {
			gone = append(gone, o)
			return true
		}
		return false
	})
	return gone
}

// dropGone drops the entries none of whose files exist, saying so for each; it reports whether it
// dropped any.
func (rec *outputsRecord) dropGone(say func(format string, args ...any)) bool {
	n := len(rec.Outputs)
	rec.Outputs = slices.DeleteFunc(rec.Outputs, func(o outputEntry) bool {
		for _, p := range o.Files {
			if _, err := os.Stat(p); err == nil {
				return false
			}
		}
		say("forgot %s %s: the file is gone", o.Operation, strings.Join(slices.Sorted(maps.Values(o.Files)), " "))
		return true
	})
	return len(rec.Outputs) != n
}

// save writes the record atomically, readable by its owner alone: it names files that hold
// credentials.
func (rec *outputsRecord) save() error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(rec.path, append(data, '\n'), 0o600)
}

// id names the entry for the operator: its first file by output name.
func (e outputEntry) id() string {
	return e.Files[slices.Sorted(maps.Keys(e.Files))[0]]
}

// refresh is the command that runs the entry's operation again into the same files: chalkctl run
// <flavor> <operation> with its cluster, its arguments, one flag per file, --overwrite, and
// secrets, the --secrets of the command that prints it, when given.
func (e outputEntry) refresh(cluster, secrets string) string {
	flavorName, op, _ := strings.Cut(e.Operation, "/")
	words := []string{"chalkctl", "run", flavorName, op, "--cluster", shellWord(cluster)}
	for _, name := range slices.Sorted(maps.Keys(e.Args)) {
		flag := "--" + orchestration.FlagName(name)
		switch v := e.Args[name].(type) {
		case bool:
			if !v {
				flag += "=false"
			}
			words = append(words, flag)
		case []any:
			for _, item := range v {
				words = append(words, flag, shellWord(fmt.Sprint(item)))
			}
		case float64:
			// JSON decodes an integer argument as a float64.
			words = append(words, fmt.Sprintf("%s=%d", flag, int64(v)))
		case int64:
			words = append(words, fmt.Sprintf("%s=%d", flag, v))
		default:
			words = append(words, flag, shellWord(fmt.Sprint(v)))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(e.Files)) {
		words = append(words, "--"+orchestration.FlagName(name), shellWord(e.Files[name]))
	}
	words = append(words, "--overwrite")
	if secrets != "" {
		words = append(words, "--secrets", shellWord(secrets))
	}
	return strings.Join(words, " ")
}

// recordOutputs is the record as the rotation driver's Outputs: secrets is the --secrets of the
// command, which the refresh commands repeat.
type recordOutputs struct {
	rec     *outputsRecord
	secrets string
}

func (r recordOutputs) Derived(_ context.Context, materials []string) ([]sdkrotation.TrackedOutput, error) {
	var out []sdkrotation.TrackedOutput
	for _, e := range r.rec.Outputs {
		if !slices.ContainsFunc(e.Materials, func(v operation.MaterialVersion) bool { return slices.Contains(materials, v.Name) }) {
			continue
		}
		out = append(out, sdkrotation.TrackedOutput{ID: e.id(), Operation: e.Operation, Materials: e.Materials,
			Expires: e.Expires, Refresh: e.refresh(r.rec.Cluster, r.secrets)})
	}
	return out, nil
}
