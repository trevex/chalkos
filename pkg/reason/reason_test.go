package reason

import (
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"
)

// A reason prints as domain/NAME and parses back; a bare NAME parses without a domain.
func TestParseAndString(t *testing.T) {
	for in, want := range map[string]Reason{
		"NO_FALLBACK_SECRET":                       {"", "NO_FALLBACK_SECRET"},
		"kubernetes.chalkos.dev/REVOKED_LIST_FULL": {"kubernetes.chalkos.dev", "REVOKED_LIST_FULL"},
		"db.acme.example/ENGINE_CHANGE":            {"db.acme.example", "ENGINE_CHANGE"},
	} {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %v, %v; want %v", in, got, err, want)
		}
		if got.String() != in {
			t.Errorf("%v prints as %q", got, got.String())
		}
	}
	for _, bad := range []string{"", "engine-change", "Acme/X", "a/", "/X", "a/b/X"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) passes", bad)
		}
	}
	if (Reason{}).String() != "" || !(Reason{}).IsZero() {
		t.Error("the zero Reason prints or is not zero")
	}
}

// Of finds a detailed error's reason deep in a tree, and a node's ReasonDetail in a connect
// error's details, with its metadata.
func TestOf(t *testing.T) {
	local := detailed{TrialRecordUnreadable, map[string]string{"fence": "lab/42"}}
	wrapped := fmt.Errorf("deliver: %w", errors.Join(errors.New("other"), local))
	if r, md := Of(wrapped); r != TrialRecordUnreadable || md["fence"] != "lab/42" {
		t.Errorf("Of(wrapped) = %v, %v", r, md)
	}
	bootstrapped := Reason{"kubernetes.chalkos.dev", "BOOTSTRAPPED_ALREADY"}
	d, err := Detail(bootstrapped, map[string]string{"a": "b"})
	if err != nil {
		t.Fatal(err)
	}
	remote := connect.NewError(connect.CodeFailedPrecondition, "bootstrapped").WithDetail(d)
	if r, md := Of(fmt.Errorf("bootstrap cp1: %w", remote)); r != bootstrapped || md["a"] != "b" {
		t.Errorf("Of(remote) = %v, %v", r, md)
	}
	if !Is(remote, bootstrapped) || Is(remote, ConfigRefused) || Is(nil, Reason{}) {
		t.Error("Is matches the wrong reason")
	}
	if r, md := Of(errors.New("plain")); !r.IsZero() || md != nil {
		t.Errorf("a plain error has %v, %v", r, md)
	}
}

type detailed struct {
	r  Reason
	md map[string]string
}

func (d detailed) Error() string                             { return "detailed" }
func (d detailed) ReasonDetail() (Reason, map[string]string) { return d.r, d.md }
