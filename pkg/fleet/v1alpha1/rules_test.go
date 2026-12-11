package v1alpha1_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
)

// markerRule is the rule of the XValidation marker the pattern finds in the file, as the CRD
// carries it; the pattern matches the marker's rule and what follows it up to the field or type.
func markerRule(t *testing.T, file, pattern string) string {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`XValidation:rule="([^"]*)"` + pattern).FindSubmatch(src)
	if m == nil {
		t.Fatalf("%s has no XValidation rule before %s", file, pattern)
	}
	return string(m[1])
}

// evalRule evaluates a CEL rule as the API server does, with self and, for a transition rule,
// oldSelf, each an object of the JSON its field holds.
func evalRule(t *testing.T, rule string, vars map[string]any) bool {
	t.Helper()
	opts := []cel.EnvOption{cel.OptionalTypes()}
	for name := range vars {
		opts = append(opts, cel.Variable(name, cel.MapType(cel.StringType, cel.DynType)))
	}
	env, err := cel.NewEnv(opts...)
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(rule)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := prg.Eval(vars)
	if err != nil {
		t.Fatal(err)
	}
	return out.Value() == true
}

// The rule of BootstrapClient admits an entry of exactly one of file and secretRef.
func TestBootstrapClientRule(t *testing.T) {
	rule := markerRule(t, "cluster_types.go", `.*\ntype BootstrapClient struct`)
	file := map[string]any{"path": "c.pem"}
	ref := map[string]any{"name": "c"}
	for _, c := range []struct {
		self map[string]any
		want bool
	}{
		{map[string]any{"file": file}, true},
		{map[string]any{"secretRef": ref}, true},
		{map[string]any{"file": file, "secretRef": ref}, false},
		{map[string]any{}, false},
	} {
		if got := evalRule(t, rule, map[string]any{"self": c.self}); got != c.want {
			t.Errorf("rule on %v = %v, want %v", c.self, got, c.want)
		}
	}
}

// A MachinePool keeps the clusterRef it was created with, as its Machines keep theirs.
func TestMachinePoolClusterRefIsImmutable(t *testing.T) {
	for file, field := range map[string]string{"machinepool_types.go": "MachinePoolSpec", "machine_types.go": "MachineSpec"} {
		rule := markerRule(t, file, `.*\n\tClusterRef LocalRef`)
		prod, test := map[string]any{"name": "prod"}, map[string]any{"name": "test"}
		if !evalRule(t, rule, map[string]any{"self": prod, "oldSelf": prod}) {
			t.Errorf("%s.clusterRef refuses an update that keeps it", field)
		}
		if evalRule(t, rule, map[string]any{"self": test, "oldSelf": prod}) {
			t.Errorf("%s.clusterRef accepts an update that moves it to another Cluster", field)
		}
	}
}

// An Operation does exactly one thing, keeps its cluster and its request, and lets a rotation's
// finishNow go from false to true and never back.
func TestOperationRules(t *testing.T) {
	prod := map[string]any{"name": "prod"}
	one := markerRule(t, "operation_types.go", `,message="an Operation does exactly one`)
	for _, c := range []struct {
		self map[string]any
		want bool
	}{
		{map[string]any{"clusterRef": prod, "revoke": map[string]any{"name": "cp2"}}, true},
		{map[string]any{"clusterRef": prod, "pruneRevoked": map[string]any{}}, true},
		{map[string]any{"clusterRef": prod}, false},
		{map[string]any{"clusterRef": prod, "revoke": map[string]any{"name": "cp2"}, "remove": map[string]any{"name": "cp2"}}, false},
		{map[string]any{"clusterRef": prod, "disrupt": map[string]any{"name": "w2"}}, true},
		{map[string]any{"clusterRef": prod, "disrupt": map[string]any{"name": "w2"}, "remove": map[string]any{"name": "w2"}}, false},
	} {
		if got := evalRule(t, one, map[string]any{"self": c.self}); got != c.want {
			t.Errorf("exactly one on %v = %v, want %v", c.self, got, c.want)
		}
	}

	fixed := markerRule(t, "operation_types.go", `,message="an Operation's request cannot change`)
	rev := func(name string) map[string]any {
		return map[string]any{"clusterRef": prod, "revoke": map[string]any{"name": name}}
	}
	if !evalRule(t, fixed, map[string]any{"self": rev("cp2"), "oldSelf": rev("cp2")}) {
		t.Error("an unchanged revoke is refused")
	}
	if evalRule(t, fixed, map[string]any{"self": rev("cp3"), "oldSelf": rev("cp2")}) {
		t.Error("a revoke's name can change")
	}
	dis := func(name string) map[string]any {
		return map[string]any{"clusterRef": prod, "disrupt": map[string]any{"name": name}}
	}
	if evalRule(t, fixed, map[string]any{"self": dis("w3"), "oldSelf": dis("w2")}) {
		t.Error("a disruption's name can change")
	}
	rot := func(finishNow ...bool) map[string]any {
		r := map[string]any{"target": "ca"}
		if len(finishNow) > 0 {
			r["finishNow"] = finishNow[0]
		}
		return r
	}
	op := func(r map[string]any) map[string]any { return map[string]any{"clusterRef": prod, "rotate": r} }
	if !evalRule(t, fixed, map[string]any{"self": op(rot(true)), "oldSelf": op(rot())}) {
		t.Error("a rotation's finishNow cannot be set")
	}

	finishNow := markerRule(t, "operation_types.go", `,message="finishNow cannot be unset`)
	for _, c := range []struct {
		name     string
		from, to map[string]any
		want     bool
	}{
		{"unset to true", rot(), rot(true), true},
		{"false to true", rot(false), rot(true), true},
		{"true to true", rot(true), rot(true), true},
		{"unset to unset", rot(), rot(), true},
		{"true to false", rot(true), rot(false), false},
		{"true to unset", rot(true), rot(), false},
	} {
		if got := evalRule(t, finishNow, map[string]any{"self": c.to, "oldSelf": c.from}); got != c.want {
			t.Errorf("finishNow %s = %v, want %v", c.name, got, c.want)
		}
	}

	renew := markerRule(t, "operation_types.go", `,message="name nodes or set all`)
	for _, c := range []struct {
		self map[string]any
		want bool
	}{
		{map[string]any{"all": true}, true},
		{map[string]any{"nodes": []any{"w1"}}, true},
		{map[string]any{}, false},
		{map[string]any{"all": true, "nodes": []any{"w1"}}, false},
	} {
		if got := evalRule(t, renew, map[string]any{"self": c.self}); got != c.want {
			t.Errorf("renew rule on %v = %v, want %v", c.self, got, c.want)
		}
	}
}

// kubectl get cop shows whether a flavor operation's outputs are stale.
func TestOperationStaleColumn(t *testing.T) {
	data, err := os.ReadFile("operation_types.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "+kubebuilder:printcolumn:name=\"Stale\",type=string,JSONPath=`.status.conditions[?(@.type==\"Stale\")].status`") {
		t.Fatal("no Stale printcolumn")
	}
}

// The API server refuses the fields only chalkctl reads, each wherever it is set and with a
// message that names what to do instead.
func TestChalkctlOnlyFieldsAreRefused(t *testing.T) {
	for _, c := range []struct{ file, field string }{
		{"cluster_types.go", `\n\tFiles \[\]string`},
		{"machinepool_types.go", `\n\tFiles \[\]string`},
		{"machine_types.go", `\n\tFiles \[\]string`},
		{"cluster_types.go", `\n\tDirectory string`},
		{"cluster_types.go", `\n\tFile \*SecretsFile`},
		{"cluster_types.go", `\n\tFile \*BootstrapClientFile`},
	} {
		rule := markerRule(t, c.file, `,message="[^"]*chalkctl[^"]*"\n(\t// \+optional)?`+c.field)
		if rule != "false" {
			t.Errorf("%s: the rule of %s is %q, want false", c.file, c.field, rule)
		}
	}
}

// An image names a reference in a registry or, for chalkctl, a directory; the API server refuses
// the directory with a rule of its own.
func TestImageSourceRule(t *testing.T) {
	rule := markerRule(t, "cluster_types.go", `.*\ntype ImageSource struct`)
	for _, c := range []struct {
		self map[string]any
		want bool
	}{
		{map[string]any{"oci": "ghcr.io/example/node:v1"}, true},
		{map[string]any{"directory": "images/node"}, true},
		{map[string]any{}, false},
	} {
		if got := evalRule(t, rule, map[string]any{"self": c.self}); got != c.want {
			t.Errorf("rule on %v = %v, want %v", c.self, got, c.want)
		}
	}
}

// A MachineConfig holds one document at least.
func TestMachineConfigDocumentsRule(t *testing.T) {
	rule := markerRule(t, "machineconfig_types.go", `.*\ntype MachineConfigSpec struct`)
	doc := map[string]any{"apiVersion": "chalkos.dev/v1alpha1", "kind": "Host", "metadata": map[string]any{"name": "default"}}
	for _, c := range []struct {
		self map[string]any
		want bool
	}{
		{map[string]any{"documents": []any{doc}}, true},
		{map[string]any{"documents": []any{}}, false},
		{map[string]any{}, false},
	} {
		if got := evalRule(t, rule, map[string]any{"self": c.self}); got != c.want {
			t.Errorf("rule on %v = %v, want %v", c.self, got, c.want)
		}
	}
}
