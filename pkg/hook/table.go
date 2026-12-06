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
// cluster: chalkd tells the hook which node calls in its ProgramRequest's peer.
const (
	RoleReader   = "reader"
	RoleOperator = "operator"
	RoleAdmin    = "admin"
	RoleNode     = "node"
)

// Table is an image's hook table: every hook of its flavor, and the hooks chalkd itself calls at
// its points.
type Table struct {
	APIVersion string           `json:"apiVersion"`
	Flavor     string           `json:"flavor"`
	Hooks      map[string]Entry `json:"hooks"`
	Points     Points           `json:"points,omitzero"`

	schemas map[string]*hookv1.HookSchema
}

// Points are the hooks of a table that chalkd calls itself, by their names; empty for none.
type Points struct {
	// DeliveryCheck is the hook chalkd calls before a delivery changes the node, as DeliveryCheck
	// declares it.
	DeliveryCheck string `json:"deliveryCheck,omitempty"`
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
	// Materials are the materials, and node for the node's own certificate, a program hook gets as
	// its credentials material_<material>.<file>.
	Materials []string `json:"materials,omitempty"`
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
	if err := t.checkPoints(); err != nil {
		return nil, fmt.Errorf("hooks.json: %w", err)
	}
	return &t, nil
}

// checkPoints checks that each point names a hook of the table of the shape the point calls.
func (t *Table) checkPoints() error {
	name := t.Points.DeliveryCheck
	if name == "" {
		return nil
	}
	s, ok := t.schemas[name]
	switch {
	case !ok:
		return fmt.Errorf("the delivery check %s is no hook of the table", name)
	case s.Effect != hookv1.HookSchema_EFFECT_READ:
		return fmt.Errorf("the delivery check %s writes; a delivery check reads alone", name)
	case !proto.Equal(s.Args, DeliverySchema()):
		return fmt.Errorf("the delivery check %s takes arguments of its own; it takes %s, as hook.DeliveryCheck declares them", name, DeliveryAPIVersion)
	case s.Timeout.AsDuration() > MaxDeliveryTimeout:
		return fmt.Errorf("the delivery check %s may run %v; a delivery check runs %v at most", name, s.Timeout.AsDuration(), MaxDeliveryTimeout)
	}
	return nil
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
	case RoleReader, RoleOperator, RoleAdmin, RoleNode:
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
