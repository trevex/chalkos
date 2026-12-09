package kube

import (
	"strings"
	"testing"
)

func TestParseLocation(t *testing.T) {
	for _, c := range []struct{ in, context, namespace, err string }{
		{in: "kubernetes://admin@lab/chalkos", context: "admin@lab", namespace: "chalkos"},
		{in: "kubernetes:///chalkos", namespace: "chalkos"},
		{in: "kubernetes://arn:aws:eks:eu-west-1:1234:cluster/prod/fleet", context: "arn:aws:eks:eu-west-1:1234:cluster/prod", namespace: "fleet"},
		{in: "kubernetes://kind-e2e/e2e", context: "kind-e2e", namespace: "e2e"},
		{in: "admin@lab/chalkos", err: "kubernetes://<context>/<namespace>"},
		{in: "kubernetes://admin@lab", err: "kubernetes://<context>/<namespace>"},
		{in: "kubernetes://admin@lab/", err: "namespace"},
		{in: "kubernetes://admin@lab/Chalkos", err: "namespace"},
	} {
		t.Run(c.in, func(t *testing.T) {
			l, err := ParseLocation(c.in)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err %v, want one naming %q", err, c.err)
				}
				return
			}
			if err != nil || l.Context != c.context || l.Namespace != c.namespace {
				t.Fatalf("%+v, %v", l, err)
			}
			if l.String() != c.in {
				t.Errorf("String() = %s", l)
			}
		})
	}
	if d := (Location{Context: "admin@lab", Namespace: "chalkos"}).Describe(); d != "namespace chalkos of context admin@lab" {
		t.Errorf("Describe() = %s", d)
	}
	if d := (Location{Namespace: "chalkos"}).Describe(); d != "namespace chalkos of the current context" {
		t.Errorf("Describe() = %s", d)
	}
}
