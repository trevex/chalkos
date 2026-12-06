package hook

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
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
    "facts": {"program": ["/nix/store/aaaa-acmedb-hooks/bin/acmedb-hooks"], "role": "reader",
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
	if entry, schema, ok := table.Hook("facts"); !ok || len(entry.Program) != 1 || schema.Name != "facts" {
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
		"a built-in hook": {func(m map[string]any) { hookOf(m, "facts")["builtin"] = true },
			`unknown field "builtin"`},
		"no program": {func(m map[string]any) { delete(hookOf(m, "facts"), "program") },
			"hook facts: it names no program"},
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

// TestHooksTakeTheNodeRole checks that a program and a built-in hook may both be called by nodes:
// chalkd tells either which node calls.
func TestHooksTakeTheNodeRole(t *testing.T) {
	table, err := ParseTable(edit(t, func(m map[string]any) {
		hookOf(m, "caught-up")["role"] = RoleNode
		hookOf(m, "facts")["role"] = RoleNode
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"caught-up", "facts"} {
		if entry, _, _ := table.Hook(name); entry.Role != RoleNode {
			t.Errorf("%s takes the role %q, want node", name, entry.Role)
		}
	}
}

func TestParseTableRefusesTrailingData(t *testing.T) {
	if _, err := ParseTable([]byte(tableJSON + "{}")); err == nil || !strings.Contains(err.Error(), "data after the JSON value") {
		t.Errorf("err = %v", err)
	}
}

// withDeliveryCheck is tableJSON with a delivery check called check-delivery, edited by fn, as
// the image's delivery check.
func withDeliveryCheck(t *testing.T, fn func(schema *hookv1.HookSchema)) []byte {
	t.Helper()
	s := DeliveryCheck("check-delivery", nil).Schema()
	if fn != nil {
		fn(s)
	}
	schema, err := protojson.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return edit(t, func(m map[string]any) {
		var raw map[string]any
		if err := json.Unmarshal(schema, &raw); err != nil {
			t.Fatal(err)
		}
		m["hooks"].(map[string]any)["check-delivery"] = map[string]any{
			"program": []any{"/nix/store/aaaa-acmedb-hooks/bin/acmedb-hooks"}, "role": "operator", "schema": raw}
		m["points"] = map[string]any{"deliveryCheck": "check-delivery"}
	})
}

func TestParseTableDeliveryCheck(t *testing.T) {
	table, err := ParseTable(withDeliveryCheck(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if table.Points.DeliveryCheck != "check-delivery" {
		t.Errorf("the delivery check is %q", table.Points.DeliveryCheck)
	}
	if table, err := ParseTable([]byte(tableJSON)); err != nil || table.Points.DeliveryCheck != "" {
		t.Errorf("a table without points: %v, %v", table, err)
	}
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"an unknown hook": {edit(t, func(m map[string]any) { m["points"] = map[string]any{"deliveryCheck": "nope"} }),
			"the delivery check nope is no hook of the table"},
		"a write hook": {withDeliveryCheck(t, func(s *hookv1.HookSchema) { s.Effect = hookv1.HookSchema_EFFECT_WRITE }),
			"the delivery check check-delivery writes; a delivery check reads alone"},
		"other arguments": {withDeliveryCheck(t, func(s *hookv1.HookSchema) { s.Args = mustStruct(map[string]any{"type": "object"}) }),
			"the delivery check check-delivery takes arguments of its own; it takes delivery.chalkos.dev/v1, as hook.DeliveryCheck declares them"},
		"a long timeout": {withDeliveryCheck(t, func(s *hookv1.HookSchema) { s.Timeout = durationpb.New(3 * time.Minute) }),
			"the delivery check check-delivery may run 3m0s; a delivery check runs 2m0s at most"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseTable(tc.data); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}
