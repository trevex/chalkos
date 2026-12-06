// Package networkd renders the built-in output networkd: each Link, NetDev and Network document
// of a node's config as a systemd-networkd unit, named as the document with its kind's suffix.
// chalkos-render networkd runs it. A flavor's renderer that writes networkd units of its own, such
// as a VRF's .netdev or a key a Network gets from the flavor's documents, renders the documents
// with Render, adds its units with Units.Add and Units.Append, and writes them all with
// Units.Write, as one output of the flavor's that replaces the image's networkd output.
package networkd

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/networkdschema"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
)

// Kinds are the networkd kinds Render reads, each with its units' file suffix, in the order they
// are rendered.
var Kinds = []struct{ Kind, Suffix string }{{"Link", ".link"}, {"NetDev", ".netdev"}, {"Network", ".network"}}

// Units are unit files by file name, such as 10-lan.network, as Render gives them.
type Units map[string]string

// Key is a key of a section and its value.
type Key struct{ Name, Value string }

// Section is a section of a unit file, its keys in the order they are written; a key may repeat.
type Section struct {
	Name string
	Keys []Key
}

// Render renders each Link, NetDev and Network document of byKind, an output's input's documents
// by kind decoded with exact numbers (jsonfile.DecodeExact), as a unit. Section and key names come
// from the x-chalkos-networkd-section and x-chalkos-networkd-key annotations of the kinds' schemas
// in the directory schemas, the image's. [Match] comes first and the other sections follow by
// name; keys are in name order, and a repeated section or key keeps its list's order.
func Render(schemas string, byKind map[string]any) (Units, error) {
	units := Units{}
	for _, k := range Kinds {
		docs, _ := byKind[k.Kind].([]any)
		if len(docs) == 0 {
			continue
		}
		names, err := readNames(schemas, k.Kind)
		if err != nil {
			return nil, err
		}
		for _, d := range docs {
			doc, _ := d.(map[string]any)
			name, err := render.DocumentName(k.Kind, doc)
			if err != nil {
				return nil, err
			}
			sections, err := documentSections(k.Kind+" "+name, doc, names)
			if err != nil {
				return nil, err
			}
			units[name+k.Suffix] = format(sections)
		}
	}
	return units, nil
}

// Add adds the unit called name with its sections, and refuses a name Units holds already, such
// as one of the documents' units.
func (u Units) Add(name string, sections ...Section) error {
	if _, ok := u[name]; ok {
		return fmt.Errorf("the unit %s exists already; Append adds sections to it", name)
	}
	return u.Append(name, sections...)
}

// Append adds sections at the end of the unit called name, which it creates when Units lacks it.
// networkd reads the keys of a repeated single section, such as [Network], as one section's, and
// each [Route] or [Address] as one more route or address.
func (u Units) Append(name string, sections ...Section) error {
	for _, s := range sections {
		if err := s.check(); err != nil {
			return render.Within(name, err)
		}
	}
	u[name] += format(sections)
	return nil
}

// Write writes the units to the directory out, the output's $OUT.
func (u Units) Write(out string) error {
	for _, name := range slices.Sorted(maps.Keys(u)) {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("%q is no file name below $OUT", name)
		}
		path := filepath.Join(out, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(u[name]), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// check refuses a section name, key or value that would end its line or section, as a guard.
func (s Section) check() error {
	if s.Name == "" || strings.ContainsAny(s.Name, "[]\n\r") {
		return render.InternalErrorf("%q is no section name", s.Name)
	}
	for _, k := range s.Keys {
		if k.Name == "" || strings.ContainsAny(k.Name, "=\n\r") {
			return render.InternalErrorf("[%s]: %q is no key", s.Name, k.Name)
		}
		if _, err := render.UnitValue(k.Value); err != nil {
			return render.Within(fmt.Sprintf("[%s] %s", s.Name, k.Name), err)
		}
	}
	return nil
}

// format writes sections as a unit file does, each followed by an empty line.
func format(sections []Section) string {
	var b strings.Builder
	for _, s := range sections {
		fmt.Fprintf(&b, "[%s]\n", s.Name)
		for _, k := range s.Keys {
			fmt.Fprintf(&b, "%s=%s\n", k.Name, k.Value)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// readNames reads the systemd names of the sections and keys of the networkd kind's schema in the
// directory dir, by their fields.
func readNames(dir, kind string) (map[string]networkdschema.Section, error) {
	path := filepath.Join(dir, "networkd.chalkos.dev_v1alpha1_"+kind+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the image's networkd schema: %w", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("the image's networkd schema %s: %w", path, err)
	}
	return networkdschema.Names(raw), nil
}

// documentSections are the sections of doc, the document what names, in a unit's order.
func documentSections(what string, doc map[string]any, names map[string]networkdschema.Section) ([]Section, error) {
	spec, _ := doc["spec"].(map[string]any)
	type section struct {
		name string
		keys map[string]string
		body map[string]any
	}
	var raw []section
	for yamlName, v := range spec {
		name := names[yamlName].Name
		// The schema refuses a spec property that lacks this annotation; a document that bypassed
		// it must not render as an empty systemd section name.
		if name == "" {
			return nil, render.InternalErrorf("%s: spec.%s has no x-chalkos-networkd-section annotation", what, yamlName)
		}
		for _, body := range render.OneOrMany(v) {
			m, _ := body.(map[string]any)
			raw = append(raw, section{name: name, keys: names[yamlName].Keys, body: m})
		}
	}
	slices.SortStableFunc(raw, func(x, y section) int {
		a, b := x.name, y.name
		if (a == "Match") != (b == "Match") {
			if a == "Match" {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	sections := make([]Section, 0, len(raw))
	for _, sec := range raw {
		keys := make([]Key, 0, len(sec.body))
		for yamlKey, v := range sec.body {
			key := sec.keys[yamlKey]
			// As for the section name: a key with no annotation fails rather than render as an
			// empty systemd key.
			if key == "" {
				return nil, render.InternalErrorf("%s: %s.%s has no x-chalkos-networkd-key annotation", what, sec.name, yamlKey)
			}
			for _, v := range render.OneOrMany(v) {
				value, err := render.UnitValue(v)
				if err != nil {
					return nil, render.Within(fmt.Sprintf("%s: %s.%s", what, sec.name, key), err)
				}
				keys = append(keys, Key{key, value})
			}
		}
		slices.SortStableFunc(keys, func(a, b Key) int { return strings.Compare(a.Name, b.Name) })
		sections = append(sections, Section{sec.name, keys})
	}
	return sections, nil
}
