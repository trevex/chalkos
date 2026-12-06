package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// ID names a document: no two documents of a set share one.
type ID struct {
	APIVersion, Kind, Name string
}

// String is the ID as references are reported: Kind/name.
func (id ID) String() string { return id.Kind + "/" + id.Name }

// ID is the document's ID.
func (d Document) ID() ID { return ID{APIVersion: d.APIVersion, Kind: d.Kind, Name: d.Name} }

// Ref is a reference of a document to another: a field its kind's schema marks with
// x-chalkos-ref, as the converter marks a chalkosLib.types.ref, secretRef or endpointRef field.
type Ref struct {
	// Path is the field's path below the document, such as spec.rules[2].to.vrf.
	Path string
	// Target is the document the field names.
	Target ID
	// Key is the key of the Secret a key reference names; empty for a reference to a document.
	Key string
	// Port is the port of the Endpoint an endpointRef names; empty when it names none.
	Port string
}

// Secret is the key reference r is, and whether it is one.
func (r Ref) Secret() (SecretRef, bool) {
	return SecretRef{Name: r.Target.Name, Key: r.Key}, r.Key != ""
}

// Refs returns the references of d that its kind's schema marks, in field-name and list-index
// order; none without a schema for the kind. A field holding a name its reference reserves, such
// as the VRF default, references nothing.
func Refs(d Document, schemas *schema.Schemas) []Ref {
	var refs []Ref
	walk(d, schemas, func(n schema.Node) bool {
		m := n.Annotations().Ref
		if m == nil {
			return true
		}
		target := ID{APIVersion: m.APIVersion, Kind: m.Kind}
		if m.Key {
			// A key reference is {secretRef: {name, key}}.
			obj, _ := n.Value.(map[string]any)
			ref, _ := obj["secretRef"].(map[string]any)
			name, okName := ref["name"].(string)
			key, okKey := ref["key"].(string)
			if okName && okKey {
				target.Name = name
				refs = append(refs, Ref{Path: n.Path, Target: target, Key: key})
			}
			return false
		}
		if m.Port {
			// An endpointRef is {name, port}, port optional.
			obj, _ := n.Value.(map[string]any)
			if name, ok := obj["name"].(string); ok {
				target.Name = name
				port, _ := obj["port"].(string)
				refs = append(refs, Ref{Path: n.Path, Target: target, Port: port})
			}
			return false
		}
		if name, ok := n.Value.(string); ok && !slices.Contains(m.Reserved, name) {
			target.Name = name
			refs = append(refs, Ref{Path: n.Path, Target: target})
		}
		return false
	})
	return refs
}

// checkRefs returns the references of each of docs by document ID, and refuses, all at once,
// those that do not resolve, an endpointRef's port among them, or whose key cannot become a
// credential file of its own, which the
// node writes for each unit that reads it. The lines follow the order of docs and of each
// document's references.
func checkRefs(docs Documents, s *schema.Schemas) (map[ID][]Ref, error) {
	have := map[ID]bool{}
	for _, d := range docs {
		have[d.ID()] = true
	}
	secrets := docs.Secrets()
	out := map[ID][]Ref{}
	files := map[string]SecretRef{}
	var lines []string
	for _, d := range docs {
		refs := Refs(d, s)
		if len(refs) > 0 {
			out[d.ID()] = refs
		}
		for _, r := range refs {
			at := d.ID().String() + ": " + r.Path + ": "
			if !have[r.Target] {
				lines = append(lines, fmt.Sprintf("%s%s %q does not exist", at, r.Target.Kind, r.Target.Name))
				continue
			}
			if r.Port != "" {
				if line := checkPort(docs, r); line != "" {
					lines = append(lines, at+line)
				}
				continue
			}
			ref, ok := r.Secret()
			if !ok {
				continue
			}
			if _, ok := secrets.Lookup(ref); !ok {
				lines = append(lines, fmt.Sprintf("%sSecret %q has no key %q", at, ref.Name, ref.Key))
				continue
			}
			if err := CheckCredential(ref); err != nil {
				lines = append(lines, at+err.Error())
				continue
			}
			// Secret a.b with key c and Secret a with key b.c share the file a.b.c.
			name := CredentialFile(ref)
			if other, ok := files[name]; ok && other != ref {
				lines = append(lines, fmt.Sprintf("%skey %q of Secret %q and key %q of Secret %q would both be the credential file %s; rename one", at, ref.Key, ref.Name, other.Key, other.Name, name))
				continue
			}
			files[name] = ref
		}
	}
	if len(lines) > 0 {
		return nil, errors.New(strings.Join(lines, "\n"))
	}
	return out, nil
}

// checkPort returns why the Endpoint the reference r names lacks the port it names; "" when it has
// it.
func checkPort(docs Documents, r Ref) string {
	e, err := docs.Endpoint(r.Target.Name)
	if err != nil {
		return err.Error()
	}
	if _, ok := e.Port(r.Port); ok {
		return ""
	}
	names := make([]string, len(e.Ports))
	for i, p := range e.Ports {
		names[i] = p.Name
	}
	if len(names) == 0 {
		return fmt.Sprintf("Endpoint %q has no port %q; it has no ports", r.Target.Name, r.Port)
	}
	return fmt.Sprintf("Endpoint %q has no port %q; its ports are %s", r.Target.Name, r.Port, strings.Join(names, ", "))
}
