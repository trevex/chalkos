package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// internalError is a guard's error. The schemas, rules and validators refuse its cause before
// chalkd renders; the guard stays because an output would otherwise panic, carry syntax a value
// adds, or fail to load. It means a bug in chalkd or its input, not in the config.
type internalError struct{ text string }

func (e *internalError) Error() string { return "internal error: " + e.text }

// internalErrorf is the internal error of the message format gives, which may wrap with %w.
func internalErrorf(format string, args ...any) error {
	return &internalError{fmt.Errorf(format, args...).Error() + "; chalkd checks the config against the schemas, the rules and the validators before it renders"}
}

// within prefixes err with what. A refusal already names its document and stays as it is; an
// internal error keeps "internal error:" in front.
func within(what string, err error) error {
	if _, ok := errors.AsType[*refusals.Error](err); ok {
		return err
	}
	if e, ok := err.(*internalError); ok {
		return &internalError{what + ": " + e.text}
	}
	return fmt.Errorf("%s: %w", what, err)
}

// documentName is the name of doc, a document of kind, which names a file of its own. Every
// kind's schema holds metadata.name to a pattern without / or a leading dot, so a name that would
// leave the output's directory is an internal error.
func documentName(kind string, doc map[string]any) (string, error) {
	meta, _ := doc["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	if name == "" || strings.ContainsAny(name, "/\x00") || name == "." || name == ".." {
		return "", internalErrorf("a %s document has no name to name its file by", kind)
	}
	return name, nil
}

// oneOrMany are the values of a networkd document's section or key, which holds one value or a
// list of them.
func oneOrMany(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}
	return []any{v}
}

// unitValue is v as a unit file writes it. The networkd schemas take a string without line
// breaks, an integer or a boolean alone; a line break would end the key and let the rest set keys
// or sections of its own, so it stays a guard.
func unitValue(v any) (string, error) {
	switch v := v.(type) {
	case string:
		if strings.ContainsAny(v, "\n\r") {
			return "", internalErrorf("a value cannot span lines")
		}
		return v, nil
	case bool:
		// As NixOS's systemd-lib toOption renders a bool.
		return strconv.FormatBool(v), nil
	case json.Number:
		return v.String(), nil
	default:
		return "", internalErrorf("%v is not a string, number or boolean", v)
	}
}
