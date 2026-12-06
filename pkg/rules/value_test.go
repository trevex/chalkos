package rules

import (
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
)

func TestStringRule(t *testing.T) {
	r, err := CompileString("renewVia.endpoint", `config["k8s.example/v1"].Cluster["lab"].spec.endpoint.name`)
	if err != nil {
		t.Fatal(err)
	}
	docs := config.Redact([]config.Document{config.FromObject(map[string]any{
		"apiVersion": "k8s.example/v1", "kind": "Cluster", "metadata": map[string]any{"name": "lab"},
		"spec": map[string]any{"endpoint": map[string]any{"name": "api"}},
	})})
	if got, err := r.String(docs, "n1"); err != nil || got != "api" {
		t.Errorf("String = %q, %v", got, err)
	}
	if _, err := r.String(config.Redact(nil), "n1"); err == nil || !strings.Contains(err.Error(), "renewVia.endpoint") {
		t.Errorf("without the Cluster: %v", err)
	}
	if r, err := CompileString("x", `node.name`); err != nil {
		t.Fatal(err)
	} else if got, _ := r.String(docs, "n1"); got != "n1" {
		t.Errorf("node.name = %q", got)
	}
}

func TestCompileStringRefuses(t *testing.T) {
	for expr, want := range map[string]string{
		`1 + 1`:            "not string",
		`facts.share.name`: "reads facts",
		`config[`:          "Syntax error",
	} {
		if _, err := CompileString("renewVia.endpoint", expr); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", expr, err, want)
		}
	}
}
