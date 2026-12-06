package engine

import (
	"fmt"
	"maps"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// mergePatch is dst with the RFC 7386 merge patch applied: a null deletes its field, an object
// merges into the object at its field, and any other value replaces it. dst is left as it is.
func mergePatch(dst, patch map[string]any) map[string]any {
	out := maps.Clone(dst)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range patch {
		switch v := v.(type) {
		case nil:
			delete(out, k)
		case map[string]any:
			sub, _ := out[k].(map[string]any)
			out[k] = mergePatch(sub, v)
		default:
			out[k] = v
		}
	}
	return out
}

// IntermediateDocuments are the documents a stage whose config is merge patches gives a node: the
// documents it runs, running, with each patch merged into the document of its kind and name. The
// running documents are redacted, so a document whose values they hide is the desired one, and is
// left out without one. A patch of a document the node does not run, or of one whose values it
// hides, is refused.
func IntermediateDocuments(running config.Redacted, desired []config.Document, patches []orchestration.StagePatch) ([]config.Document, error) {
	type key struct{ kind, name string }
	want := map[key]config.Document{}
	for _, d := range desired {
		want[key{d.Kind, d.Name}] = d
	}
	byKey := map[key]orchestration.StagePatch{}
	for _, p := range patches {
		byKey[key{p.Kind, p.Name}] = p
	}
	var out []config.Document
	found := map[key]bool{}
	for _, d := range running.Documents() {
		k := key{d.Kind, d.Name}
		p, patched := byKey[k]
		found[k] = patched
		if d.HidesSecrets() {
			if patched {
				return nil, fmt.Errorf("a patch of %s %s, whose values the node does not show", p.Kind, p.Name)
			}
			if w, ok := want[k]; ok {
				out = append(out, w)
			}
			continue
		}
		if patched {
			d = config.FromObject(mergePatch(d.Object, p.Patch))
		}
		out = append(out, d)
	}
	for _, p := range patches {
		if !found[key{p.Kind, p.Name}] {
			return nil, fmt.Errorf("a patch of %s %s, which the node does not run", p.Kind, p.Name)
		}
	}
	return out, nil
}
