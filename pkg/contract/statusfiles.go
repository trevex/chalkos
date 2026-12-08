package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// StatusFilesFile names the certificates and trusted keys a node reports in Status besides its
// own, from files its services keep.
const StatusFilesFile = "status-files.json"

// StatusFiles are the files of certificates and trusted keys the image's services keep, which a
// node reports in Status by the names they are declared under.
type StatusFiles struct {
	Certificates map[string]CertificateFile `json:"certificates,omitempty"`
	Trusts       map[string]TrustFiles      `json:"trusts,omitempty"`
}

// CertificateFile is a certificate a service keeps: the first certificate of a PEM file.
type CertificateFile struct {
	File string `json:"file"`
	// Optional leaves the certificate out of Status while the file is missing, as before the
	// service first wrote it; otherwise Status names the missing file as its problem.
	Optional bool `json:"optional,omitempty"`
}

// TrustFiles are what a service trusts: the certificates and public keys of PEM files.
type TrustFiles struct {
	Files []string `json:"files"`
	// IssuingLeaf is a certificate one of them issued, which tells the one the service issues
	// with; empty for none.
	IssuingLeaf string `json:"issuingLeaf,omitempty"`
}

// reservedStatusNames are the names of what a node reports of its own, and reservedStatusPrefixes
// those of the materials and leaves it holds.
var (
	reservedStatusNames    = []string{"node", "cluster CA", "node issuer"}
	reservedStatusPrefixes = []string{"material ", "leaf "}
)

// readStatusFiles reads file, refusing unknown fields, reserved names and relative paths; none
// without the file.
func readStatusFiles(file string) (StatusFiles, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return StatusFiles{}, nil
	}
	if err != nil {
		return StatusFiles{}, err
	}
	var f StatusFiles
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return StatusFiles{}, fmt.Errorf("%s: %w", file, err)
	}
	var errs []error
	check := func(what, name string, paths ...string) {
		if slices.Contains(reservedStatusNames, name) || slices.ContainsFunc(reservedStatusPrefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
			errs = append(errs, fmt.Errorf("%s %q: the name is the node's own", what, name))
		}
		for _, p := range paths {
			if !filepath.IsAbs(p) {
				errs = append(errs, fmt.Errorf("%s %s: %q is no absolute path", what, name, p))
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(f.Certificates)) {
		check("certificate", name, f.Certificates[name].File)
	}
	for _, name := range slices.Sorted(maps.Keys(f.Trusts)) {
		t := f.Trusts[name]
		paths := t.Files
		if len(paths) == 0 {
			errs = append(errs, fmt.Errorf("trust %s: it names no file", name))
		}
		if t.IssuingLeaf != "" {
			paths = append(slices.Clone(paths), t.IssuingLeaf)
		}
		check("trust", name, paths...)
	}
	if err := errors.Join(errs...); err != nil {
		return StatusFiles{}, fmt.Errorf("%s: %w", file, err)
	}
	return f, nil
}
