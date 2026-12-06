// Package render holds helpers for an output's renderer written in Go, such as a flavor's: it
// reads the documents of the renderer's input, writes their values into systemd unit files, and
// tells a refusal, which names a document's field, from a guard's internal error. A guard checks
// what the schemas, rules and validators refuse before chalkd renders, so that an output does not
// panic, carry syntax a value adds, or fail to load; an internal error means a bug in chalkd or
// its input, not in the config. The package takes the standard library alone, besides refusals,
// so a renderer that links it stays small.
package render

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// checked ends every internal error's message.
const checked = "; chalkd checks the config against the schemas, the rules and the validators before it renders"

// internalError is a guard's error.
type internalError struct{ text string }

func (e *internalError) Error() string { return "internal error: " + e.text }

// InternalErrorf is the internal error of the message format gives, which may wrap with %w.
func InternalErrorf(format string, args ...any) error {
	return &internalError{fmt.Errorf(format, args...).Error() + checked}
}

// IsInternal reports whether err holds an error that is no refusal, such as a guard's, which ends
// a check that goes on past its refusals.
func IsInternal(err error) bool {
	_, others := refusals.Split(err)
	return len(others) > 0
}

// Within prefixes err with what. A refusal already names its document and stays as it is; an
// internal error keeps "internal error:" in front.
func Within(what string, err error) error {
	if _, ok := errors.AsType[*refusals.Error](err); ok {
		return err
	}
	if e, ok := err.(*internalError); ok {
		return &internalError{what + ": " + e.text}
	}
	return fmt.Errorf("%s: %w", what, err)
}

// MustGet is the value byName holds for the document of the kind that a reference names. chalkd
// checks every reference a kind's schema marks before it renders an output, so a name byName
// lacks is a bug of chalkd or of the input, not an error of the config.
func MustGet[V any](byName map[string]V, kind, name string) (V, error) {
	v, ok := byName[name]
	if !ok {
		return v, &internalError{fmt.Sprintf("the input holds no %s %q, which a reference names; chalkd checks references before it renders", kind, name)}
	}
	return v, nil
}

// Named is the spec of a document, with the document's name.
type Named[T any] struct {
	Name string
	Spec T
}

// ByName are the specs of docs by their documents' names.
func ByName[T any](docs []Named[T]) map[string]T {
	m := make(map[string]T, len(docs))
	for _, d := range docs {
		m[d.Name] = d.Spec
	}
	return m
}

// DocumentName is the name of doc, a document of kind, which names a file of its own. Every
// kind's schema holds metadata.name to a pattern without / or a leading dot, so a name that would
// leave the output's directory is an internal error.
func DocumentName(kind string, doc map[string]any) (string, error) {
	meta, _ := doc["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	if name == "" || strings.ContainsAny(name, "/\x00") || name == "." || name == ".." {
		return "", InternalErrorf("a %s document has no name to name its file by", kind)
	}
	return name, nil
}

// OneOrMany are the values of a field that holds one value or a list of them, as a section or a
// key of a networkd document does.
func OneOrMany(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}
	return []any{v}
}

// ItemPath is the path of the i-th value OneOrMany reads from v, the field at base: base itself
// for a single value, base[i] for an item of a list.
func ItemPath(base string, v any, i int) string {
	if _, ok := v.([]any); ok {
		return fmt.Sprintf("%s[%d]", base, i)
	}
	return base
}

// UnitValue is v, a value of an input decoded with json.Number, as a systemd unit file writes it.
// A schema that the value passes takes a string without line breaks, an integer or a boolean
// alone; a line break would end the key and let the rest set keys or sections of its own, so it
// stays a guard.
func UnitValue(v any) (string, error) {
	switch v := v.(type) {
	case string:
		if strings.ContainsAny(v, "\n\r") {
			return "", InternalErrorf("a value cannot span lines")
		}
		return v, nil
	case bool:
		// As NixOS's systemd-lib toOption renders a bool.
		return strconv.FormatBool(v), nil
	case json.Number:
		return v.String(), nil
	default:
		return "", InternalErrorf("%v is not a string, number or boolean", v)
	}
}
