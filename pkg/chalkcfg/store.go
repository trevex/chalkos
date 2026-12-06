// Package chalkcfg is the command that prints a node's config documents, as chalkd writes them
// below /run/chalkos/config for the node's services.
package chalkcfg

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// store is where chalkd writes the node's documents (below run, as slot.WriteRuntime does), where
// the image keeps its kinds' schemas, whose names tell a declared kind without documents from an
// unknown one and whose contents tell whether a kind is withheld, and the credentials of the unit
// chalkcfg runs in, which hold the documents of the withheld kinds it is granted; empty outside a
// unit with credentials.
type store struct {
	run, schemas, credentials string
}

// node is what chalkcfg read of a store at once: the kinds by name and the documents.
type node struct {
	kinds map[string]*kindInfo
	docs  config.Documents
}

// kindInfo is what the node has of a kind: the groups it is in, one unless /run was tampered
// with, its number of documents, whether a schema of the kind declares it withheld, and whether
// the unit holds documents of a withheld kind among its credentials.
type kindInfo struct {
	groups    []string
	documents int
	withheld  bool
	granted   bool
}

// secretKind is the kind of Secrets, which chalkcfg never prints.
const secretKind = "Secret"

// read reads the declared kinds and the node's documents. slot.ReadRuntime resolves the
// /run/chalkos/config link once, so all documents come from one config, which chalkd replaces by
// pointing the link at a new directory. The documents of withheld kinds come from the unit's
// credentials alone. Every command reads every document, so a file that does not decode fails
// every command.
func (s store) read() (node, error) {
	runtime, err := slot.ReadRuntime(s.run)
	if err != nil {
		return node{}, err
	}
	n := node{kinds: map[string]*kindInfo{}}
	add := func(apiVersion, kind string) *kindInfo {
		k := n.kinds[kind]
		if k == nil {
			k = &kindInfo{}
			n.kinds[kind] = k
		}
		if g := groupOf(apiVersion); !slices.Contains(k.groups, g) {
			k.groups = append(k.groups, g)
			slices.Sort(k.groups)
		}
		return k
	}
	// A test may have no schemas.
	declared, err := schema.KindsInDir(s.schemas)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return node{}, err
	}
	for _, d := range declared {
		withheld, err := withheldSchema(filepath.Join(s.schemas, schema.FileName(d)))
		if err != nil {
			return node{}, err
		}
		k := add(d.APIVersion, d.Kind)
		k.withheld = k.withheld || withheld
	}
	// A withheld kind's file below /run is never read, wherever it came from.
	for _, d := range runtime {
		if k := n.kinds[d.Kind]; k == nil || !k.withheld {
			n.docs = append(n.docs, d)
		}
	}
	granted, err := s.grantedDocuments()
	if err != nil {
		return node{}, err
	}
	for _, d := range granted {
		if k := n.kinds[d.Kind]; k != nil && k.withheld {
			k.granted = true
			n.docs = append(n.docs, d)
		}
	}
	for _, d := range n.docs {
		add(d.APIVersion, d.Kind).documents++
	}
	return n, nil
}

// grantedDocuments are the documents of withheld kinds among the unit's credentials, as chalkd
// writes them: document_<Kind>.<name>.json each.
func (s store) grantedDocuments() ([]config.Document, error) {
	if s.credentials == "" {
		return nil, nil
	}
	files, err := filepath.Glob(filepath.Join(s.credentials, "document_*.json"))
	if err != nil {
		return nil, err
	}
	var docs []config.Document
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var obj map[string]any
		if err := json.Unmarshal(data, &obj); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		docs = append(docs, config.FromObject(obj))
	}
	return docs, nil
}

// groupOf is the group of apiVersion.
func groupOf(apiVersion string) string {
	g, _, _ := strings.Cut(apiVersion, "/")
	return g
}

// group returns the group of a kind named by its name alone.
func (n node) group(kind string) (string, error) {
	if kind == secretKind {
		return "", errors.New("Secrets are never printed: a service gets the values its kinds reference as the systemd credentials secret_<secret>.<key>")
	}
	if k, ok := n.kinds[kind]; ok && k.withheld && !k.granted {
		return "", fmt.Errorf("%s documents are printed only in a unit granted the kind: the image withholds them from the node's config, and a granted unit gets them as its credentials document_%s.<name>.json", kind, kind)
	}
	kinds := maps.Clone(n.kinds)
	maps.DeleteFunc(kinds, withheldKind)
	k, ok := kinds[kind]
	if !ok {
		return "", fmt.Errorf("the image declares no kind %s; it declares %s", kind, strings.Join(slices.Sorted(maps.Keys(kinds)), ", "))
	}
	if len(k.groups) > 1 {
		return "", fmt.Errorf("the kind %s is in more than one group (%s), and chalkcfg names kinds by their names alone", kind, strings.Join(k.groups, ", "))
	}
	return k.groups[0], nil
}

// documents returns the node's document of a kind with the given name, or, for an empty name, all
// its documents of the kind in name order. A declared kind of which the node has no documents
// gives none and no error.
func (n node) documents(kind, name string) ([]config.Document, error) {
	g, err := n.group(kind)
	if err != nil {
		return nil, err
	}
	var docs []config.Document
	for _, d := range n.docs {
		if d.Kind == kind && groupOf(d.APIVersion) == g && (name == "" || d.Name == name) {
			docs = append(docs, d)
		}
	}
	if name != "" && len(docs) == 0 {
		return nil, fmt.Errorf("the node has no %s named %q", kind, name)
	}
	return docs, nil
}

// withheldKind tells whether kind is Secret or withheld from the unit chalkcfg runs in, for
// maps.DeleteFunc on the kinds by name.
func withheldKind(kind string, k *kindInfo) bool {
	return kind == secretKind || k.withheld && !k.granted
}

// withheldSchema tells whether the kind's schema at path declares the kind withheld, by the
// withheld field of its x-chalkos-kind.
func withheldSchema(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var sch struct {
		Kind struct {
			Withheld bool `json:"withheld"`
		} `json:"x-chalkos-kind"`
	}
	if err := json.Unmarshal(data, &sch); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return sch.Kind.Withheld, nil
}
