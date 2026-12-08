package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/chalkos-dev/chalkos/pkg/schema"
)

func TestWriteKinds(t *testing.T) {
	page := filepath.Join(t.TempDir(), "kinds.md")
	if err := writeKinds(page, "testdata/kinds/schemas", []string{"testdata/kinds/fleet.chalkos.dev_v1alpha1_Cluster.json", "testdata/kinds/fleet.chalkos.dev_v1alpha1_MachinePool.json", "testdata/kinds/fleet.chalkos.dev_v1alpha1_Machine.json"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.HasPrefix(got, "---\ntitle: \"Config kinds\"\n") {
		t.Errorf("front matter: %q", got[:min(len(got), 80)])
	}
	// A section per API group, chalkos.dev's first and the others by name, each kind within its
	// group, then the files given in a section of their own.
	order := []string{
		"\n# Config kinds\n\nThis page is for operators who write",
		"\n## chalkos.dev { #chalkos-dev }\n\nThe kinds of `chalkos.dev` ",
		"\n### Node { #node }\n",
		"\n## networkd.chalkos.dev { #networkd-chalkos-dev }\n\n",
		"\n### Link { #link }\n",
		"\n## storage.chalkos.dev { #storage-chalkos-dev }\n\n",
		"\n### Volume { #volume }\n",
		"\n## Fleet documents and lab files { #fleet-documents-and-lab-files }\n\n",
		"\n### Cluster { #cluster }\n",
		"\n### MachinePool { #machinepool }\n",
		"\n### Machine { #machine }\n",
		"\nSources: ",
	}
	last := -1
	for _, h := range order {
		i := strings.Index(got, h)
		if i <= last {
			t.Errorf("%q at %d, after %d", h, i, last)
		}
		last = i
	}
	for _, want := range []string{
		"### Node { #node }\n\nThe node's identity.\n\n`apiVersion: chalkos.dev/v1alpha1`\n\nA node's config holds at most one. It has 2 [change rules](builtins.md#rules-node).\n\n| Field | Type | Default | Description |\n| --- | --- | --- | --- |\n",
		"| `spec.hostname` | string | required | Host name set at boot. |\n",
		"| `spec.type` | one of `controlplane`, `worker` or null | `null` | What the node is in its cluster. |\n",
		"### Volume { #volume }\n\nA partition for the node's data.\n\n`apiVersion: storage.chalkos.dev/v1alpha1`\n\nA node's config may hold several, each with a name of its own. No two documents share `size` and `source` in lower case.\n\n| Field |",
		// An object with a description keeps its row; one that only groups its fields has none.
		"| `spec.disk` | object | — | The disk the volume is on. |\n| `spec.disk.path` | string | — | Path below /dev, as &lt;path>. |\n| `spec.encryption.mode` | one of `tpm2`, `none` | `\"tpm2\"` | Encryption of the volume. |\n| `spec.extra` |",
		"| `spec.labels` | map of string | `{}` | Labels \\| with a pipe. |\n",
		"| `spec.password` | secret reference or null | `null` |  |\n",
		"| `spec.extra` | object, any fields | — | Any fields, as <code>a&#124;b</code>. |\n| `spec.labels` |",
		"| `spec.mode` | `l2` | `\"l2\"` |  |\n| `spec.password` |",
		// A list's bound and a field's uniqueness declarations end its description, a sentence each.
		"| `spec.size` | integer from 1 to 100 | — | Unique among the Volume documents. |\n| `spec.source` | name of a Volume, or `none` | — |  |\n",
		"| `spec.taints` | list of object | — | Holds 8 items at most. Each item is unique within the list by `key`. |\n| `spec.taints[].effect` | one of `NoSchedule`, `NoExecute` | — |  |\n| `spec.taints[].key` | string | required |  |\n",
		"| `spec.zones` | list of string or null | — | Each item is unique within the list, compared as addresses. Each item is unique among the Volume documents. |\n",
		"### Link { #link }\n\nA systemd .link file.\n\n`apiVersion: networkd.chalkos.dev/v1alpha1`\n\n",
		"| Field | networkd section | Keys |\n| --- | --- | --- |\n| `spec.match` | Match | `macAddress` (MACAddress), `name` (Name) |\n| `spec.sriov` | SR-IOV | `vlanId` (VLANId) |\n",
		"### Cluster { #cluster }\n\nA cluster: the flavor its images carry, its images, the config files its nodes get, where its secrets are and its defaults for runs.",
		"| `spec.images.<name>.source.oci` | string | — |",
		"| `spec.secrets.file.path` | string | required |",
		"| `spec.clusterRef.name` | string | required | Name of the Cluster. |\n",
		"`apiVersion: fleet.chalkos.dev/v1alpha1`\n\n| Field |",
		"| `spec.machines.<name>.address` | string | — | Where chalkctl reaches the node's chalkd: a host or host:port. |\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the page lacks:\n%s", want)
		}
	}
	if strings.Contains(got, "| `spec.encryption` |") {
		t.Errorf("the page lists an object that only groups its fields:\n%s", got)
	}
	if strings.Contains(got, "see below") || strings.Contains(got, "| none |") {
		t.Errorf("the page writes a missing default other than as —:\n%s", got)
	}
	if strings.Contains(got, "### Fleet") {
		t.Errorf("the page documents the Fleet kind, which is gone:\n%s", got)
	}
	if files := got[strings.Index(got, "### Cluster"):]; strings.Contains(files, "A node's config") {
		t.Errorf("the section of fleet documents counts them as a node's config:\n%s", files)
	}
	if volume := got[strings.Index(got, "### Volume"):strings.Index(got, "## Fleet documents and lab files")]; strings.Contains(volume, "change rule") {
		t.Errorf("the Volume's section names rules it has none of:\n%s", volume)
	}
}

// fieldSchema compiles a kind whose spec has the field x of the JSON schema field, and returns
// x's node.
func fieldSchema(t *testing.T, field string) *jsonschema.Schema {
	t.Helper()
	s, err := schema.LoadFiles(map[string][]byte{"a.example.org_v1_A.json": []byte(`{
		"x-chalkos-kind": {"group": "a.example.org", "version": "v1", "kind": "A"},
		"properties": {"spec": {"properties": {"x": ` + field + `}}}}`)})
	if err != nil {
		t.Fatal(err)
	}
	var x *jsonschema.Schema
	s.WalkSchema("a.example.org/v1", "A", func(n schema.Node) bool {
		if n.Path == "spec.x" && x == nil {
			x = n.Schema
		}
		return true
	})
	return x
}

// A string of a format the kinds' schemas assert is named by what it holds; another format reads
// as a string.
func TestTypeOfFormats(t *testing.T) {
	for _, c := range []struct {
		schema string
		want   string
	}{
		{`{"type": "string", "format": "ip"}`, "IP address"},
		{`{"type": "string", "format": "cidr"}`, "address range"},
		{`{"type": "array", "items": {"type": "string", "format": "cidr"}}`, "list of address range"},
		{`{"anyOf": [{"type": "integer", "minimum": 1, "maximum": 65535}, {"type": "string", "format": "port-range"}]}`, "integer from 1 to 65535 or range of ports"},
		{`{"anyOf": [{"type": "string", "format": "ip"}, {"type": "null"}]}`, "IP address or null"},
		{`{"type": "string", "format": "email"}`, "string"},
	} {
		if got := typeOf(schema.KeywordsOf(fieldSchema(t, c.schema)), fieldSchema(t, c.schema)); got != c.want {
			t.Errorf("typeOf(%s) = %q, want %q", c.schema, got, c.want)
		}
	}
}

// A reference's type names its kind after a or an, as the kind's name is read, and the names it
// reserves.
func TestRefType(t *testing.T) {
	for _, c := range []struct {
		ref  schema.Ref
		want string
	}{
		{schema.Ref{Kind: "VRF", Reserved: []string{"default"}}, "name of a VRF, or `default`"},
		{schema.Ref{Kind: "AddressSet"}, "name of an AddressSet"},
	} {
		if got := refType(&c.ref); got != c.want {
			t.Errorf("refType(%v) = %q, want %q", c.ref, got, c.want)
		}
	}
}

func TestWriteKindsRefusesASchemaWithoutItsKind(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x.json"), []byte(`{"type": "object"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	err := writeKinds(filepath.Join(t.TempDir(), "kinds.md"), dir, nil)
	if err == nil || !strings.Contains(err.Error(), "x.json: has no x-chalkos-kind") {
		t.Errorf("error %v, want one naming x.json", err)
	}
}

func TestWriteKindsRefusesAKindWithoutADescription(t *testing.T) {
	dir := t.TempDir()
	schema := `{"x-chalkos-kind": {"group": "a.example.org", "version": "v1", "kind": "Rack"}}`
	if err := os.WriteFile(filepath.Join(dir, "a.example.org_v1_Rack.json"), []byte(schema), 0o644); err != nil {
		t.Fatal(err)
	}
	err := writeKinds(filepath.Join(t.TempDir(), "kinds.md"), dir, nil)
	if err == nil || !strings.Contains(err.Error(), "a.example.org_v1_Rack.json: the kind Rack has no description") {
		t.Errorf("error %v, want one naming the schema without a description", err)
	}
}

// Kinds of one name in two groups take their groups' first labels in their anchors and their
// rules' links; kinds of one name in groups of one first label still share an anchor.
func TestWriteKindsAnchorsASharedNameByGroup(t *testing.T) {
	write := func(t *testing.T, groups ...string) (string, error) {
		dir := t.TempDir()
		for _, group := range groups {
			schema := `{"description": "A rack.", "x-chalkos-kind": {"group": "` + group + `", "version": "v1", "kind": "Rack"}}`
			if err := os.WriteFile(filepath.Join(dir, group+"_v1_Rack.json"), []byte(schema), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		page := filepath.Join(t.TempDir(), "kinds.md")
		err := writeKinds(page, dir, nil)
		data, _ := os.ReadFile(page)
		return string(data), err
	}
	got, err := write(t, "a.example.org", "b.example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### Rack { #rack-a }", "### Rack { #rack-b }"} {
		if !strings.Contains(got, want) {
			t.Errorf("the page lacks %q:\n%s", want, got)
		}
	}
	if _, err := write(t, "a.example.org", "a.example.net"); err == nil || !strings.Contains(err.Error(), "#rack-a") {
		t.Errorf("error %v, want one naming the anchor #rack-a", err)
	}
}

// Every format pkg/schema asserts has a name for the strings it checks.
func TestFormatNames(t *testing.T) {
	for _, f := range schema.FormatNames() {
		if formatNames[f] == "" {
			t.Errorf("format %q has no name in formatNames", f)
		}
	}
}

// A withheld kind's section says that no service reads its documents.
func TestWriteKindWithheld(t *testing.T) {
	s, err := schema.LoadFiles(map[string][]byte{"bundle.example.org_v1_Bundle.json": []byte(`{
		"description": "Objects.",
		"x-chalkos-kind": {"group": "bundle.example.org", "version": "v1", "kind": "Bundle", "multiple": true, "withheld": true}}`)})
	if err != nil {
		t.Fatal(err)
	}
	kinds, err := kindSchemas(s, "")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	writeKind(&b, kinds[0])
	if want := "A node's config may hold several, each with a name of its own. The kind is [withheld](../how-it-works/node/config.md#withheld-kinds-stay-out-of-run): no service reads its documents, and chalkcfg prints none."; !strings.Contains(b.String(), want) {
		t.Errorf("section = %q, want it to hold %q", b.String(), want)
	}
}
