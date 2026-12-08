// Package schema reads the config contract of a chalkos image: metadata.json and a schemas
// directory with one JSON Schema per kind. A running node has only /etc/chalkos/schemas, since
// metadata's rootHash is computed over the image itself, so each schema names its own kind in
// "x-chalkos-kind".
package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// metadataVersion is the version of metadata.json this package reads.
const metadataVersion = 0

// Metadata is an image directory's metadata.json.
type Metadata struct {
	SchemaVersion int    `json:"schemaVersion"`
	ID            string `json:"id"`
	// Revision and Tag are the git revision and tag the image was built from, as mkImage was
	// given them; empty when it was not. They say where the image came from and decide nothing.
	Revision string `json:"revision"`
	Tag      string `json:"tag"`
	// Name is the image's name, as its os-release names it in CHALKOS_IMAGE.
	Name string `json:"name"`
	// Platform is the platform the image is built for, such as metal or kvm.
	Platform string `json:"platform"`
	// Flavor is the flavor the image carries, as chalkos.flavor names it; empty for a plain image.
	Flavor string `json:"flavor,omitempty"`
	// RootHash is the store's dm-verity root hash, in hex; it identifies the image's content.
	RootHash string `json:"rootHash"`
	// BootstrapCA is the bootstrap CA certificates the image carries, in PEM, from which chalkd
	// in maintenance mode accepts client certificates; empty when the image accepts any client
	// until it is installed.
	BootstrapCA string `json:"bootstrapCA,omitempty"`
	// Annotations are the annotations of the image's OCI manifest, such as its git revision and
	// tag and its flavor's version, as chalkos.imageDirectory.annotations names them.
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Kind is a config kind an image accepts.
type Kind struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	// Multiple tells whether a node's config may hold more than one document of the kind.
	Multiple bool `json:"multiple"`
	// Withheld tells whether the node keeps the kind's documents from the world-readable config:
	// only the units granted the kind get them, as credentials, and no renderer or validator reads
	// them. An effect fires on their changes. A flavor declares it for a kind whose documents carry
	// secrets of their own, and every kind that embeds objects is withheld.
	Withheld bool `json:"withheld,omitempty"`
}

// rootHash is a store's dm-verity root hash as metadata.json and an image's header write it.
var rootHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// IsRootHash tells whether s is a store's dm-verity root hash as metadata.json writes it: 64
// lower-case hex digits.
func IsRootHash(s string) bool { return rootHash.MatchString(s) }

// Schemas is the compiled schema of every kind in a set of schema files. It is built from each
// file's "x-chalkos-kind" alone, so it needs no metadata.json.
type Schemas struct {
	// kinds is in the order of the files' names.
	kinds   []Kind
	schemas map[Kind]*jsonschema.Schema
	// files are the schema files by name, as they were read.
	files map[string][]byte
}

// LoadSchemas compiles every *.json file in dir, naming each by its path in errors. Directories
// are skipped; a link is followed.
func LoadSchemas(dir string) (*Schemas, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		files[e.Name()] = data
	}
	return compile(files, dir)
}

// compile compiles the schema files, by name, and builds the kind list from each file's
// "x-chalkos-kind". A file must be named by FileName for its own kind and no two may declare the
// same kind. Errors name a file by its path below dir, or by its name alone when dir is empty.
func compile(files map[string][]byte, dir string) (*Schemas, error) {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(noLoader{})
	// Draft 2020-12 takes "format" as an annotation; the kinds' schemas assert theirs.
	c.AssertFormat()
	for _, f := range formats {
		c.RegisterFormat(f)
	}
	// Draft 2020-12 compiles a vocabulary only where a metaschema lists it, which the kinds'
	// schemas, of the standard metaschema, do not.
	roots := map[uintptr]bool{}
	c.RegisterVocabulary(vocabulary(roots))
	c.AssertVocabs()
	ss := &Schemas{schemas: map[Kind]*jsonschema.Schema{}, files: files}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(dir, name)
		doc, err := decodeDoc(files[name], path)
		if err != nil {
			return nil, err
		}
		k, kindRules, err := kindOf(doc, path)
		if err != nil {
			return nil, err
		}
		if _, dup := ss.schemas[key(k.APIVersion, k.Kind)]; dup {
			return nil, fmt.Errorf("%s: duplicate kind %s %s", path, k.APIVersion, k.Kind)
		}
		if want := FileName(k); want != name {
			return nil, fmt.Errorf("%s: should be named %s for its kind %s %s", path, want, k.APIVersion, k.Kind)
		}
		roots[mapID(doc.(map[string]any))] = true
		s, err := compileSchema(c, doc, path, name)
		if err != nil {
			return nil, fmt.Errorf("schema of %s %s: %w", k.APIVersion, k.Kind, err)
		}
		extOf(s).ann.KindRules = kindRules
		ss.schemas[key(k.APIVersion, k.Kind)] = s
		ss.kinds = append(ss.kinds, k)
	}
	return ss, nil
}

// Group is the group of k's apiVersion.
func (k Kind) Group() string {
	group, _, _ := strings.Cut(k.APIVersion, "/")
	return group
}

// FileName is the name a schema of k must have, as lib/kinds/schema.nix also builds it.
func FileName(k Kind) string {
	group, version, _ := strings.Cut(k.APIVersion, "/")
	return group + "_" + version + "_" + k.Kind + ".json"
}

// KindsInDir returns the kinds the names of the schema files in dir give, as FileName builds the
// names, in the order of the names. It reads no file, so a kind has its apiVersion and kind
// alone, and it skips directories and the names FileName builds for no kind.
func KindsInDir(dir string) ([]Kind, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var kinds []Kind
	for _, e := range entries {
		base, ok := strings.CutSuffix(e.Name(), ".json")
		parts := strings.Split(base, "_")
		if !ok || e.IsDir() || len(parts) != 3 {
			continue
		}
		kinds = append(kinds, Kind{APIVersion: parts[0] + "/" + parts[1], Kind: parts[2]})
	}
	return kinds, nil
}

// decodeDoc decodes the JSON document of the file at path with jsonschema.UnmarshalJSON, which
// keeps numbers exact.
func decodeDoc(data []byte, path string) (any, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return doc, nil
}

// kindOf reads a schema document's "x-chalkos-kind" object, every schema's own record of the
// kind it validates, and the rules of the kind it declares, refusing keys it does not have.
func kindOf(doc any, path string) (Kind, []Rule, error) {
	m, ok := doc.(map[string]any)
	if !ok {
		return Kind{}, nil, fmt.Errorf("%s: not a JSON object", path)
	}
	xk, ok := m[kindKeyword].(map[string]any)
	if !ok {
		return Kind{}, nil, fmt.Errorf("%s: has no %s object", path, kindKeyword)
	}
	var d kindDecl
	if err := decodeStrict(xk, &d); err != nil {
		return Kind{}, nil, fmt.Errorf("%s: %s: %w", path, kindKeyword, err)
	}
	if d.Group == "" || d.Version == "" || d.Kind == "" {
		return Kind{}, nil, fmt.Errorf("%s: %s is missing group, version or kind", path, kindKeyword)
	}
	if err := takesOf(d.Rules); err != nil {
		return Kind{}, nil, fmt.Errorf("%s: %s: rules: %w", path, kindKeyword, err)
	}
	// A service that read the kind's documents from the world-readable config would read the
	// Secrets an embedded object may be.
	if !d.Withheld && embedsObjects(m) {
		return Kind{}, nil, fmt.Errorf("%s: the spec embeds objects, which may hold Secrets, so %s sets withheld", path, kindKeyword)
	}
	return Kind{APIVersion: d.Group + "/" + d.Version, Kind: d.Kind, Multiple: d.Multiple, Withheld: d.Withheld}, d.Rules, nil
}

// embedsObjects reports whether a schema, a JSON value, marks an embedded object anywhere.
func embedsObjects(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		if v[embeddedObjectKeyword] == true {
			return true
		}
		for _, x := range v {
			if embedsObjects(x) {
				return true
			}
		}
	case []any:
		for _, x := range v {
			if embedsObjects(x) {
				return true
			}
		}
	}
	return false
}

// Kinds returns the kinds the schemas declare.
func (s *Schemas) Kinds() []Kind {
	return append([]Kind(nil), s.kinds...)
}

// Files are the schema files the schemas were compiled from, by name, as a request carries them.
// The caller must not change them.
func (s *Schemas) Files() map[string][]byte { return s.files }

// Kind is the kind of that apiVersion and name, and whether the schemas declare it.
func (s *Schemas) Kind(apiVersion, kind string) (Kind, bool) {
	i := slices.IndexFunc(s.kinds, func(k Kind) bool { return k.APIVersion == apiVersion && k.Kind == kind })
	if i < 0 {
		return Kind{}, false
	}
	return s.kinds[i], true
}

// Withheld tells whether the schemas declare the kind of that apiVersion and name withheld from
// the node's services. A kind they do not declare is not withheld.
func (s *Schemas) Withheld(apiVersion, kind string) bool {
	k, _ := s.Kind(apiVersion, kind)
	return k.Withheld
}

// Validate checks a document against the schema of its apiVersion and kind. The document is
// decoded with jsonschema.UnmarshalJSON, which keeps numbers exact.
func (s *Schemas) Validate(doc map[string]any) error {
	apiVersion, _ := doc["apiVersion"].(string)
	docKind, _ := doc["kind"].(string)
	sch, ok := s.schemas[key(apiVersion, docKind)]
	if !ok {
		return fmt.Errorf("does not accept kind %q of apiVersion %q", docKind, apiVersion)
	}
	if err := sch.Validate(doc); err != nil {
		name := ""
		if md, ok := doc["metadata"].(map[string]any); ok {
			name, _ = md["name"].(string)
		}
		return fmt.Errorf("%s %q: %s", docKind, name, explain(err, docKind, name))
	}
	return nil
}

// ReadMetadata reads an image directory's metadata.json alone, refusing a version this package
// does not read.
func ReadMetadata(dir string) (Metadata, error) {
	b, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if err != nil {
		return Metadata{}, err
	}
	md, err := ParseMetadata(b)
	if err != nil {
		return Metadata{}, fmt.Errorf("%s: %w", dir, err)
	}
	return md, nil
}

// ParseMetadata parses an image's metadata.json, refusing a version this package does not read.
func ParseMetadata(data []byte) (Metadata, error) {
	var md Metadata
	if err := json.Unmarshal(data, &md); err != nil {
		return Metadata{}, fmt.Errorf("parse metadata.json: %w", err)
	}
	if md.SchemaVersion != metadataVersion {
		return Metadata{}, fmt.Errorf("metadata schemaVersion %d is not supported; this chalkos reads version %d", md.SchemaVersion, metadataVersion)
	}
	return md, nil
}

// compileSchema compiles a decoded schema document under a URL built from its file name alone:
// jsonschema would otherwise treat the path as a URL and misread one containing '%', '#' or '?'.
func compileSchema(c *jsonschema.Compiler, doc any, path, name string) (s *jsonschema.Schema, err error) {
	// The library panics on some schemas, such as a multipleOf too small for math/big; a schema
	// is data, which must not crash chalkd or chalkctl.
	defer func() {
		if r := recover(); r != nil {
			s, err = nil, fmt.Errorf("%s: the schema does not compile: %v", path, r)
		}
	}()
	id := "chalkos:///schemas/" + name
	if err := c.AddResource(id, doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s, err = c.Compile(id)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, locate(err, doc))
	}
	return s, nil
}

// noLoader fetches no schema: a schema may refer to itself, the image's other schemas and the
// JSON Schema metaschemas, which the compiler holds, but never to a file or a URL, which the
// compiler would otherwise read.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("a schema may refer only to the image's schemas, not to %s", url)
}

// The lookup key ignores Multiple, which the schema does not depend on.
func key(apiVersion, kind string) Kind {
	return Kind{APIVersion: apiVersion, Kind: kind}
}

// explain renders a schema validation error as its leaf causes alone, one per line, dropping the
// "jsonschema validation failed with ..." header the library puts on every error, and the
// allOf/anyOf/$ref nodes that group the causes without saying anything of their own.
func explain(err error, docKind, name string) string {
	verr, ok := err.(*jsonschema.ValidationError)
	if !ok {
		return err.Error()
	}
	var lines []string
	for _, leaf := range leafCauses(verr) {
		lines = append(lines, "- "+leafText(leaf, docKind, name))
	}
	// The causes come in the order the library walks maps in, which varies from run to run.
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// leafText is what explain says of a failed assertion of the docKind document by name. The kinds
// module refuses the names that references to a kind reserve with a not on metadata.name, of which
// the library says only that 'not' failed.
func leafText(e *jsonschema.ValidationError, docKind, name string) string {
	if _, ok := e.ErrorKind.(*kind.Not); ok && slices.Equal(e.InstanceLocation, []string{"metadata", "name"}) {
		return fmt.Sprintf("at '/metadata/name': the name %q is reserved: fields that reference a %s use it for something other than a document", name, docKind)
	}
	return e.Error()
}

// leafCauses walks e's causes down to the assertions that failed. In an anyOf it drops the
// branches that fail only on JSON type when another fails for a more specific reason.
func leafCauses(e *jsonschema.ValidationError) []*jsonschema.ValidationError {
	if len(e.Causes) == 0 {
		return []*jsonschema.ValidationError{e}
	}
	causes := e.Causes
	if _, ok := e.ErrorKind.(*kind.AnyOf); ok {
		if better := dropTypeMismatches(causes); better != nil {
			causes = better
		}
	}
	var leaves []*jsonschema.ValidationError
	for _, c := range causes {
		leaves = append(leaves, leafCauses(c)...)
	}
	return leaves
}

// dropTypeMismatches returns the branches of an anyOf that are not a bare "wrong JSON type"
// failure, or nil when that is none of the branches or all of them, telling the caller to keep
// every branch as it is.
func dropTypeMismatches(causes []*jsonschema.ValidationError) []*jsonschema.ValidationError {
	var kept []*jsonschema.ValidationError
	for _, c := range causes {
		if isBareTypeMismatch(c) {
			continue
		}
		kept = append(kept, c)
	}
	if len(kept) == 0 || len(kept) == len(causes) {
		return nil
	}
	return kept
}

// isBareTypeMismatch reports whether e says only that the instance has the wrong JSON type. A
// schema reached through $ref, as networkd's section definitions are, wraps that same verdict in
// a kind.Reference, so the check follows a single-cause chain of those too.
func isBareTypeMismatch(e *jsonschema.ValidationError) bool {
	if _, ok := e.ErrorKind.(*kind.Type); ok {
		return len(e.Causes) == 0
	}
	if _, ok := e.ErrorKind.(*kind.Reference); ok && len(e.Causes) == 1 {
		return isBareTypeMismatch(e.Causes[0])
	}
	return false
}
