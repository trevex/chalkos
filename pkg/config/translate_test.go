package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/constants"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/schema/schematest"
)

// allSchemas combines the built-in kinds' fixture schemas with the networkd fixture.
func allSchemas(t *testing.T) *schema.Schemas {
	t.Helper()
	return schematest.Load(t, schematest.Builtin, schematest.Networkd)
}

func TestIdentityCarriesTheMatchedMAC(t *testing.T) {
	s, err := NewSet(mustParse(t, minimal+`---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-lab}
spec:
  match: {macAddress: "52:54:00:7b:00:11"}
  network: {address: [10.0.0.11/24]}
`), allSchemas(t))
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Identity("n1", "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"networks": map[string]any{"10-lab": map[string]any{
		"address":     []any{"10.0.0.11/24"},
		"matchConfig": map[string]any{"MACAddress": "52:54:00:7b:00:11"},
	}}}
	if !reflect.DeepEqual(id.Network, want) {
		t.Errorf("network = %#v, want %#v", id.Network, want)
	}
}

func mustParse(t *testing.T, yaml string) []Document {
	t.Helper()
	docs, err := Parse(strings.NewReader(yaml))
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

// The identity names the platform its image is built for and no role: the image's schemas, not a
// role, decide which config a node takes.
func TestIdentityNamesNoRole(t *testing.T) {
	s, err := NewSet(mustParse(t, minimal), allSchemas(t))
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Identity("n1", "kvm")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(id)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"role"`) || id.Platform != "kvm" {
		t.Errorf("identity = %s, want the platform kvm and no role", data)
	}
}

// TestSwapVolume takes a swap volume: the core translation refuses none.
func TestSwapVolume(t *testing.T) {
	s, err := parseSet(t, minimal+
		"---\napiVersion: storage.chalkos.dev/v1alpha1\nkind: Volume\nmetadata: {name: swap}\nspec: {size: 4G, format: swap}\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Identity("n1", ""); err != nil {
		t.Fatal(err)
	}
}

// hostDoc is a Host document of the hostname, given as YAML.
func hostDoc(hostname string) string {
	return "---\napiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {hostname: " + hostname + "}\n"
}

// TestIdentityHostname sets the hostname a Host document gives, and the node's name without one
// or for a Host whose hostname is null.
func TestIdentityHostname(t *testing.T) {
	for name, tc := range map[string]struct{ docs, want string }{
		"a Host":                    {hostDoc("host1"), "host1"},
		"a Host without a hostname": {hostDoc("null"), "n1"},
		"a Host with an empty spec": {"---\napiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {}\n", "n1"},
		"no Host":                   {"", "n1"},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := parseSet(t, minimal+tc.docs)
			if err != nil {
				t.Fatal(err)
			}
			id, err := s.Identity("n1", "")
			if err != nil {
				t.Fatal(err)
			}
			if id.Hostname != tc.want {
				t.Errorf("hostname = %q, want %q", id.Hostname, tc.want)
			}
		})
	}
}

// The container platform runs no udev, which applies Link documents: translation refuses them
// there, before the schemas, as does the check of an image's tests, and takes them elsewhere.
func TestTranslateRefusesLinksOnTheContainerPlatform(t *testing.T) {
	docs := mustParse(t, minimal+"---\napiVersion: networkd.chalkos.dev/v1alpha1\nkind: Link\nmetadata: {name: 10-uplink}\nspec: {}\n")
	_, _, err := Translate("n1", docs, allSchemas(t), Target{Platform: constants.ContainerPlatform})
	if err == nil || !strings.Contains(err.Error(), "Link/10-uplink: Link documents are unsupported on the container platform") {
		t.Errorf("Translate on the container platform = %v", err)
	}
	if _, _, err := Translate("n1", mustParse(t, minimal), allSchemas(t), Target{Platform: constants.ContainerPlatform}); err != nil {
		t.Errorf("a config without Link documents: %v", err)
	}
	// An image's tests check the set as chalkd does.
	if _, err := CheckRedacted(Redact(docs), allSchemas(t), Target{Platform: constants.ContainerPlatform}); err == nil || !strings.Contains(err.Error(), "Link documents are unsupported") {
		t.Errorf("CheckRedacted on the container platform = %v", err)
	}
}
