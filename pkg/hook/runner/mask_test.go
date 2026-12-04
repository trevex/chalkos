package runner

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func mustStruct(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMask(t *testing.T) {
	m := NewMask([]string{"s3cret", ""})
	if got := m.String("token=s3cret and s3cret"); got != "token=<redacted credential> and <redacted credential>" {
		t.Errorf("String: %q", got)
	}
	if got := NewMask([]string{""}).String("nothing here"); got != "nothing here" {
		t.Errorf("an empty value masked: %q", got)
	}
	// The longest first: a value that contains another is masked whole.
	if got := NewMask([]string{"ab", "abcd"}).String("abcd"); got != Redacted {
		t.Errorf("longest first: %q", got)
	}
	in := mustStruct(t, map[string]any{
		"a":    "has s3cret",
		"list": []any{"s3cret", 1.0, map[string]any{"deep": "x s3cret"}},
		"n":    2.0,
	})
	orig := proto.CloneOf(in)
	out := m.Struct(in)
	want := mustStruct(t, map[string]any{
		"a":    "has " + Redacted,
		"list": []any{Redacted, 1.0, map[string]any{"deep": "x " + Redacted}},
		"n":    2.0,
	})
	if !proto.Equal(out, want) {
		t.Errorf("Struct: %v", out)
	}
	if !proto.Equal(in, orig) {
		t.Error("Struct changed its argument")
	}
	if m.Struct(nil) != nil {
		t.Error("Struct(nil) is not nil")
	}
}

func TestCredentialValues(t *testing.T) {
	credentials := []string{"/args/token", "/facts/users/*/token", "/args/missing"}
	args := mustStruct(t, map[string]any{"token": "t0k", "other": "no"})
	facts := mustStruct(t, map[string]any{"users": []any{
		map[string]any{"name": "a", "token": "ua"},
		map[string]any{"name": "b", "token": "ub"},
		map[string]any{"name": "c", "token": ""},
	}})
	got := CredentialValues(credentials, args, facts)
	slices.Sort(got)
	if !slices.Equal(got, []string{"t0k", "ua", "ub"}) {
		t.Errorf("CredentialValues = %q", got)
	}
	if got := CredentialValues(credentials, nil, nil); len(got) != 0 {
		t.Errorf("without args or facts: %q", got)
	}
}

func TestMaskCredentials(t *testing.T) {

	facts := mustStruct(t, map[string]any{"users": map[string]any{"a": map[string]any{"token": "ua", "name": "ua"}}})
	got := MaskCredentials([]string{"/facts/users/*/token"}, facts)
	want := mustStruct(t, map[string]any{"users": map[string]any{"a": map[string]any{"token": Redacted, "name": "ua"}}})
	if !proto.Equal(got, want) {
		t.Errorf("MaskCredentials = %v", got)
	}
	if facts.Fields["users"].GetStructValue().Fields["a"].GetStructValue().Fields["token"].GetStringValue() != "ua" {
		t.Error("MaskCredentials changed its argument")
	}
}
