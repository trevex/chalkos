package chalkcfg

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"text/template"

	"k8s.io/client-go/util/jsonpath"

	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// output is a parsed --output: the format, and the expression or template of jsonpath and
// go-template.
type output struct {
	format string
	// expr is the jsonpath expression, in braces. write parses it again for each document, because
	// a parsed JSONPath keeps the state of its ranges from one Execute to the next.
	expr     string
	template *template.Template
}

func parseOutput(s string) (output, error) {
	switch {
	case s == "", s == "json", s == "yaml":
		return output{format: s}, nil
	case strings.HasPrefix(s, "jsonpath="):
		expr := strings.TrimPrefix(s, "jsonpath=")
		// As in kubectl, an expression without braces is a single path.
		if !strings.Contains(expr, "{") {
			expr = "{" + expr + "}"
		}
		if _, err := parseJSONPath(expr); err != nil {
			return output{}, err
		}
		return output{format: "jsonpath", expr: expr}, nil
	case strings.HasPrefix(s, "go-template="):
		t, err := template.New("output").Option("missingkey=error").Funcs(template.FuncMap{"index": index}).Parse(strings.TrimPrefix(s, "go-template="))
		if err != nil {
			return output{}, fmt.Errorf("the template: %w", err)
		}
		return output{format: "go-template", template: t}, nil
	}
	return output{}, cli.Usagef("unknown output format %q: use json, yaml, jsonpath=<expression> or go-template=<template>", s)
}

func parseJSONPath(expr string) (*jsonpath.JSONPath, error) {
	jp := jsonpath.New("output")
	if err := jp.Parse(expr); err != nil {
		return nil, fmt.Errorf("the jsonpath expression %s: %w", expr, err)
	}
	return jp, nil
}

// write writes docs to w: the document itself as JSON or YAML when one was asked for by name, a
// list of them otherwise; names alone without a format; and each document's jsonpath or template
// result on a line of its own.
func (o output) write(w io.Writer, docs []config.Document, named bool) error {
	switch o.format {
	case "":
		for _, d := range docs {
			if _, err := fmt.Fprintln(w, d.Name); err != nil {
				return err
			}
		}
		return nil
	case "json", "yaml":
		var v any
		if named {
			v = docs[0].Object
		} else {
			items := make([]any, len(docs))
			for i, d := range docs {
				items[i] = d.Object
			}
			// As kubectl lists objects, so jq '.items[]' reads both. It has no apiVersion: v1 is
			// Kubernetes's core group.
			v = map[string]any{"kind": "List", "items": items}
		}
		if o.format == "json" {
			data, err := json.MarshalIndent(v, "", "  ")
			if err != nil {
				return err
			}
			_, err = w.Write(append(data, '\n'))
			return err
		}
		return config.DumpYAML(w, v)
	}
	for _, d := range docs {
		// Filters and templates compare numbers, which a json.Number, a string type, is not.
		obj := numbers(d.Object)
		var err error
		if o.format == "jsonpath" {
			var jp *jsonpath.JSONPath
			if jp, err = parseJSONPath(o.expr); err == nil {
				err = jp.Execute(w, obj)
			}
		} else {
			err = o.template.Execute(w, obj)
		}
		if err != nil {
			return fmt.Errorf("%s %s: %w", d.Kind, d.Name, err)
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	return nil
}

// numbers returns v with each json.Number as an int64 where it is one and a float64 otherwise,
// as kubectl decodes objects for jsonpath and templates.
func numbers(v any) any {
	return schema.MapJSON(v, func(v any) any {
		if n, ok := v.(json.Number); ok {
			if i, err := n.Int64(); err == nil {
				return i
			}
			if f, err := n.Float64(); err == nil {
				return f
			}
		}
		return v
	})
}

// index is the template function index, but a key a map lacks is an error, as missingkey=error
// makes it for fields, where the builtin index returns the map's zero value.
func index(item any, keys ...any) (any, error) {
	v := reflect.ValueOf(item)
	for _, key := range keys {
		for v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		k := reflect.ValueOf(key)
		switch v.Kind() {
		case reflect.Map:
			if !k.IsValid() || !k.Type().AssignableTo(v.Type().Key()) {
				return nil, fmt.Errorf("cannot index a map with %v", key)
			}
			e := v.MapIndex(k)
			if !e.IsValid() {
				return nil, fmt.Errorf("map has no entry for key %q", fmt.Sprint(key))
			}
			v = e
		case reflect.Slice, reflect.Array, reflect.String:
			var inRange bool
			switch {
			case k.CanInt():
				inRange = k.Int() >= 0 && k.Int() < int64(v.Len())
			case k.CanUint():
				inRange = k.Uint() < uint64(v.Len())
			default:
				return nil, fmt.Errorf("cannot index a list with %v", key)
			}
			if !inRange {
				return nil, fmt.Errorf("index out of range: %v", key)
			}
			v = v.Index(int(k.Convert(reflect.TypeFor[int]()).Int()))
		default:
			return nil, fmt.Errorf("cannot index %v", item)
		}
	}
	if !v.IsValid() {
		return nil, nil
	}
	return v.Interface(), nil
}
