package runner

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"
)

// Redacted is what a credential's value becomes.
const Redacted = "<redacted credential>"

// Mask replaces credential values in text.
type Mask struct{ r *strings.Replacer }

// NewMask masks each non-empty value, the longest first, so a value that holds another is masked
// whole. Each line of a value that holds a newline is masked on its own too, for a log that holds
// only part of the value.
func NewMask(values []string) Mask {
	values = slices.Clone(values)
	for _, v := range values {
		if strings.Contains(v, "\n") {
			values = append(values, strings.Split(v, "\n")...)
		}
	}
	values = slices.DeleteFunc(values, func(v string) bool { return v == "" })
	if len(values) == 0 {
		return Mask{}
	}
	slices.SortFunc(values, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	pairs := make([]string, 0, 2*len(values))
	for _, v := range values {
		pairs = append(pairs, v, Redacted)
	}
	return Mask{strings.NewReplacer(pairs...)}
}

// String is s with every credential value replaced by Redacted.
func (m Mask) String(s string) string {
	if m.r == nil {
		return s
	}
	return m.r.Replace(s)
}

// Struct is a copy of s with every string inside masked; nil for nil.
func (m Mask) Struct(s *structpb.Struct) *structpb.Struct {
	if s == nil {
		return nil
	}
	return mapValue(s, func(v *structpb.Value, _ []string) *structpb.Value {
		if str, ok := v.Kind.(*structpb.Value_StringValue); ok {
			return structpb.NewStringValue(m.String(str.StringValue))
		}
		return v
	})
}

// CredentialValues are the non-empty strings of args and facts at the credential pointers of a
// hook's schema, such as /args/token or /facts/users/*/token.
func CredentialValues(credentials []string, args, facts *structpb.Struct) []string {
	var values []string
	for _, p := range credentials {
		root, tokens := pointer(p)
		s := map[string]*structpb.Struct{"args": args, "facts": facts}[root]
		if s == nil {
			continue
		}
		mapValue(s, func(v *structpb.Value, path []string) *structpb.Value {
			if str := v.GetStringValue(); str != "" && matches(tokens, path) {
				values = append(values, str)
			}
			return v
		})
	}
	return values
}

// MaskCredentials is a copy of facts whose strings at the /facts credential pointers are Redacted;
// nil for nil.
func MaskCredentials(credentials []string, facts *structpb.Struct) *structpb.Struct {
	if facts == nil {
		return nil
	}
	var patterns [][]string
	for _, p := range credentials {
		if root, tokens := pointer(p); root == "facts" {
			patterns = append(patterns, tokens)
		}
	}
	return mapValue(facts, func(v *structpb.Value, path []string) *structpb.Value {
		if _, ok := v.Kind.(*structpb.Value_StringValue); ok && slices.ContainsFunc(patterns, func(t []string) bool { return matches(t, path) }) {
			return structpb.NewStringValue(Redacted)
		}
		return v
	})
}

// pointer splits a JSON pointer into its first token, args or facts, and the rest, unescaped.
func pointer(p string) (root string, tokens []string) {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, t := range parts {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return parts[0], parts[1:]
}

// matches tells whether path is the pointer's tokens, "*" standing for any key or index.
func matches(tokens, path []string) bool {
	return slices.EqualFunc(tokens, path, func(t, p string) bool { return t == "*" || t == p })
}

// mapValue is a copy of s with fn applied to every value that is no list or object, given its
// path of keys and indexes below s.
func mapValue(s *structpb.Struct, fn func(v *structpb.Value, path []string) *structpb.Value) *structpb.Struct {
	return mapStruct(s, nil, fn)
}

func mapStruct(s *structpb.Struct, path []string, fn func(*structpb.Value, []string) *structpb.Value) *structpb.Struct {
	out := &structpb.Struct{Fields: make(map[string]*structpb.Value, len(s.GetFields()))}
	for k, v := range s.GetFields() {
		out.Fields[k] = mapAny(v, append(slices.Clip(path), k), fn)
	}
	return out
}

func mapAny(v *structpb.Value, path []string, fn func(*structpb.Value, []string) *structpb.Value) *structpb.Value {
	switch k := v.GetKind().(type) {
	case *structpb.Value_StructValue:
		return structpb.NewStructValue(mapStruct(k.StructValue, path, fn))
	case *structpb.Value_ListValue:
		list := &structpb.ListValue{Values: make([]*structpb.Value, len(k.ListValue.GetValues()))}
		for i, e := range k.ListValue.GetValues() {
			list.Values[i] = mapAny(e, append(slices.Clip(path), strconv.Itoa(i)), fn)
		}
		return structpb.NewListValue(list)
	}
	return fn(v, path)
}
