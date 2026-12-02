package identity

import (
	"fmt"
	"strings"
	"testing"
)

func TestStaticAddresses(t *testing.T) {
	id := Identity{Network: map[string]any{"networks": map[string]any{
		"20-b": map[string]any{"address": []any{"10.0.1.1/24"}},
		"10-a": map[string]any{"address": []any{"10.0.0.1/24", "fd00::1/64"}},
		"30-c": map[string]any{"DHCP": "yes"},
	}}}
	got := id.StaticAddresses()
	want := []string{"10.0.0.1", "fd00::1", "10.0.1.1"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("StaticAddresses() = %v, want %v", got, want)
	}
}

func TestFlavor(t *testing.T) {
	type part struct {
		Name string `json:"name"`
	}
	var id Identity
	var got part
	if ok, err := id.Flavor("a", &got); ok || err != nil {
		t.Fatalf("Flavor of an identity without a flavor part = %v, %v; want false, nil", ok, err)
	}
	if err := id.SetFlavor("a", part{Name: "n1"}); err != nil {
		t.Fatal(err)
	}
	if string(id.Flavors["a"]) != `{"name":"n1"}` {
		t.Errorf("Flavors[a] = %s", id.Flavors["a"])
	}
	if ok, err := id.Flavor("a", &got); !ok || err != nil || got.Name != "n1" {
		t.Errorf("Flavor(a) = %v, %v, %+v; want true, nil, n1", ok, err, got)
	}
	if ok, err := id.Flavor("b", &got); ok || err != nil {
		t.Errorf("Flavor(b) = %v, %v; want false, nil", ok, err)
	}
	if err := id.SetFlavor("n", (*part)(nil)); err == nil || id.Flavors["n"] != nil {
		t.Errorf("SetFlavor of a nil pointer = %v, part %s; want an error and no part", err, id.Flavors["n"])
	}
	id.Flavors["c"] = []byte(`[]`)
	if ok, err := id.Flavor("c", &got); !ok || err == nil {
		t.Errorf("Flavor(c) of a part that does not decode = %v, %v; want true and an error", ok, err)
	}
}

func TestStaticPrefixes(t *testing.T) {
	id := Identity{Network: map[string]any{"networks": map[string]any{
		"20-b": map[string]any{"address": []any{"10.0.1.1/24", "10.0.2.1"}},
		"10-a": map[string]any{"address": []any{"fd00::1/64"}},
	}}}
	got := fmt.Sprint(id.StaticPrefixes())
	if want := "[fd00::1/64 10.0.1.1/24]"; got != want {
		t.Errorf("StaticPrefixes() = %s, want %s", got, want)
	}
}
