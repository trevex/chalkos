package materials

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
)

// IndexFile is the file of a node's materials directory that names their cluster, the store
// version they were cut from, and what each material is, without its secret bytes. Rules read it
// as the built-in fact materials.
const IndexFile = "materials.json"

// Index is what a node's materials directory holds: the cluster and store version of the
// delivery that wrote it, and each material's public description by name.
type Index struct {
	Cluster      string                `json:"cluster"`
	StoreVersion uint64                `json:"storeVersion"`
	Materials    map[string]IndexEntry `json:"materials"`
}

// IndexEntry is a material of an Index: what a node may tell about it, never its secret bytes.
type IndexEntry struct {
	Type   Type   `json:"type"`
	Digest string `json:"digest"`
	// Key is whether the node holds the private key of an x509-ca, a signing-key or a leaf; nil
	// for the other types, whose value is the secret itself.
	Key *bool `json:"key,omitempty"`
	// NotBefore and NotAfter are the validity of an x509-ca's current certificate and of a leaf.
	NotBefore *time.Time `json:"notBefore,omitempty"`
	NotAfter  *time.Time `json:"notAfter,omitempty"`
	// KeyName is a named-symmetric-key's current name, such as the name an encryption config
	// gives the key.
	KeyName string `json:"keyName,omitempty"`
	// Accepted is how many values the node accepts besides the current one, more than none while
	// the material rotates.
	Accepted int `json:"accepted"`
	// CrossSigned is whether the node holds an x509-ca's cross certificate, while a rotation of
	// it records one.
	CrossSigned bool `json:"crossSigned,omitempty"`
}

// Describe is what m, a delivered material, is without its secret bytes; it refuses a material
// FilesOf refuses. A certificate that does not parse as X.509 has no validity.
func Describe(m *nodev1.Material) (IndexEntry, error) {
	f, err := FilesOf(m)
	if err != nil {
		return IndexEntry{}, err
	}
	e := IndexEntry{Type: f.Type, Digest: Digest(m), Accepted: len(m.GetAccepted()), CrossSigned: len(f.Cross) > 0}
	switch f.Type {
	case X509CA, Leaf:
		key := len(f.Key) > 0
		e.Key = &key
		if block, _ := pem.Decode(f.Cert); block != nil {
			if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
				notBefore, notAfter := cert.NotBefore.UTC(), cert.NotAfter.UTC()
				e.NotBefore, e.NotAfter = &notBefore, &notAfter
			}
		}
	case SigningKey:
		key := len(f.Key) > 0
		e.Key = &key
	case NamedSymmetricKey:
		e.KeyName = f.Name
	}
	return e, nil
}

// NamedKey is an accepted value of a named-symmetric-key: its name and its key's bytes.
type NamedKey struct {
	Name string `json:"name"`
	Key  []byte `json:"key"`
}

// Files is one material as a node holds it. An x509-ca holds Cert, Key when shared with its key,
// Accepted, PEM certificates, and Cross, its cross certificate while it rotates; a signing-key Key or, shared as trust, Public, and Accepted, PEM
// public keys; a named-symmetric-key Name, KeyBytes and Accepted, the JSON of its NamedKeys; a
// random value Value and Accepted, the JSON of its old values; a leaf Cert and Key.
type Files struct {
	Type                        Type
	Cert, Key, Public, Accepted []byte
	Cross                       []byte
	Value, KeyBytes             []byte
	Name                        string
}

// String names the material's type and never prints a key or a value.
func (f Files) String() string { return fmt.Sprintf("materials.Files{type: %s, redacted}", f.Type) }

// GoString redacts like String.
func (f Files) GoString() string { return f.String() }

// files are the material's files by name, the empty ones left out.
func (f Files) files() map[string][]byte {
	out := map[string][]byte{}
	add := func(name string, data []byte) {
		if len(data) > 0 {
			out[name] = data
		}
	}
	add("cert.pem", f.Cert)
	add("key.pem", f.Key)
	add("pub.pem", f.Public)
	add("cross.pem", f.Cross)
	add("value", f.Value)
	add("key", f.KeyBytes)
	add("name", []byte(f.Name))
	switch f.Type {
	case NamedSymmetricKey, Random:
		add("accepted.json", f.Accepted)
	default:
		add("accepted.pem", f.Accepted)
	}
	return out
}

// FilesOf reads a delivered material into the files a node holds of it, refusing one that holds
// what its type does not.
func FilesOf(m *nodev1.Material) (Files, error) {
	f := Files{Type: Type(m.GetType())}
	fail := func(format string, args ...any) (Files, error) {
		return Files{}, fmt.Errorf("material %s: "+format, append([]any{m.GetName()}, args...)...)
	}
	if f.Type != Leaf && len(m.GetLeaf()) > 0 {
		return fail("only a leaf holds a leaf")
	}
	if f.Type != NamedSymmetricKey && m.GetCurrentName() != "" {
		return fail("only a named-symmetric-key has a name")
	}
	if f.Type != X509CA && len(m.GetCrossSigned()) > 0 {
		return fail("only an x509-ca holds a cross certificate")
	}
	switch f.Type {
	case X509CA, Leaf:
		data := m.GetCurrent()
		if f.Type == Leaf {
			data = m.GetLeaf()
			if len(m.GetCurrent())+len(m.GetAccepted()) > 0 {
				return fail("a leaf holds its certificate and key alone")
			}
		}
		var err error
		if f.Cert, f.Key, err = splitPEM(data); err != nil {
			return fail("%w", err)
		}
		if len(f.Cert) == 0 || (f.Type == Leaf && len(f.Key) == 0) {
			return fail("holds no certificate and key")
		}
		f.Accepted = bytes.Join(m.GetAccepted(), nil)
		if f.Type == X509CA {
			f.Cross = m.GetCrossSigned()
		}
	case SigningKey:
		block, _ := pem.Decode(m.GetCurrent())
		switch {
		case block == nil:
			return fail("holds no PEM key")
		case block.Type == "PUBLIC KEY":
			f.Public = m.GetCurrent()
		default:
			f.Key = m.GetCurrent()
		}
		f.Accepted = bytes.Join(m.GetAccepted(), nil)
	case NamedSymmetricKey:
		if m.GetCurrentName() == "" || len(m.GetCurrent()) == 0 {
			return fail("a named-symmetric-key holds a name and a key")
		}
		f.Name, f.KeyBytes = m.GetCurrentName(), m.GetCurrent()
		if len(m.GetAccepted()) > 0 {
			keys := make([]NamedKey, 0, len(m.GetAccepted()))
			for _, a := range m.GetAccepted() {
				var k NamedKey
				if err := json.Unmarshal(a, &k); err != nil || k.Name == "" || len(k.Key) == 0 {
					return fail("an accepted key is no JSON {\"name\", \"key\"}")
				}
				keys = append(keys, k)
			}
			f.Accepted, _ = json.Marshal(keys)
		}
	case Random:
		if len(m.GetCurrent()) == 0 {
			return fail("holds no value")
		}
		f.Value = m.GetCurrent()
		if len(m.GetAccepted()) > 0 {
			f.Accepted, _ = json.Marshal(m.GetAccepted())
		}
	default:
		return fail("type %q is none of x509-ca, signing-key, named-symmetric-key, random, leaf", m.GetType())
	}
	return f, nil
}

// splitPEM splits PEM data into its certificates and its key.
func splitPEM(data []byte) (certs, key []byte, err error) {
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			if len(bytes.TrimSpace(rest)) > 0 {
				return nil, nil, errors.New("holds data that is no PEM")
			}
			return certs, key, nil
		}
		if block.Type == "CERTIFICATE" {
			certs = append(certs, pem.EncodeToMemory(block)...)
			continue
		}
		if key != nil {
			return nil, nil, errors.New("holds two keys")
		}
		key = pem.EncodeToMemory(block)
	}
}

// AcceptedKeys are a named-symmetric-key's accepted keys.
func (f Files) AcceptedKeys() ([]NamedKey, error) {
	if len(f.Accepted) == 0 {
		return nil, nil
	}
	var keys []NamedKey
	err := json.Unmarshal(f.Accepted, &keys)
	return keys, err
}

// Digest identifies a delivered material: the sha256 of its deterministic protobuf encoding.
func Digest(m *nodev1.Material) string {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Status is what the node's Status reports of the materials of the index, in name order, without
// the pending units, which only chalkd knows.
func (i Index) Status() *nodev1.MaterialsStatus {
	st := &nodev1.MaterialsStatus{Cluster: i.Cluster, StoreVersion: i.StoreVersion}
	for _, name := range slices.Sorted(maps.Keys(i.Materials)) {
		e := i.Materials[name]
		d := &nodev1.MaterialDigest{Name: name, Digest: e.Digest, Type: string(e.Type), Key: e.Key, KeyName: e.KeyName, Accepted: uint32(e.Accepted)}
		if e.NotBefore != nil {
			d.NotBefore = timestamppb.New(*e.NotBefore)
		}
		if e.NotAfter != nil {
			d.NotAfter = timestamppb.New(*e.NotAfter)
		}
		st.Materials = append(st.Materials, d)
	}
	return st
}

// IndexOf is the index Write writes of ms.
func IndexOf(ms *nodev1.Materials) (Index, error) {
	index := Index{Cluster: ms.GetCluster(), StoreVersion: ms.GetStoreVersion(), Materials: map[string]IndexEntry{}}
	for _, m := range ms.GetMaterials() {
		e, err := Describe(m)
		if err != nil {
			return Index{}, err
		}
		index.Materials[m.GetName()] = e
	}
	return index, nil
}

// Write replaces the materials below dir with ms: a directory of each material's files, readable
// by root alone, and IndexFile. The new set is written next to dir and exchanged with it in one
// rename, so a reader or a power cut finds either set whole.
func Write(dir string, ms *nodev1.Materials) error {
	index := Index{Cluster: ms.GetCluster(), StoreVersion: ms.GetStoreVersion(), Materials: map[string]IndexEntry{}}
	sets := map[string]map[string][]byte{}
	for _, m := range ms.GetMaterials() {
		if !namePattern.MatchString(m.GetName()) {
			return fmt.Errorf("material %q: a name starts with a lower-case letter and holds letters and digits", m.GetName())
		}
		if _, ok := sets[m.GetName()]; ok {
			return fmt.Errorf("material %s: delivered twice", m.GetName())
		}
		f, err := FilesOf(m)
		if err != nil {
			return err
		}
		e, err := Describe(m)
		if err != nil {
			return err
		}
		sets[m.GetName()] = f.files()
		index.Materials[m.GetName()] = e
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	if err := removeStale(dir); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(dir)+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o700); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(sets)) {
		if err := os.Mkdir(filepath.Join(tmp, name), 0o700); err != nil {
			return err
		}
		for file, data := range sets[name] {
			if err := atomicfile.WriteNew(filepath.Join(tmp, name, file), data, 0o400); err != nil {
				return err
			}
		}
		if err := atomicfile.SyncDir(filepath.Join(tmp, name)); err != nil {
			return err
		}
	}
	data, err := json.Marshal(index)
	if err != nil {
		return err
	}
	if err := atomicfile.WriteNew(filepath.Join(tmp, IndexFile), append(data, '\n'), 0o400); err != nil {
		return err
	}
	if err := atomicfile.SyncDir(tmp); err != nil {
		return err
	}
	// The old set ends up at tmp, which the deferred RemoveAll removes.
	err = unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, dir, unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.ENOENT) {
		err = os.Rename(tmp, dir)
	}
	if err != nil {
		return fmt.Errorf("replace %s: %w", dir, err)
	}
	return atomicfile.SyncDir(parent)
}

// removeStale removes the sets an interrupted Write left next to dir.
func removeStale(dir string) error {
	stale, err := filepath.Glob(filepath.Join(filepath.Dir(dir), "."+filepath.Base(dir)+"-*"))
	if err != nil {
		return err
	}
	for _, p := range stale {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}

// ReadIndex reads the index of the materials below dir; an error wrapping fs.ErrNotExist when the
// node holds none.
func ReadIndex(dir string) (Index, error) {
	data, err := os.ReadFile(filepath.Join(dir, IndexFile))
	if err != nil {
		return Index{}, err
	}
	var index Index
	if err := json.Unmarshal(data, &index); err != nil {
		return Index{}, fmt.Errorf("parse %s: %w", filepath.Join(dir, IndexFile), err)
	}
	return index, nil
}

// Snapshot is one generation of the materials below a directory, read whole.
type Snapshot struct {
	Index Index
	files map[string]Files
}

// readHook, when set, is called before each file of a material is read, with its path relative
// to the materials directory; a test writes a new generation there.
var readHook func(file string)

// Open reads the materials below dir, one generation whole: a Write that exchanges the directory
// while Open reads it makes Open read the new one. An error wrapping fs.ErrNotExist when the node
// holds none.
func Open(dir string) (Snapshot, error) {
	for range 10 {
		s, replaced, err := open(dir)
		if !replaced {
			return s, err
		}
	}
	return Snapshot{}, fmt.Errorf("the materials below %s changed each time they were read", dir)
}

// open reads the materials below dir through one handle of the directory; replaced is true when
// a Write exchanged the directory meanwhile, which then removes what open read from.
func open(dir string) (_ Snapshot, replaced bool, _ error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Snapshot{}, false, err
	}
	defer root.Close()
	s, err := read(root, dir)
	// The generation open read stays at dir as long as no Write exchanged it, and one exchanged
	// away never returns: the handle keeps its inode from being reused.
	held, statErr := root.Stat(".")
	now, nowErr := os.Stat(dir)
	if statErr != nil || nowErr != nil || !os.SameFile(held, now) {
		return Snapshot{}, true, nil
	}
	return s, false, err
}

// read reads the index and every material it names below root, whose path is dir.
func read(root *os.Root, dir string) (Snapshot, error) {
	data, err := root.ReadFile(IndexFile)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{files: map[string]Files{}}
	if err := json.Unmarshal(data, &s.Index); err != nil {
		return Snapshot{}, fmt.Errorf("parse %s: %w", filepath.Join(dir, IndexFile), err)
	}
	for _, name := range slices.Sorted(maps.Keys(s.Index.Materials)) {
		f, err := readMaterial(root, name, s.Index.Materials[name].Type)
		if err != nil {
			// A material the index names is no material the node lacks.
			return Snapshot{}, fmt.Errorf("material %s: %s", name, err)
		}
		s.files[name] = f
	}
	return s, nil
}

// readMaterial reads the files of the material name of the type below root.
func readMaterial(root *os.Root, name string, typ Type) (Files, error) {
	f := Files{Type: typ}
	fields := map[string]*[]byte{
		"cert.pem": &f.Cert, "key.pem": &f.Key, "pub.pem": &f.Public, "value": &f.Value, "key": &f.KeyBytes,
		"accepted.pem": &f.Accepted, "accepted.json": &f.Accepted, "cross.pem": &f.Cross,
	}
	d, err := root.Open(name)
	if err != nil {
		return Files{}, err
	}
	entries, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return Files{}, err
	}
	for _, e := range entries {
		file := filepath.Join(name, e.Name())
		if readHook != nil {
			readHook(file)
		}
		data, err := root.ReadFile(file)
		if err != nil {
			return Files{}, err
		}
		if e.Name() == "name" {
			f.Name = string(data)
		} else if field, ok := fields[e.Name()]; ok {
			*field = data
		}
	}
	return f, nil
}

// Read is the material of the name in the snapshot; an error wrapping fs.ErrNotExist when the
// snapshot holds none of the name.
func (s Snapshot) Read(name string) (Files, error) {
	f, ok := s.files[name]
	if !ok {
		return Files{}, fmt.Errorf("material %s: %w", name, fs.ErrNotExist)
	}
	return f, nil
}

// Read reads one material below dir, from a snapshot of them; an error wrapping fs.ErrNotExist
// when the node holds no material of the name.
func Read(dir, name string) (Files, error) {
	s, err := Open(dir)
	if err != nil {
		return Files{}, err
	}
	return s.Read(name)
}

// GrantDir is the directory below runDir that Grant gives the unit its files in.
func GrantDir(runDir, unit string) string { return filepath.Join(runDir, "materials", unit) }

// changedFile is the file below runDir that holds when Grant last changed the unit's files.
func changedFile(runDir, unit string) string {
	return filepath.Join(runDir, "materials-changed", unit)
}

// copyingFile is the file below runDir that marks a copy of the unit's files that Grant began and
// has not finished. A unit may start while the copy is under way and read files from before, so
// the mark stays until Grant records when the copy finished, also across a failed Grant and a
// retry that finds the files already copied.
func copyingFile(runDir, unit string) string {
	return filepath.Join(runDir, "materials-copying", unit)
}

// copying reports whether Grant began a copy of the unit's files below runDir and has not
// finished it.
func copying(runDir, unit string) (bool, error) {
	_, err := os.Stat(copyingFile(runDir, unit))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// MarkChanged records at, a time on CLOCK_MONOTONIC, as when the unit's granted files below runDir
// last changed.
func MarkChanged(runDir, unit string, at time.Duration) error {
	path := changedFile(runDir, unit)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.WriteFile(path, []byte(strconv.FormatInt(at.Microseconds(), 10)), 0o600)
}

// Changed is when Grant last finished changing the unit's files below runDir, on CLOCK_MONOTONIC,
// to the microsecond as systemd keeps its monotonic times; zero when it never did since boot. The
// monotonic clock does not step with the wall clock.
func Changed(runDir, unit string) (time.Duration, error) {
	data, err := os.ReadFile(changedFile(runDir, unit))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	us, err := strconv.ParseInt(string(data), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", changedFile(runDir, unit), err)
	}
	return time.Duration(us) * time.Microsecond, nil
}

// monotonic is the time on CLOCK_MONOTONIC.
func monotonic() (time.Duration, error) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return 0, err
	}
	return time.Duration(ts.Nano()), nil
}

// NodeFiles are the node's own certificate as the pseudo-material Node: its chain and its key, from
// data, which holds both in PEM, as chalkd keeps them.
func NodeFiles(data []byte) (Files, error) {
	cert, key, err := splitPEM(data)
	switch {
	case err != nil:
		return Files{}, fmt.Errorf("the node certificate: %w", err)
	case len(cert) == 0 || len(key) == 0:
		return Files{}, errors.New("the node certificate holds no certificate and key")
	}
	return Files{Type: Leaf, Cert: cert, Key: key}, nil
}

// Grant gives each unit of grants the files of the materials it names, copied from the materials
// below dir, and of node, the node's own certificate, for a unit granted Node, to
// runDir/materials/<unit>/<material>.<file>, readable by root alone, which the unit loads with
// LoadCredential=material:<that directory>. node is read only when a unit is granted Node. Every
// granted unit gets its directory, empty while the node holds none of its materials, as systemd
// refuses to start a unit whose credential path is missing; the directory of a unit no longer
// granted is removed. It returns the units whose copies changed, in name order: they read their
// credentials when they start, so the caller restarts them. Changed tells when each unit's copies
// last changed.
func Grant(runDir string, grants map[string][]string, dir string, node func() (Files, error)) (changed []string, err error) {
	want, err := grantFiles(grants, dir, node)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(runDir, "materials")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if _, ok := grants[e.Name()]; !ok {
			if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
				return nil, err
			}
		}
	}
	for _, unit := range slices.Sorted(maps.Keys(want)) {
		gdir := GrantDir(runDir, unit)
		same, err := holdsFiles(gdir, want[unit])
		if err != nil {
			return nil, err
		}
		unfinished, err := copying(runDir, unit)
		if err != nil {
			return nil, err
		}
		if same && !unfinished {
			continue
		}
		if !same {
			// Marked before the files change, so the unit is pending until the copy finished,
			// also when the copy is interrupted.
			if err := os.MkdirAll(filepath.Dir(copyingFile(runDir, unit)), 0o700); err != nil {
				return nil, err
			}
			if err := atomicfile.WriteFile(copyingFile(runDir, unit), nil, 0o600); err != nil {
				return nil, err
			}
			if err := syncFiles(gdir, want[unit]); err != nil {
				return nil, err
			}
		}
		// Recorded once the copy finished: a unit that started before, even while the copy was
		// under way, may have read the files from before.
		now, err := monotonic()
		if err != nil {
			return nil, err
		}
		if err := MarkChanged(runDir, unit, now); err != nil {
			return nil, err
		}
		if err := os.Remove(copyingFile(runDir, unit)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		changed = append(changed, unit)
	}
	return changed, nil
}

// Stale are the units of grants whose directory below runDir does not hold the files Grant gives
// them from the materials below dir now, as after a Grant interrupted once the materials changed,
// and those whose copy Grant began and has not finished, in name order.
func Stale(runDir string, grants map[string][]string, dir string, node func() (Files, error)) ([]string, error) {
	want, err := grantFiles(grants, dir, node)
	if err != nil {
		return nil, err
	}
	var stale []string
	for _, unit := range slices.Sorted(maps.Keys(want)) {
		same, err := holdsFiles(GrantDir(runDir, unit), want[unit])
		if err != nil {
			return nil, err
		}
		unfinished, err := copying(runDir, unit)
		if err != nil {
			return nil, err
		}
		if !same || unfinished {
			stale = append(stale, unit)
		}
	}
	return stale, nil
}

// grantFiles are the files Grant gives each unit of grants, by unit and file name, all from one
// generation of the materials below dir.
func grantFiles(grants map[string][]string, dir string, node func() (Files, error)) (map[string]map[string][]byte, error) {
	held, err := Open(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	want := map[string]map[string][]byte{}
	for unit, names := range grants {
		if unit == "" || unit != filepath.Base(unit) || unit[0] == '.' {
			return nil, fmt.Errorf("the granted unit %q is no unit name", unit)
		}
		files := map[string][]byte{}
		for _, name := range names {
			var f Files
			var err error
			if name == Node {
				f, err = node()
			} else {
				f, err = held.Read(name)
			}
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for file, data := range f.files() {
				files[name+"."+file] = data
			}
		}
		want[unit] = files
	}
	return want, nil
}

// holdsFiles reports whether dir holds files and nothing else; false when dir is missing.
func holdsFiles(dir string, files map[string][]byte) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || len(entries) != len(files) {
		return false, err
	}
	for _, e := range entries {
		want, ok := files[e.Name()]
		if !ok {
			return false, nil
		}
		have, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil || !bytes.Equal(have, want) {
			return false, err
		}
	}
	return true, nil
}

// syncFiles makes dir hold files and nothing else.
func syncFiles(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, keep := files[e.Name()]; !keep {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(dir, name)
		if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, files[name]) {
			continue
		}
		if err := atomicfile.Replace(path, files[name], 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Reader reads delivered materials as Read reads those a node holds.
func Reader(ms *nodev1.Materials) func(name string) (Files, error) {
	return func(name string) (Files, error) {
		for _, m := range ms.GetMaterials() {
			if m.GetName() == name {
				return FilesOf(m)
			}
		}
		return Files{}, fmt.Errorf("material %s: %w", name, fs.ErrNotExist)
	}
}
