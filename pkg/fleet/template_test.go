package fleet

import (
	"encoding/json"
	"strings"
	"testing"
)

// machine is the machine object a nodeTemplate reads, of a machine of the pool workers.
func machine(name string, facts map[string]any) map[string]any {
	return map[string]any{
		"metadata": map[string]any{"name": name},
		"spec":     map[string]any{"poolRef": map[string]any{"name": "workers"}, "address": "10.0.0.21", "facts": facts, "locked": false},
	}
}

func TestTemplateRendersWholeAndInlineExpressions(t *testing.T) {
	tpl, err := compileTemplate("MachinePool workers", []any{
		map[string]any{
			"apiVersion": "storage.chalkos.dev/v1alpha1",
			"kind":       "SystemDisk",
			"metadata":   map[string]any{"name": "system"},
			"spec": map[string]any{
				"disk":   map[string]any{"path": "${machine.spec.facts.rootDisk}"},
				"label":  "${machine.metadata.name}-root",
				"size":   "${machine.spec.facts.sizeGiB}",
				"text":   "${machine.spec.facts.sizeGiB} GiB, locked ${machine.spec.locked}",
				"tags":   "${[machine.metadata.name, 'disk']}",
				"plain":  "no expression",
				"number": json.Number("7"),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	docs, err := tpl.render(machine("w1", map[string]any{"rootDisk": "/dev/vda", "sizeGiB": 20.0}))
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].Kind != "SystemDisk" || docs[0].Name != "system" {
		t.Fatalf("docs = %v, want one SystemDisk system", docs)
	}
	spec := docs[0].Object["spec"].(map[string]any)
	for field, want := range map[string]any{
		"label":  "w1-root",
		"size":   json.Number("20"),
		"text":   "20 GiB, locked false",
		"plain":  "no expression",
		"number": json.Number("7"),
	} {
		if got := spec[field]; got != want {
			t.Errorf("%s = %#v, want %#v", field, got, want)
		}
	}
	if got := spec["disk"].(map[string]any)["path"]; got != "/dev/vda" {
		t.Errorf("disk.path = %v, want /dev/vda", got)
	}
	if got, ok := spec["tags"].([]any); !ok || len(got) != 2 || got[0] != "w1" || got[1] != "disk" {
		t.Errorf("tags = %#v, want [w1 disk]", spec["tags"])
	}
}

// TestTemplateIntegerArithmetic multiplies an integer fact, which Load gives as an int64.
func TestTemplateIntegerArithmetic(t *testing.T) {
	tpl, err := compileTemplate("MachinePool workers", []any{
		map[string]any{"kind": "X", "metadata": map[string]any{"name": "x"}, "spec": map[string]any{"count": "${machine.spec.facts.disks * 2}"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	docs, err := tpl.render(machine("w1", map[string]any{"disks": int64(2)}))
	if err != nil {
		t.Fatal(err)
	}
	if got := docs[0].Object["spec"].(map[string]any)["count"]; got != json.Number("4") {
		t.Errorf("count = %#v, want 4", got)
	}
}

func TestTemplateCompileErrorNamesThePath(t *testing.T) {
	_, err := compileTemplate("MachinePool workers", []any{
		map[string]any{"kind": "X", "spec": map[string]any{"a": "${machine.spec.(}"}},
	})
	if err == nil || !strings.Contains(err.Error(), "MachinePool workers: nodeTemplate[0].spec.a") {
		t.Fatalf("err = %v, want one naming MachinePool workers: nodeTemplate[0].spec.a", err)
	}
}

func TestTemplateRenderErrorNamesThePath(t *testing.T) {
	tpl, err := compileTemplate("MachinePool workers", []any{
		map[string]any{"kind": "X", "metadata": map[string]any{"name": "x"}, "spec": map[string]any{"a": "${machine.spec.facts.missing}"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tpl.render(machine("w1", map[string]any{}))
	if err == nil || !strings.Contains(err.Error(), "nodeTemplate[0].spec.a") {
		t.Fatalf("err = %v, want one naming nodeTemplate[0].spec.a", err)
	}
}

func TestTemplateTextRefusesAFraction(t *testing.T) {
	tpl, err := compileTemplate("MachinePool workers", []any{
		map[string]any{"kind": "X", "metadata": map[string]any{"name": "x"}, "spec": map[string]any{"a": "size ${machine.spec.facts.size}"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tpl.render(machine("w1", map[string]any{"size": 1.5}))
	if err == nil || !strings.Contains(err.Error(), "nodeTemplate[0].spec.a: ${machine.spec.facts.size} is 1.5, which is no integer") {
		t.Fatalf("err = %v, want one refusing the fraction 1.5 in text", err)
	}
}
