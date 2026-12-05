package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
)

// TableAPIVersion is the version of an image's hooks.json.
const TableAPIVersion = "hooks.chalkos.dev/v1"

// TableFile is the hook table's name in an image's contract directory.
const TableFile = "hooks.json"

// The roles a hook may require, as pki names them. The node role is the other nodes' of the
// cluster, and only a built-in hook takes it: chalkd hands a built-in hook the caller's
// certificate, which a program never sees.
const (
	RoleReader   = "reader"
	RoleOperator = "operator"
	RoleAdmin    = "admin"
	RoleNode     = "node"
)

// Table is an image's hook table: every hook of its flavor.
type Table struct {
	APIVersion string           `json:"apiVersion"`
	Flavor     string           `json:"flavor"`
	Hooks      map[string]Entry `json:"hooks"`

	schemas map[string]*hookv1.HookSchema
}

// Entry is one hook of a table: a program, run with Sandbox, or a built-in hook of chalkd's
// plugin for the flavor, with the role a caller needs and the schema the hook describes.
type Entry struct {
	Builtin bool     `json:"builtin,omitempty"`
	Program []string `json:"program,omitempty"`
	Role    string   `json:"role"`
	// Sandbox are the hook's systemd service settings on top of chalkd's hardened ones, as
	// chalkosLib.sandbox gives them: a setting to a string, a number, a bool or a list of strings.
	Sandbox map[string]any  `json:"sandbox,omitempty"`
	Schema  json.RawMessage `json:"schema"`
}

// ParseTable reads a hook table, refusing another version, unknown fields and malformed entries.
func ParseTable(data []byte) (*Table, error) {
	var t Table
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return nil, fmt.Errorf("hooks.json: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("hooks.json: data after the JSON value")
	}
	if t.APIVersion != TableAPIVersion {
		return nil, fmt.Errorf("hooks.json is of %s; this chalkd reads %s", t.APIVersion, TableAPIVersion)
	}
	if t.Flavor == "" {
		return nil, errors.New("hooks.json names no flavor")
	}
	t.schemas = make(map[string]*hookv1.HookSchema, len(t.Hooks))
	// In order, so a table with several problems always reports the same one.
	for _, name := range slices.Sorted(maps.Keys(t.Hooks)) {
		s, err := t.Hooks[name].check(name)
		if err != nil {
			return nil, fmt.Errorf("hooks.json: hook %s: %w", name, err)
		}
		t.schemas[name] = s
	}
	return &t, nil
}

// check checks the entry of the hook called name and returns its schema.
func (e Entry) check(name string) (*hookv1.HookSchema, error) {
	switch {
	case e.Builtin && len(e.Program) > 0:
		return nil, fmt.Errorf("both builtin and a program")
	case !e.Builtin && len(e.Program) == 0:
		return nil, fmt.Errorf("neither builtin nor a program")
	case len(e.Program) > 0 && !filepath.IsAbs(e.Program[0]):
		return nil, fmt.Errorf("the program %q is not an absolute path", e.Program[0])
	}
	switch e.Role {
	case RoleReader, RoleOperator, RoleAdmin:
	case RoleNode:
		if !e.Builtin {
			return nil, errors.New("only a built-in hook can take the node role")
		}
	default:
		return nil, fmt.Errorf("the role %q is none of reader, operator, admin and node", e.Role)
	}
	var s hookv1.HookSchema
	if err := protojson.Unmarshal(e.Schema, &s); err != nil {
		return nil, fmt.Errorf("its schema: %w", err)
	}
	switch {
	case s.Name != name:
		return nil, fmt.Errorf("its schema is of hook %q", s.Name)
	case s.Effect != hookv1.HookSchema_EFFECT_READ && s.Effect != hookv1.HookSchema_EFFECT_WRITE:
		return nil, fmt.Errorf("its schema names no effect")
	}
	if err := checkSchema(&s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Hook is the entry called name and a copy of its schema; false without one, as on a nil table.
func (t *Table) Hook(name string) (Entry, *hookv1.HookSchema, bool) {
	if t == nil {
		return Entry{}, nil, false
	}
	e, ok := t.Hooks[name]
	if !ok {
		return Entry{}, nil, false
	}
	return e, proto.CloneOf(t.schemas[name]), true
}
