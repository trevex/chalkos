package display_test

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/structpb"

	"github.com/chalkos-dev/chalkos/pkg/hook/display"
)

// The schema is the facts schema of a hook that answers a Status: what a status hook in any
// language declares.
func TestSchema(t *testing.T) {
	data, err := json.Marshal(display.Schema().AsMap())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"additionalProperties":false,"properties":{"blocks":{"items":{"additionalProperties":false,"properties":{"line":{"type":"string"},"problem":{"type":"boolean"},"table":{"additionalProperties":false,"properties":{"columns":{"items":{"type":"string"},"type":["array","null"]},"rows":{"items":{"items":{"type":"string"},"type":["array","null"]},"type":["array","null"]}},"required":["columns","rows"],"type":"object","x-chalkos-order":["columns","rows"]}},"required":["line"],"type":"object","x-chalkos-order":["line","table","problem"]},"type":["array","null"]}},"required":["blocks"],"type":"object"}`
	if string(data) != want {
		t.Errorf("schema:\n%s\nwant:\n%s", data, want)
	}
	if !display.IsSchema(display.Schema()) {
		t.Error("IsSchema refuses the schema")
	}
	// A hook in another language may declare the schema without the order of its properties.
	var unordered structpb.Struct
	if err := unordered.UnmarshalJSON([]byte(strings.ReplaceAll(strings.ReplaceAll(want, `,"x-chalkos-order":["columns","rows"]`, ""), `,"x-chalkos-order":["line","table","problem"]`, ""))); err != nil {
		t.Fatal(err)
	}
	if !display.IsSchema(&unordered) {
		t.Error("IsSchema refuses the schema without x-chalkos-order")
	}
	other, _ := structpb.NewStruct(map[string]any{"type": "object"})
	if display.IsSchema(other) || display.IsSchema(nil) {
		t.Error("IsSchema takes another schema")
	}
}

// Decode reads a status hook's facts, refusing fields the schema lacks.
func TestDecode(t *testing.T) {
	facts, err := structpb.NewStruct(map[string]any{"blocks": []any{
		map[string]any{"line": "peers:", "table": map[string]any{"columns": []any{"PEER"}, "rows": []any{[]any{"n2"}}}, "problem": true},
		map[string]any{"line": "greeting: hello"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	s, err := display.Decode(facts.AsMap())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Blocks) != 2 || !s.Blocks[0].Problem || s.Blocks[0].Table.Rows[0][0] != "n2" || s.Blocks[1].Table != nil {
		t.Errorf("Decode = %+v", s)
	}
	bad, _ := structpb.NewStruct(map[string]any{"blocks": []any{map[string]any{"line": "x", "colour": "red"}}})
	if _, err := display.Decode(bad.AsMap()); err == nil || !strings.Contains(err.Error(), "colour") {
		t.Errorf("Decode of an unknown field: %v", err)
	}
}

// HooksOf reads the status hooks an orchestration.json names, and none of a descriptor without.
func TestHooksOf(t *testing.T) {
	h, err := display.HooksOf([]byte(`{"apiVersion":"x","flavor":"chalktest","status":{"hook":"status","admin":"status-admin","columns":[]}}`))
	if err != nil || h != (display.Hooks{Hook: "status", Admin: "status-admin"}) {
		t.Errorf("HooksOf = %+v, %v", h, err)
	}
	for _, data := range []string{"", `{"flavor":"chalktest"}`} {
		if h, err := display.HooksOf([]byte(data)); err != nil || h != (display.Hooks{}) {
			t.Errorf("HooksOf(%q) = %+v, %v", data, h, err)
		}
	}
	if _, err := display.HooksOf([]byte("{")); err == nil {
		t.Error("HooksOf takes broken JSON")
	}
}
