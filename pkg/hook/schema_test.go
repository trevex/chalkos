package hook

import (
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/internal/golden"
)

type schemaUser struct {
	Name  string `json:"name"`
	Token string `json:"token" chalkos:"credential"`
}

type schemaArgs struct {
	Node    string            `json:"node"`
	Reboot  bool              `json:"reboot,omitempty"`
	Count   int               `json:"count"`
	Ratio   float64           `json:"ratio,omitempty"`
	Users   []schemaUser      `json:"users"`
	Labels  map[string]string `json:"labels,omitempty"`
	Primary *schemaUser       `json:"primary,omitempty"`
	Skipped string            `json:"-"`
}

// schemaFacts are facts as encoding/json encodes them: nil slices, maps and pointers as null.
type schemaFacts struct {
	Peers   []string          `json:"peers"`
	Members map[string]int    `json:"members"`
	Leader  *schemaUser       `json:"leader"`
	Tags    []string          `json:"tags,omitzero"`
	Since   time.Time         `json:"since"`
	Address netip.Addr        `json:"address"`
	Cert    []byte            `json:"cert"`
	Nested  map[string][]bool `json:"nested,omitempty"`
	// Values, when set, may point to a nil slice, which encodes as null.
	Values *[]string `json:"values,omitempty"`
	// Note, when set, points to a string, never null.
	Note *string `json:"note,omitempty"`
}

func TestSchemaOf(t *testing.T) {
	s, creds, err := schemaOf(reflect.TypeFor[schemaArgs](), "/args")
	if err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/schema.golden.json", golden.JSON(t, s))
	want := []string{"/args/primary/token", "/args/users/*/token"}
	if !reflect.DeepEqual(creds, want) {
		t.Errorf("credentials = %q, want %q", creds, want)
	}
}

func TestSchemaOfFacts(t *testing.T) {
	s, _, err := schemaOf(reflect.TypeFor[schemaFacts](), "/facts")
	if err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/schema.facts.golden.json", golden.JSON(t, s))
}

// TestSchemaOfEscapesPointers: a credential's JSON pointer escapes "~" and "/" in names.
func TestSchemaOfEscapesPointers(t *testing.T) {
	_, creds, err := schemaOf(reflect.TypeFor[struct {
		Auth string `json:"auth/token" chalkos:"credential"`
		Key  string `json:"a~key" chalkos:"credential"`
	}](), "/args")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/args/auth~1token", "/args/a~0key"}; !reflect.DeepEqual(creds, want) {
		t.Errorf("credentials = %q, want %q", creds, want)
	}
}

// schemaLoop refers to itself, which a schema cannot describe.
type schemaLoop struct {
	Next *schemaLoop `json:"next,omitempty"`
}

// schemaMapLoop is a map of itself.
type schemaMapLoop map[string]schemaMapLoop

type schemaEmbedded struct {
	schemaUser
	Node string `json:"node"`
}

// schemaJSON encodes itself as JSON, which its schema cannot follow.
type schemaJSON struct{}

func (schemaJSON) MarshalJSON() ([]byte, error) { return []byte("1"), nil }

// schemaBoth marshals as text and as JSON; encoding/json uses MarshalJSON.
type schemaBoth struct{}

func (schemaBoth) MarshalText() ([]byte, error) { return []byte("x"), nil }
func (schemaBoth) MarshalJSON() ([]byte, error) { return []byte("1"), nil }

// schemaPointerText marshals as text through its pointer alone, which encoding/json does not use
// for a value.
type schemaPointerText struct{}

func (*schemaPointerText) MarshalText() ([]byte, error) { return nil, nil }

func TestSchemaOfNone(t *testing.T) {
	s, creds, err := schemaOf(reflect.TypeFor[None](), "/facts")
	if err != nil || len(creds) != 0 {
		t.Fatalf("None: %v %q", err, creds)
	}
	if got := golden.JSON(t, s); got != "{\n  \"additionalProperties\": false,\n  \"type\": \"object\"\n}\n" {
		t.Errorf("None's schema = %s", got)
	}
}

// An any holds any JSON value, null among them: its schema is empty.
func TestSchemaOfAny(t *testing.T) {
	s, _, err := schemaOf(reflect.TypeFor[struct {
		Spec   any            `json:"spec"`
		Values map[string]any `json:"values,omitempty"`
	}](), "/args")
	if err != nil {
		t.Fatal(err)
	}
	props := s["properties"].(map[string]any)
	if spec := props["spec"].(map[string]any); len(spec) != 0 {
		t.Errorf("spec's schema = %v", spec)
	}
	if values := props["values"].(map[string]any); len(values["additionalProperties"].(map[string]any)) != 0 {
		t.Errorf("values' schema = %v", values)
	}
}

func TestSchemaOfRefuses(t *testing.T) {
	for name, typ := range map[string]reflect.Type{
		"an interface with methods": reflect.TypeFor[struct {
			E error `json:"e"`
		}](),
		"a channel": reflect.TypeFor[struct {
			C chan int `json:"c"`
		}](),
		"a map of int keys": reflect.TypeFor[struct {
			M map[int]string `json:"m"`
		}](),
		"a credential not string": reflect.TypeFor[struct {
			N int `json:"n" chalkos:"credential"`
		}](),
		"no struct":     reflect.TypeFor[string](),
		"a cycle":       reflect.TypeFor[schemaLoop](),
		"a map cycle":   reflect.TypeFor[struct{ M schemaMapLoop }](),
		"an embedding":  reflect.TypeFor[schemaEmbedded](),
		"text and JSON": reflect.TypeFor[struct{ B schemaBoth }](),
		"a marshaler":   reflect.TypeFor[struct{ J schemaJSON }](),
		"pointer text":  reflect.TypeFor[struct{ P schemaPointerText }](),
		"string option": reflect.TypeFor[struct {
			N int `json:"n,string"`
		}](),
	} {
		if _, _, err := schemaOf(typ, "/args"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
