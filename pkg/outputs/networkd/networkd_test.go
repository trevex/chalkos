package networkd_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/jsonfile"
	"github.com/chalkos-dev/chalkos/pkg/outputs/networkd"
)

// schemas holds the schemas of networkd's Network and NetDev kinds, as an image generates them.
const schemas = "../../../pkg/schema/schematest/fixtures/networkd"

// documents decodes the documents of an output's input, by kind, with exact numbers.
func documents(t *testing.T, text string) map[string]any {
	t.Helper()
	var byKind map[string]any
	if err := jsonfile.DecodeExact([]byte(text), &byKind); err != nil {
		t.Fatal(err)
	}
	return byKind
}

// Render gives the units of the documents, which a flavor's renderer adds its own to, and Write
// writes them all.
func TestRenderAddAppendWrite(t *testing.T) {
	units, err := networkd.Render(schemas, documents(t, `{"Network": [
		{"metadata": {"name": "10-lan"}, "spec": {"match": {"name": "enp1s0"}, "network": {"address": "10.0.0.11/24"}}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := units.Add("50-tenant.netdev",
		networkd.Section{Name: "NetDev", Keys: []networkd.Key{{"Name", "tenant"}, {"Kind", "vrf"}}},
		networkd.Section{Name: "VRF", Keys: []networkd.Key{{"Table", "100"}}}); err != nil {
		t.Fatal(err)
	}
	if err := units.Add("10-lan.network"); err == nil {
		t.Error("Add replaced a unit of the documents")
	}
	if err := units.Append("10-lan.network", networkd.Section{Name: "Network", Keys: []networkd.Key{{"VRF", "tenant"}}}); err != nil {
		t.Fatal(err)
	}
	want := networkd.Units{
		"10-lan.network":   "[Match]\nName=enp1s0\n\n[Network]\nAddress=10.0.0.11/24\n\n[Network]\nVRF=tenant\n\n",
		"50-tenant.netdev": "[NetDev]\nName=tenant\nKind=vrf\n\n[VRF]\nTable=100\n\n",
	}
	if !reflect.DeepEqual(units, want) {
		t.Fatalf("units = %q, want %q", units, want)
	}

	out := t.TempDir()
	if err := units.Write(out); err != nil {
		t.Fatal(err)
	}
	for name, text := range want {
		if data, err := os.ReadFile(filepath.Join(out, name)); err != nil || string(data) != text {
			t.Errorf("%s = %q, %v", name, data, err)
		}
	}
	if err := (networkd.Units{"../x.network": ""}).Write(out); err == nil {
		t.Error("Write wrote a unit outside its directory")
	}
}

// A value that would span lines is refused before it reaches a unit.
func TestAddRefusesLineBreaks(t *testing.T) {
	units := networkd.Units{}
	for _, s := range []networkd.Section{
		{Name: "Network", Keys: []networkd.Key{{"VRF", "a\nb"}}},
		{Name: "Network]\n[Match", Keys: nil},
		{Name: "Network", Keys: []networkd.Key{{"A=B\nC", "d"}}},
	} {
		if err := units.Add("a.network", s); err == nil || !strings.HasPrefix(err.Error(), "internal error: ") {
			t.Errorf("Add(%q) = %v, want an internal error", s, err)
		}
		if err := units.Append("a.network", s); err == nil {
			t.Errorf("Append(%q) = nil, want an internal error", s)
		}
	}
	if len(units) != 0 {
		t.Errorf("units = %q after refusals", units)
	}
}

// Without documents there are no units, so the image's own apply.
func TestRenderWithoutDocuments(t *testing.T) {
	units, err := networkd.Render(filepath.Join(t.TempDir(), "none"), nil)
	if err != nil || len(units) != 0 {
		t.Errorf("units = %v, %v; want none", units, err)
	}
}
