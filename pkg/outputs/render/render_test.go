package render

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// A document's name names a file of the output, so one without a name, or one that would leave
// the output's directory, is an internal error.
func TestDocumentName(t *testing.T) {
	doc := func(name any) map[string]any { return map[string]any{"metadata": map[string]any{"name": name}} }
	if got, err := DocumentName("Network", doc("lan")); err != nil || got != "lan" {
		t.Errorf("DocumentName(lan) = %q, %v", got, err)
	}
	for _, bad := range []map[string]any{doc(""), doc("a/b"), doc("."), doc(".."), doc("a\x00"), doc(3), {}} {
		if _, err := DocumentName("Network", bad); err == nil || !IsInternal(err) {
			t.Errorf("DocumentName(%v) = %v, want an internal error", bad, err)
		}
	}
}

func TestByName(t *testing.T) {
	got := ByName([]Named[int]{{"a", 1}, {"b", 2}})
	if want := map[string]int{"a": 1, "b": 2}; !reflect.DeepEqual(got, want) {
		t.Errorf("ByName = %v, want %v", got, want)
	}
}

// A section or key holds one value or a list of them; ItemPath names each.
func TestOneOrMany(t *testing.T) {
	one, many := "10.0.0.1/24", []any{"10.0.0.1/24", "fd00::1/64"}
	if got := OneOrMany(one); !reflect.DeepEqual(got, []any{one}) {
		t.Errorf("OneOrMany(one) = %v", got)
	}
	if got := OneOrMany(many); !reflect.DeepEqual(got, many) {
		t.Errorf("OneOrMany(many) = %v", got)
	}
	if got := ItemPath("spec.address", one, 0); got != "spec.address" {
		t.Errorf("ItemPath(one) = %q", got)
	}
	if got := ItemPath("spec.address", many, 1); got != "spec.address[1]" {
		t.Errorf("ItemPath(many) = %q", got)
	}
}

func TestUnitValue(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want string
	}{
		{"eth0", "eth0"},
		{true, "true"},
		{false, "false"},
		{json.Number("1500"), "1500"},
	} {
		if got, err := UnitValue(tc.v); err != nil || got != tc.want {
			t.Errorf("UnitValue(%#v) = %q, %v, want %q", tc.v, got, err, tc.want)
		}
	}
	// A line break would end the key and let the rest set keys of its own.
	for _, bad := range []any{"a\nb", "a\rb", 1.5, nil, []any{"a"}} {
		if _, err := UnitValue(bad); err == nil || !IsInternal(err) {
			t.Errorf("UnitValue(%#v) = %v, want an internal error", bad, err)
		}
	}
}

func TestWithin(t *testing.T) {
	internal := InternalErrorf("broken")
	refusal := refusals.Errorf("Network", "lan", "spec.prefix", "is no prefix")
	other := errors.New("failed")
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"internal", internal, "internal error: Network lan: broken" + checked},
		{"wrapped internal", fmt.Errorf("render: %w", internal), "Network lan: render: internal error: broken" + checked},
		{"joined internal", errors.Join(internal, other), "Network lan: internal error: broken" + checked + "\nfailed"},
		{"refusal", refusal, refusal.Error()},
		{"other", other, "Network lan: failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Within("Network lan", tc.err).Error(); got != tc.want {
				t.Errorf("Within = %q, want %q", got, tc.want)
			}
		})
	}
}

// IsInternal tells a guard's error from the refusals of a check that goes on past them.
func TestIsInternal(t *testing.T) {
	refusal := refusals.Errorf("Network", "lan", "spec.prefix", "is no prefix")
	if IsInternal(refusal) || IsInternal(errors.Join(refusal, refusal)) {
		t.Error("a refusal is internal")
	}
	if !IsInternal(errors.Join(refusal, InternalErrorf("broken"))) {
		t.Error("a guard's error among refusals is not internal")
	}
}

// MustGet gives the target of a reference the input holds, and names one it lacks as an internal
// error: chalkd refuses a config whose references do not resolve before it renders.
func TestMustGet(t *testing.T) {
	tables := map[string]uint32{"tenant": 100}
	if got, err := MustGet(tables, "VRF", "tenant"); err != nil || got != 100 {
		t.Errorf("MustGet(tenant) = %d, %v, want 100", got, err)
	}
	want := `internal error: the input holds no VRF "lab", which a reference names; chalkd checks references before it renders`
	if _, err := MustGet(tables, "VRF", "lab"); err == nil || err.Error() != want {
		t.Errorf("MustGet(lab) = %v, want %s", err, want)
	}
}
