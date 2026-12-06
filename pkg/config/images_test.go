package config

import (
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/schema/schematest"
)

// workloadSchema is a kind of an extension whose spec names an image and a versioned image.
const workloadSchema = `{
	"$schema": "https://json-schema.org/draft/2020-12/schema",
	"title": "Workload", "type": "object",
	"properties": {
		"apiVersion": {"const": "demo.example.org/v1alpha1"}, "kind": {"const": "Workload"},
		"metadata": {"type": "object", "properties": {"name": {"type": "string"}}, "required": ["name"]},
		"spec": {"type": "object", "properties": {
			"images": {"type": "object", "properties": {
				"app": {"type": "string", "format": "image-reference"},
				"agent": {"type": "string", "format": "versioned-image-reference"}
			}}
		}}
	},
	"x-chalkos-kind": {"group": "demo.example.org", "version": "v1alpha1", "kind": "Workload", "multiple": true}
}`

// Every image reference with a tag and no digest draws a line naming its document and field; a
// pinned one draws none.
func TestUnpinnedImages(t *testing.T) {
	const digest = "@sha256:e190f914a6cc21cab9268485d1ae7282fdeab1315ac64b668aa42d732fd1061d"
	files := schematest.Files(t, schematest.Builtin)
	files["demo.example.org_v1alpha1_Workload.json"] = []byte(workloadSchema)
	schemas, err := schema.LoadFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	workload := func(app, agent string) []string {
		t.Helper()
		s, err := NewSet(mustParse(t, minimal+"---\napiVersion: demo.example.org/v1alpha1\nkind: Workload\nmetadata: {name: default}\nspec: {images: {app: "+app+", agent: "+agent+"}}\n"), schemas)
		if err != nil {
			t.Fatal(err)
		}
		return s.Documents().UnpinnedImages(schemas)
	}
	got := workload("registry.example/app:v1.2.3"+digest, "registry.example/agent:v1.0.0")
	want := `Workload "default": images.agent: registry.example/agent:v1.0.0 names a tag but no digest, so nodes pull whatever the tag points to when they pull; pin it as registry.example/agent:v1.0.0@sha256:<digest>`
	if len(got) != 1 || got[0] != want {
		t.Errorf("UnpinnedImages() = %q, want [%q]", got, want)
	}
	if all := workload("registry.example/app:v1.2.3", "registry.example/agent:v1.0.0"); len(all) != 2 {
		t.Errorf("UnpinnedImages() = %q, want a line for each of the Workload's images", all)
	}
	if none := workload("registry.example/app:v1.2.3"+digest, "registry.example/agent:v1.0.0"+digest); len(none) != 0 {
		t.Errorf("UnpinnedImages() = %q, want none for pinned images", none)
	}
}
