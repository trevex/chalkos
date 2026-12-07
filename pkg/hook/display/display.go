// Package display is the display schema status.chalkos.dev/v1: the facts a flavor's status hook
// answers, which chalkctl status, statusview and the console render the same way for every
// flavor. A status is a list of blocks, each a line with an optional table under it and a flag
// that marks it as a problem. A hook written in Go answers a Status; a hook in another language
// declares Schema as its facts schema, which an image's build checks.
package display

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// APIVersion names the display schema.
const APIVersion = "status.chalkos.dev/v1"

// Status is a status hook's facts.
type Status struct {
	Blocks []Block `json:"blocks"`
}

// Block is a line of the status, with an optional table under it. Problem marks what is wrong:
// chalkctl status counts it among the node's problems and the console shows it in its warning
// colour.
type Block struct {
	Line    string `json:"line"`
	Table   *Table `json:"table,omitempty"`
	Problem bool   `json:"problem,omitempty"`
}

// Table is a table under a block's line: its column headings and its rows of cells.
type Table struct {
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// schema is the facts schema of a hook that answers a Status.
var schema = hook.Describe(hook.Read("status", func(context.Context, hook.Call, hook.None) hook.Result[Status] {
	return hook.OK(Status{}, "")
})).Hooks[0].Facts

// Schema is the JSON Schema of a status hook's facts, as Describe gives it of a hook that answers
// a Status.
func Schema() *structpb.Struct { return proto.CloneOf(schema) }

// IsSchema reports whether s, a hook's facts schema, is the display schema, with or without the
// order of its properties.
func IsSchema(s *structpb.Struct) bool { return s != nil && hook.SameSchema(s, schema) }

// Decode reads a status hook's facts, as a decoded JSON object, refusing fields the schema lacks.
func Decode(facts map[string]any) (Status, error) {
	data, err := json.Marshal(facts)
	if err != nil {
		return Status{}, err
	}
	var s Status
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Status{}, fmt.Errorf("the status is not of %s: %w", APIVersion, err)
	}
	return s, nil
}

// Hooks are the hooks an orchestration descriptor names for its flavor's status: Hook, which a
// reader may call, and Admin, which the renderers call only with the admin role or on the console.
// Either is empty when the descriptor names none.
type Hooks struct {
	Hook  string `json:"hook"`
	Admin string `json:"admin"`
}

// HooksOf reads the status hooks of an image's orchestration.json, empty without a descriptor. It
// reads the status alone, so a renderer links no part of the descriptor's checks.
func HooksOf(orchestration []byte) (Hooks, error) {
	if len(orchestration) == 0 {
		return Hooks{}, nil
	}
	var d struct {
		Status Hooks `json:"status"`
	}
	if err := json.Unmarshal(orchestration, &d); err != nil {
		return Hooks{}, fmt.Errorf("orchestration.json: %w", err)
	}
	return d.Status, nil
}
