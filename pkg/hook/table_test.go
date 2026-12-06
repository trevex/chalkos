package hook

import (
	"encoding/json"
	"strings"
	"testing"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
)

const tableJSON = `{
  "apiVersion": "hooks.chalkos.dev/v1",
  "flavor": "acmedb",
  "hooks": {
    "caught-up": {
      "program": ["/nix/store/aaaa-acmedb-hooks/bin/acmedb-hooks"],
      "role": "operator",
      "sandbox": {"PrivateNetwork": false, "RestrictAddressFamilies": ["AF_UNIX", "AF_INET", "AF_INET6"]},
      "schema": {"name": "caught-up", "effect": "EFFECT_READ", "args": {"type": "object"}, "facts": {"type": "object"},
                 "timeout": "30s", "reasons": ["LAGGING"]}
    },
    "member-remove": {"program": ["/nix/store/aaaa-acmedb-hooks/bin/acmedb-hooks"], "role": "admin",
      "schema": {"name": "member-remove", "effect": "EFFECT_WRITE", "args": {"type": "object"}, "facts": {"type": "object"}, "timeout": "300s"}},
    "facts": {"builtin": true, "role": "reader",
      "schema": {"name": "facts", "effect": "EFFECT_READ", "args": {"type": "object"}, "facts": {"type": "object"}, "timeout": "10s"}}
  }
}`

func TestParseTable(t *testing.T) {
	table, err := ParseTable([]byte(tableJSON))
	if err != nil {
		t.Fatal(err)
	}
	if table.Flavor != "acmedb" {
		t.Errorf("flavor %q", table.Flavor)
	}
	entry, schema, ok := table.Hook("caught-up")
	if !ok {
		t.Fatal("no caught-up")
	}
	if entry.Role != RoleOperator || entry.Program[0] != "/nix/store/aaaa-acmedb-hooks/bin/acmedb-hooks" {
		t.Errorf("entry %+v", entry)
	}
	if schema.Effect != hookv1.HookSchema_EFFECT_READ || schema.Timeout.AsDuration().String() != "30s" || schema.Reasons[0] != "LAGGING" {
		t.Errorf("schema %v", schema)
	}
	if entry, schema, ok := table.Hook("facts"); !ok || !entry.Builtin || schema.Name != "facts" {
		t.Errorf("facts: %+v %v %v", entry, schema, ok)
	}
	if _, _, ok := table.Hook("nope"); ok {
		t.Error("an unknown hook was found")
	}
	var none *Table
	if _, _, ok := none.Hook("facts"); ok {
		t.Error("a nil table has a hook")
	}
}

// edit is tableJSON with fn applied to its decoded form.
func edit(t *testing.T, fn func(m map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(tableJSON), &m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func hookOf(m map[string]any, name string) map[string]any {
	return m["hooks"].(map[string]any)[name].(map[string]any)
}

func TestParseTableRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(m map[string]any)
		want string
	}{
		"another version": {func(m map[string]any) { m["apiVersion"] = "hooks.chalkos.dev/v2" },
			"hooks.json is of hooks.chalkos.dev/v2; this chalkd reads hooks.chalkos.dev/v1"},
		"an unknown field": {func(m map[string]any) { m["extra"] = 1 }, `unknown field "extra"`},
		"builtin and program": {func(m map[string]any) { hookOf(m, "facts")["program"] = []string{"/bin/x"} },
			"hook facts: both builtin and a program"},
		"neither": {func(m map[string]any) { delete(hookOf(m, "facts"), "builtin") },
			"hook facts: neither builtin nor a program"},
		"a role": {func(m map[string]any) { hookOf(m, "facts")["role"] = "root" },
			`hook facts: the role "root" is none of reader, operator, admin and node`},
		"a relative program": {func(m map[string]any) { hookOf(m, "caught-up")["program"] = []string{"bin/x"} },
			`hook caught-up: the program "bin/x" is not an absolute path`},
		"another name": {func(m map[string]any) { hookOf(m, "facts")["schema"].(map[string]any)["name"] = "other" },
			`hook facts: its schema is of hook "other"`},
		"a bad name": {func(m map[string]any) {
			h := hookOf(m, "facts")
			h["schema"].(map[string]any)["name"] = "Facts"
			m["hooks"].(map[string]any)["Facts"] = h
		}, "hook Facts: the name does not match"},
		"no effect": {func(m map[string]any) { delete(hookOf(m, "facts")["schema"].(map[string]any), "effect") },
			"hook facts: its schema names no effect"},
		"no timeout": {func(m map[string]any) { delete(hookOf(m, "facts")["schema"].(map[string]any), "timeout") },
			"hook facts: the timeout 0s is not positive"},
		"a bad reason": {func(m map[string]any) {
			hookOf(m, "caught-up")["schema"].(map[string]any)["reasons"] = []string{"lagging"}
		},
			`hook caught-up: the reason "lagging" is neither NAME nor domain/NAME`},
		"no flavor": {func(m map[string]any) { delete(m, "flavor") }, "hooks.json names no flavor"},
		"an unknown schema field": {func(m map[string]any) { hookOf(m, "facts")["schema"].(map[string]any)["x"] = 1 },
			"hook facts: its schema:"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseTable(edit(t, tc.edit))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}

// TestProgramHookCannotTakeTheNodeRole checks that only a built-in hook may be called by nodes:
// chalkd hands a built-in hook the caller's certificate, which a program never gets.
func TestProgramHookCannotTakeTheNodeRole(t *testing.T) {
	_, err := ParseTable(edit(t, func(m map[string]any) { hookOf(m, "caught-up")["role"] = RoleNode }))
	if want := "hook caught-up: only a built-in hook can take the node role"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}
	table, err := ParseTable(edit(t, func(m map[string]any) { hookOf(m, "facts")["role"] = RoleNode }))
	if err != nil {
		t.Fatal(err)
	}
	if entry, _, _ := table.Hook("facts"); entry.Role != RoleNode {
		t.Errorf("facts takes the role %q, want node", entry.Role)
	}
}

func TestParseTableRefusesTrailingData(t *testing.T) {
	if _, err := ParseTable([]byte(tableJSON + "{}")); err == nil || !strings.Contains(err.Error(), "data after the JSON value") {
		t.Errorf("err = %v", err)
	}
}
