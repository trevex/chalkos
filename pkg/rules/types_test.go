package rules

import (
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestSchemaTypesOf(t *testing.T) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(`{"type":"object","additionalProperties":false,"properties":{"voters":{"type":"array","items":{"type":"object","additionalProperties":false,"properties":{"lagBytes":{"type":"integer"}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("facts.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("facts.json")
	if err != nil {
		t.Fatal(err)
	}
	st, err := NewSchemaTypes("facts")
	if err != nil {
		t.Fatal(err)
	}
	x := st.Of(s, nil)
	e, err := cel.NewCustomEnv(append(BaseEnvOptions(), cel.CustomTypeProvider(st), cel.Variable("x", x))...)
	if err != nil {
		t.Fatal(err)
	}
	if _, iss := e.Compile("x.voters.all(v, v.lagBytes < 5)"); iss.Err() != nil {
		t.Errorf("all: %v", iss.Err())
	}
	if _, iss := e.Compile("x.voters[0].lag"); iss.Err() == nil || !strings.Contains(iss.Err().Error(), "undefined field 'lag'") {
		t.Errorf("lag: %v", iss.Err())
	}
}
