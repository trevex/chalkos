package hook

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
)

// OrderKeyword names, in the schema of an object, its properties in the order of the struct's
// fields, which JSON Schema's properties, an object, do not keep.
const OrderKeyword = "x-chalkos-order"

// None is the arguments or facts of a hook that takes or gives none.
type None struct{}

var (
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
)

// schemaOf is the JSON Schema of t, a struct, as encoding/json encodes it, and the JSON pointers
// below at of its fields tagged chalkos:"credential", "*" standing for any element of a list or
// map. Fields without omitempty or omitzero are required; objects refuse other properties; nil
// slices, maps and pointers, which encode as null, may be null unless omitted, and an omitted
// pointer's value may be null when it may. A type the schema
// cannot follow is an error: an embedded field, a recursive type, a json.Marshaler, the string
// option.
func schemaOf(t reflect.Type, at string) (map[string]any, []string, error) {
	if t.Kind() != reflect.Struct {
		return nil, nil, fmt.Errorf("%s is no struct", t)
	}
	var creds []string
	s, err := typeSchema(t, at, &creds, map[reflect.Type]bool{})
	slices.Sort(creds)
	return s, creds, err
}

// typeSchema is the schema of t at at; path holds the types that contain it.
func typeSchema(t reflect.Type, at string, creds *[]string, path map[reflect.Type]bool) (map[string]any, error) {
	if path[t] {
		return nil, fmt.Errorf("%s: %s contains itself, which a schema cannot describe", at, t)
	}
	path[t] = true
	defer delete(path, t)
	if t.Kind() == reflect.Pointer {
		s, err := typeSchema(t.Elem(), at, creds, path)
		if err != nil {
			return nil, err
		}
		return nullable(s), nil
	}
	// encoding/json prefers MarshalJSON to MarshalText; time.Time has both and is a string.
	switch {
	case t == reflect.TypeFor[time.Time]():
		return map[string]any{"type": "string"}, nil
	case t.Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(jsonMarshaler):
		return nil, fmt.Errorf("%s: %s encodes itself as JSON, which a schema cannot follow", at, t)
	case t.Implements(textMarshaler):
		return map[string]any{"type": "string"}, nil
	case reflect.PointerTo(t).Implements(textMarshaler):
		return nil, fmt.Errorf("%s: %s marshals as text through its pointer alone, which encoding/json does not use for a value", at, t)
	}
	switch t.Kind() {
	case reflect.Interface:
		// An empty interface, as any, holds any JSON value; a schema says nothing of it.
		if t.NumMethod() == 0 {
			return map[string]any{}, nil
		}
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}, nil
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}, nil
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": []string{"string", "null"}, "contentEncoding": "base64"}, nil
		}
		items, err := typeSchema(t.Elem(), at+"/*", creds, path)
		if err != nil {
			return nil, err
		}
		s := map[string]any{"type": "array", "items": items}
		if t.Kind() == reflect.Slice {
			s = nullable(s)
		}
		return s, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("%s: a map's keys must be strings, not %s", at, t.Key())
		}
		values, err := typeSchema(t.Elem(), at+"/*", creds, path)
		if err != nil {
			return nil, err
		}
		return nullable(map[string]any{"type": "object", "additionalProperties": values}), nil
	case reflect.Struct:
		props := map[string]any{}
		var order, required []string
		for f := range t.Fields() {
			if f.Anonymous {
				return nil, fmt.Errorf("%s: %s embeds %s; give the field a name", at, t, f.Type)
			}
			name, omit, asString, skip := jsonName(f)
			if skip {
				continue
			}
			where := at + "/" + pointerEscaper.Replace(name)
			if asString {
				return nil, fmt.Errorf("%s: the json tag's string option is not supported", where)
			}
			if f.Tag.Get("chalkos") == "credential" {
				if f.Type.Kind() != reflect.String {
					return nil, fmt.Errorf("%s: a credential must be a string, not %s", where, f.Type)
				}
				*creds = append(*creds, where)
			}
			ft := f.Type
			if omit && ft.Kind() == reflect.Pointer {
				// encoding/json leaves a nil pointer out; what it points to may still be null.
				ft = ft.Elem()
			}
			s, err := typeSchema(ft, where, creds, path)
			if err != nil {
				return nil, err
			}
			if omit && ft == f.Type {
				// An omitted field is never null: encoding/json leaves a nil one out.
				s = notNull(s)
			}
			props[name] = s
			order = append(order, name)
			if !omit && f.Type.Kind() != reflect.Pointer {
				required = append(required, name)
			}
		}
		s := map[string]any{"type": "object", "additionalProperties": false}
		if len(props) > 0 {
			s["properties"] = props
		}
		if len(order) > 1 {
			// The properties in the order of the struct's fields, which a table of the facts
			// keeps for its columns.
			s[OrderKeyword] = order
		}
		if len(required) > 0 {
			slices.Sort(required)
			s["required"] = required
		}
		return s, nil
	}
	return nil, fmt.Errorf("%s: %s has no JSON Schema a hook may use", at, t)
}

// pointerEscaper escapes a name as a JSON pointer's token (RFC 6901).
var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

// nullable is s, which may also be null.
func nullable(s map[string]any) map[string]any {
	if t, ok := s["type"].(string); ok {
		s["type"] = []string{t, "null"}
	}
	return s
}

// notNull is s, which may not be null.
func notNull(s map[string]any) map[string]any {
	if t, ok := s["type"].([]string); ok {
		s["type"] = t[0]
	}
	return s
}

// jsonName is the field's name as encoding/json encodes it, whether omitempty or omitzero leave
// it out when empty, whether the string option is set, and whether encoding/json leaves it out.
func jsonName(f reflect.StructField) (name string, omit, asString, skip bool) {
	if !f.IsExported() {
		return "", false, false, true
	}
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false, false, true
	}
	name, opts, _ := strings.Cut(tag, ",")
	if name == "" {
		name = f.Name
	}
	o := strings.Split(opts, ",")
	return name, slices.Contains(o, "omitempty") || slices.Contains(o, "omitzero"), slices.Contains(o, "string"), false
}

// SameSchema reports whether a and b are the same schema but for OrderKeyword, which only orders
// a table's columns: a hook in another language may declare a fixed schema without it.
func SameSchema(a, b *structpb.Struct) bool {
	if a == nil || b == nil {
		return a == b
	}
	return reflect.DeepEqual(withoutOrder(a.AsMap()), withoutOrder(b.AsMap()))
}

// withoutOrder is v without OrderKeyword in any object.
func withoutOrder(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			if k != OrderKeyword {
				out[k] = withoutOrder(e)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = withoutOrder(e)
		}
		return out
	}
	return v
}
