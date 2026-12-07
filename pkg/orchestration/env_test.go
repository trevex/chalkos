package orchestration

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
)

func bundle(t *testing.T) *Bundle {
	t.Helper()
	b, err := Load(descriptorJSON(t), tableOf(t, acmeHandlers()))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func compiled(t *testing.T) *Compiled {
	t.Helper()
	c, err := Compile(bundle(t))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Compile refuses a required expression left empty, as the check does.
func TestCompileRefusesAnEmptyRule(t *testing.T) {
	b := bundle(t)
	b.Descriptor.Constraints = []Rule{{Name: "guard", Message: "'blocked'"}}
	if _, err := Compile(b); err == nil || err.Error() != "chalkos.orchestration.constraints[0].rule: the expression is empty" {
		t.Errorf("Compile: %v", err)
	}
}

func TestEnvPlaces(t *testing.T) {
	b := bundle(t)
	// Each place, with a variable it sees and one it does not.
	for place, tc := range map[Place][2]string{
		PlaceRoles:          {"node.status.acmedb.member", "role.voter"},
		PlaceChanges:        {"desired.config.version == running.config.version", "node.status"},
		PlaceOrder:          {"role.voter && change.image && cluster.nodes.size() > 0", "facts"},
		PlaceStep:           {"target.name != node.name", "stage"},
		PlaceHealth:         {"facts.leader != '' && cluster.name != ''", "target"},
		PlaceExpect:         {"facts.leader != '' && target.name != ''", "node"},
		PlaceConstraint:     {"cluster.nodes.all(n, n.after.change.image)", "node"},
		PlaceConsistency:    {"cluster.nodes.all(n, n.config.documents.size() > 0)", "change"},
		PlaceStage:          {"stage.name != '' && node.name != '' && role.voter", "facts"},
		PlaceStageRule:      {"stage.name != '' && cluster.nodes.size() > 0 && flags == flags", "node"},
		PlaceStatus:         {"role.voter || node.name == ''", "cluster"},
		PlaceNodeHealth:     {"node.name == target.name", "node.status"},
		PlaceRotation:       {"role.voter && target.name != node.name && rotation.phase == 'accept' && cluster.nodes.size() > 0", "change"},
		PlaceRotationFinish: {"rotation.materials.size() > 0 && cluster.nodes.size() > 0", "node"},
	} {
		env, err := Env(b, place)
		if err != nil {
			t.Fatal(err)
		}
		if _, iss := env.Compile(tc[0]); iss.Err() != nil {
			t.Errorf("place %d: %s: %v", place, tc[0], iss.Err())
		}
		if _, iss := env.Compile(tc[1] + " == null"); iss.Err() == nil || !strings.Contains(iss.Err().Error(), "undeclared reference") && !strings.Contains(iss.Err().Error(), "undefined field") {
			t.Errorf("place %d: %s compiles: %v", place, tc[1], iss.Err())
		}
	}
}

func TestEnvFactsTypes(t *testing.T) {
	env, err := Env(bundle(t), PlaceRoles)
	if err != nil {
		t.Fatal(err)
	}
	if _, iss := env.Compile("node.status.acmedb.lag > 0"); iss.Err() == nil || !strings.Contains(iss.Err().Error(), "undefined field 'lag'") {
		t.Errorf("lag: %v", iss.Err())
	}
	env, err = Env(bundle(t), PlaceExpect)
	if err != nil {
		t.Fatal(err)
	}
	if _, iss := env.Compile("facts.voters.all(v, v.lag < 1048576)"); iss.Err() == nil || !strings.Contains(iss.Err().Error(), "ERROR: <input>:1:22: undefined field 'lag'") {
		t.Errorf("expect: %v", iss.Err())
	}
}

// A rotation's finishAfter is evaluated at the time of the call, over the cluster's documents as
// they are then.
func TestEvalDuration(t *testing.T) {
	c := compiled(t)
	expr := "duration(string(cluster.nodes.map(n, n.config.documents[0].spec.ttl).sort()[cluster.nodes.size() - 1]) + 's') + duration('1m')"
	cluster := func(ttls ...int) map[string]any {
		var nodes []any
		for _, ttl := range ttls {
			nodes = append(nodes, map[string]any{"config": map[string]any{"documents": []any{map[string]any{"spec": map[string]any{"ttl": ttl}}}}})
		}
		return map[string]any{"cluster": map[string]any{"nodes": nodes}}
	}
	if d, err := c.Duration(PlaceRotationFinish, expr, cluster(60, 3600)); err != nil || d != time.Hour+time.Minute {
		t.Errorf("finishAfter: %v, %v", d, err)
	}
	if d, err := c.Duration(PlaceRotationFinish, expr, cluster(60)); err != nil || d != 2*time.Minute {
		t.Errorf("finishAfter of a shorter lifetime: %v, %v", d, err)
	}
	if _, err := c.Duration(PlaceRotationFinish, "rotation.target", map[string]any{"rotation": map[string]any{"target": "x"}}); err == nil || err.Error() != "rotation.target gives string, not a duration" {
		t.Errorf("a string: %v", err)
	}
}

func TestEval(t *testing.T) {
	c := compiled(t)
	ok, err := c.Bool(PlaceStatus, "role.voter && !role.leader", map[string]any{"role": map[string]any{"voter": true, "leader": false}})
	if err != nil || !ok {
		t.Errorf("roles: %v %v", ok, err)
	}
	nodes := []any{
		map[string]any{"name": "a", "role": map[string]any{"coordinator": true}},
		map[string]any{"name": "b", "role": map[string]any{"coordinator": false}},
		map[string]any{"name": "c", "role": map[string]any{"coordinator": true}},
	}
	n, err := c.Eval(PlaceConsistency, "cluster.nodes.filter(n, n.role.coordinator).size()", map[string]any{"cluster": map[string]any{"name": "x", "nodes": nodes}})
	if err != nil || n != int64(2) {
		t.Errorf("count: %v %v", n, err)
	}
	m, err := c.Eval(PlaceConsistency, `{"n": cluster.nodes.map(n, n.name), "f": 1.5}`, map[string]any{"cluster": map[string]any{"nodes": nodes}})
	if err != nil || m.(map[string]any)["n"].([]any)[2] != "c" || m.(map[string]any)["f"] != 1.5 {
		t.Errorf("map: %v %v", m, err)
	}
}

// An evaluation converts only the variables its expression names, and gives what it gave with all
// of them.
func TestEvalNamedVariables(t *testing.T) {
	c := compiled(t)
	cluster := map[string]any{"name": "x", "nodes": []any{map[string]any{"name": "a", "role": map[string]any{"voter": true}}}}
	vars := map[string]any{
		"node": map[string]any{"name": "a"}, "target": map[string]any{"name": "b"},
		"role": map[string]any{"voter": true}, "cluster": cluster, "flags": map[string]any{},
	}
	for _, tc := range []struct {
		expr  string
		names []string
		want  bool
	}{
		{"target.name != node.name", []string{"node", "target"}, true},
		{"role.voter && node.name == 'a'", []string{"node", "role"}, true},
		{"cluster.nodes.exists(n, n.role.voter && n.name == target.name)", []string{"@result", "cluster", "n", "target"}, false},
		{"has(node.name) && cluster.nodes.size() == 1", []string{"cluster", "node"}, true},
		{"cel.bind(x, cluster.nodes, x.size()) == 1", []string{"cluster", "x"}, true},
		{"[1].exists(node, .node.name == 'a')", []string{"@result", "node"}, true},
	} {
		p, err := c.program(PlaceStep, "", tc.expr)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(p.names)); !slices.Equal(got, tc.names) {
			t.Errorf("%s: names %v, want %v", tc.expr, got, tc.names)
		}
		if got, err := c.Bool(PlaceStep, tc.expr, vars); err != nil || got != tc.want {
			t.Errorf("%s: %v %v, want %v", tc.expr, got, err, tc.want)
		}
	}
}

// node.materials holds what the node's status reports of its materials: a role reads whether it
// holds a CA's key, its validity and a named key's name, and a node that holds none has an
// empty map. The changes, which see the node without its status, do not see them.
func TestNodeMaterials(t *testing.T) {
	c := compiled(t)
	yes := true
	notAfter := time.Date(2036, 12, 1, 0, 0, 0, 0, time.UTC)
	st := &nodev1.MaterialsStatus{Cluster: "lab", StoreVersion: 7, Materials: []*nodev1.MaterialDigest{
		{Name: "ca", Type: "x509-ca", Digest: "sha256:aa", Key: &yes, NotAfter: timestamppb.New(notAfter)},
		{Name: "encryptionKey", Type: "named-symmetric-key", Digest: "sha256:bb", KeyName: "k-1", Accepted: 1},
	}}
	expr := `node.materials.cluster == "lab" && node.materials.storeVersion == 7 && node.materials.materials.ca.key && ` +
		`node.materials.materials.ca.notAfter > timestamp("2030-01-01T00:00:00Z") && !has(node.materials.materials.ca.keyName) && ` +
		`node.materials.materials.encryptionKey.keyName == "k-1" && node.materials.materials.encryptionKey.accepted == 1`
	ok, err := c.Bool(PlaceRoles, expr, map[string]any{"node": map[string]any{"materials": MaterialsOf(st)}})
	if err != nil || !ok {
		t.Errorf("a node with materials: %v, %v", ok, err)
	}
	ok, err = c.Bool(PlaceRoles, "size(node.materials.materials) == 0 && node.materials.cluster == ''", map[string]any{"node": map[string]any{"materials": MaterialsOf(nil)}})
	if err != nil || !ok {
		t.Errorf("a node without materials: %v, %v", ok, err)
	}
	env, err := Env(bundle(t), PlaceChanges)
	if err != nil {
		t.Fatal(err)
	}
	if _, iss := env.Compile("node.materials == null"); iss.Err() == nil {
		t.Error("the changes see node.materials")
	}
}
