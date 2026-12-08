package v1alpha1_test

import (
	"os"
	"regexp"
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
	var opts []cel.EnvOption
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
