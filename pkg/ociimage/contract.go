package ociimage

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// Contract is what an image accepts as config and how it lays out a disk: its metadata.json, the
// JSON Schemas of its kinds and its repart definitions of the system region by file name, and the
// facts of its layers by layer name, from facts/<layer>.json; none for a layer without facts. A
// flavored image may carry its orchestration descriptor, orchestration.json, its hook table,
// hooks.json, and the material declarations of its flavor, secrets.json; nil without them.
type Contract struct {
	Metadata      []byte
	Schemas       map[string][]byte
	Definitions   map[string][]byte
	Facts         map[string][]byte
	Orchestration []byte
	Hooks         []byte
	Secrets       []byte
}

// The contract's optional files at its root.
const (
	orchestrationFile = "orchestration.json"
	hooksFile         = "hooks.json"
	secretsFile       = "secrets.json"
)

// optional are the contract's optional files at its root, by name.
func (c *Contract) optional() map[string]*[]byte {
	return map[string]*[]byte{orchestrationFile: &c.Orchestration, hooksFile: &c.Hooks, secretsFile: &c.Secrets}
}

// maxContract is the largest contract layer ReadContract reads; a real one is a few hundred KiB.
const maxContract = 16 << 20

// ReadContractDir reads the contract of an image directory, as nix build makes it: metadata.json,
// schemas/*.json, repart.d/*.conf, facts/*.json, and orchestration.json, hooks.json and
// secrets.json when the directory holds them.
func ReadContractDir(dir string) (Contract, error) {
	var c Contract
	var err error
	if c.Metadata, err = os.ReadFile(filepath.Join(dir, "metadata.json")); err != nil {
		return Contract{}, err
	}
	for name, to := range c.optional() {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Contract{}, err
		}
		*to = data
	}
	if c.Schemas, err = readFiles(filepath.Join(dir, "schemas"), "*.json"); err != nil {
		return Contract{}, err
	}
	if c.Definitions, err = readFiles(filepath.Join(dir, "repart.d"), "*.conf"); err != nil {
		return Contract{}, err
	}
	files, err := readFiles(filepath.Join(dir, "facts"), "*.json")
	if err != nil {
		return Contract{}, err
	}
	for name, data := range files {
		c.setFact(strings.TrimSuffix(name, ".json"), data)
	}
	if err := c.check(); err != nil {
		return Contract{}, fmt.Errorf("%s: %w", dir, err)
	}
	return c, nil
}

// ReadFile reads a file of the contract by its name in the image's directory: a layer's
// facts/<layer>.json alone, which is fs.ErrNotExist for a layer without facts.
func (c Contract) ReadFile(name string) ([]byte, error) {
	dir, base := path.Split(name)
	if dir == "facts/" && path.Ext(base) == ".json" {
		if data, ok := c.Facts[strings.TrimSuffix(base, ".json")]; ok {
			return data, nil
		}
	}
	return nil, fs.ErrNotExist
}

// setFact sets the facts of a layer; Facts stays nil for a contract without any.
func (c *Contract) setFact(layer string, data []byte) {
	if c.Facts == nil {
		c.Facts = map[string][]byte{}
	}
	c.Facts[layer] = data
}

// readFiles reads the files of dir whose names match pattern, by name. A missing dir has none.
func readFiles(dir, pattern string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	files := map[string][]byte{}
	for _, e := range entries {
		ok, err := filepath.Match(pattern, e.Name())
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		files[e.Name()] = data
	}
	return files, nil
}

// layerName is the pattern of a layer's name, as an image's build checks the names of
// chalkos.imageDirectory.facts: lower-case letters, digits and dashes.
var layerName = regexp.MustCompile(`^[a-z0-9-]+$`)

// check refuses a contract without metadata.json, schemas or repart definitions, and one with the
// facts of a layer whose name is not layerName's, such as facts/.json.
func (c Contract) check() error {
	var badNames []string
	for layer := range c.Facts {
		if !layerName.MatchString(layer) {
			badNames = append(badNames, layer)
		}
	}
	slices.Sort(badNames)
	switch {
	case len(c.Metadata) == 0:
		return errors.New("the contract has no metadata.json")
	case len(c.Schemas) == 0:
		return errors.New("the contract has no schemas/*.json")
	case len(c.Definitions) == 0:
		return errors.New("the contract has no repart.d/*.conf")
	case len(badNames) > 0:
		return fmt.Errorf("the contract has %q, the facts of a layer whose name is not lower-case letters, digits and dashes", "facts/"+badNames[0]+".json")
	}
	return nil
}

// Tar is the contract as its layer holds it: a tar of metadata.json, orchestration.json and
// hooks.json when the contract has them, schemas/, repart.d/ and facts/ in name order, of regular files of mode 0644, owned by 0:0 and modified at the epoch,
// so that the same contract always makes the same layer.
func (c Contract) Tar() ([]byte, error) {
	files := c.rootFiles()
	for layer, data := range c.Facts {
		files["facts/"+layer+".json"] = data
	}
	for name, data := range c.Schemas {
		files["schemas/"+name] = data
	}
	for name, data := range c.Definitions {
		files["repart.d/"+name] = data
	}
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(files[name])), ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}
		if err := w.WriteHeader(h); err != nil {
			return nil, err
		}
		if _, err := w.Write(files[name]); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// rootFiles are the files at the contract's root by name: metadata.json, and orchestration.json,
// hooks.json and secrets.json when the contract has them.
func (c Contract) rootFiles() map[string][]byte {
	files := map[string][]byte{"metadata.json": c.Metadata}
	for name, data := range c.optional() {
		if *data != nil {
			files[name] = *data
		}
	}
	return files
}

// ParseContract reads a contract layer. It skips directories and files outside the contract and
// refuses links, other special files and a name it has already read.
func ParseContract(r io.Reader) (Contract, error) {
	c := Contract{Schemas: map[string][]byte{}, Definitions: map[string][]byte{}}
	var haveMetadata bool
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Contract{}, fmt.Errorf("the contract layer: %w", err)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
		default:
			return Contract{}, fmt.Errorf("the contract layer holds %s, which is no regular file", h.Name)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return Contract{}, fmt.Errorf("the contract layer: %w", err)
		}
		dir, base := path.Split(path.Clean(h.Name))
		switch {
		case dir == "" && base == "metadata.json":
			if haveMetadata {
				return Contract{}, fmt.Errorf("the contract layer holds %s twice", base)
			}
			haveMetadata = true
			c.Metadata = data
		case dir == "" && c.optional()[base] != nil:
			to := c.optional()[base]
			if *to != nil {
				return Contract{}, fmt.Errorf("the contract layer holds %s twice", base)
			}
			*to = data
		case dir == "facts/" && path.Ext(base) == ".json":
			layer := strings.TrimSuffix(base, ".json")
			if _, dup := c.Facts[layer]; dup {
				return Contract{}, fmt.Errorf("the contract layer holds %s twice", dir+base)
			}
			c.setFact(layer, data)
		case dir == "schemas/" && path.Ext(base) == ".json":
			if _, dup := c.Schemas[base]; dup {
				return Contract{}, fmt.Errorf("the contract layer holds %s twice", dir+base)
			}
			c.Schemas[base] = data
		case dir == "repart.d/" && path.Ext(base) == ".conf":
			if _, dup := c.Definitions[base]; dup {
				return Contract{}, fmt.Errorf("the contract layer holds %s twice", dir+base)
			}
			c.Definitions[base] = data
		}
	}
	if err := c.check(); err != nil {
		return Contract{}, err
	}
	return c, nil
}

// ReadContract reads the contract layer of a chalkos image.
//
//   - It refuses a layer larger than a contract may be by its descriptor's size, before reading it.
//   - It reads a smaller layer to its end before parsing it. go-containerregistry checks a remote
//     blob's digest only at end of stream, and archive/tar stops at its end-of-archive marker, so
//     parsing straight from the layer's reader would accept a layer tampered with in transit.
func ReadContract(img v1.Image) (Contract, error) {
	m, err := img.Manifest()
	if err != nil {
		return Contract{}, err
	}
	d, err := find(m, ContractType)
	if err != nil {
		return Contract{}, err
	}
	if d.Size > maxContract {
		return Contract{}, fmt.Errorf("its contract layer is %d bytes, more than the %d a contract may be", d.Size, maxContract)
	}
	l, err := img.LayerByDigest(d.Digest)
	if err != nil {
		return Contract{}, err
	}
	rc, err := l.Compressed()
	if err != nil {
		return Contract{}, err
	}
	data, err := io.ReadAll(io.LimitReader(rc, maxContract+1))
	if cerr := rc.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Contract{}, fmt.Errorf("its contract layer: %w", err)
	}
	if int64(len(data)) > maxContract {
		return Contract{}, fmt.Errorf("its contract layer is more than the %d bytes a contract may be", maxContract)
	}
	return ParseContract(bytes.NewReader(data))
}
