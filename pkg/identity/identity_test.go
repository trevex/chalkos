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
