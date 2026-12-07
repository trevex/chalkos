package v1alpha1_test

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// doc is a nodeTemplate document from its JSON.
func doc(t *testing.T, s string) v1alpha1.TemplateDocument {
	t.Helper()
	var d v1alpha1.TemplateDocument
	if err := json.Unmarshal([]byte(s), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// equalJSON fails unless got and want encode the same value.
func equalJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("encoded %s, want %s", got, want)
	}
}

func TestTemplateDocumentKeepsItsFields(t *testing.T) {
	in := `{"apiVersion":"chalkos.dev/v1alpha1","kind":"Node","metadata":{"name":"n","x":1},"spec":{"a":[1,"b"]}}`
	d := doc(t, in)
	if d.APIVersion != "chalkos.dev/v1alpha1" || d.Kind != "Node" || string(d.Metadata.Raw) != `{"name":"n","x":1}` {
		t.Errorf("decoded %+v", d)
	}
	if got := slices.Sorted(maps.Keys(d.Fields)); !slices.Equal(got, []string{"spec"}) {
		t.Errorf("Fields hold %v, want [spec]", got)
	}
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, out, in)
}

// TestTemplateDocumentWithoutMetadata encodes no metadata for a document that has none, so that
// the API server's validation names it as missing.
func TestTemplateDocumentWithoutMetadata(t *testing.T) {
	in := `{"apiVersion":"chalkos.dev/v1alpha1","kind":"Node"}`
	d := doc(t, in)
	if d.Metadata.Raw != nil || d.Fields != nil {
		t.Errorf("decoded %+v", d)
	}
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, out, in)
}

// TestTemplateDocumentRefusesAKindNotAString keeps encoding/json's error.
func TestTemplateDocumentRefusesAKindNotAString(t *testing.T) {
	var d v1alpha1.TemplateDocument
	if err := json.Unmarshal([]byte(`{"apiVersion":"v","kind":1}`), &d); err == nil {
		t.Fatalf("decoded %+v", d)
	}
}

// TestDeepCopyCopiesTemplateFields leaves the original's fields alone when the copy changes.
func TestDeepCopyCopiesTemplateFields(t *testing.T) {
	p := &v1alpha1.MachinePool{Spec: v1alpha1.MachinePoolSpec{NodeTemplate: []v1alpha1.TemplateDocument{
		doc(t, `{"apiVersion":"v","kind":"Node","metadata":{"name":"n"},"spec":{"a":1}}`),
	}}}
	c := p.DeepCopy()
	c.Spec.NodeTemplate[0].Fields["spec"].Raw[1] = 'X'
	if got := string(p.Spec.NodeTemplate[0].Fields["spec"].Raw); got != `{"a":1}` {
		t.Errorf("the original's spec became %s", got)
	}
}
