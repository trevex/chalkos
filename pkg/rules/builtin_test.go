package rules

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/schema/schematest"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// The built-in kinds' rules reach their schemas and compile: the storage kinds', Registry's and
// Endpoint's.
func TestBuiltinRulesCompile(t *testing.T) {
	set := builtinRules(t)
	count := map[string]int{}
	for _, p := range set.Programs {
		count[p.Kind.APIVersion+" "+p.Kind.Kind]++
	}
	for kind, want := range map[string]int{
		"storage.chalkos.dev/v1alpha1 Volume":     8,
		"storage.chalkos.dev/v1alpha1 SystemDisk": 1,
		"oci.chalkos.dev/v1alpha1 Registry":       2,
		"chalkos.dev/v1alpha1 Endpoint":           1,
	} {
		if count[kind] != want {
			t.Errorf("%s has %d rules, want %d", kind, count[kind], want)
		}
	}
}

// The Registry rules refuse a user without a password or a password without a user, and a ca
// that is neither cluster nor PEM certificates.
func TestRegistryRules(t *testing.T) {
	set := builtinRules(t)
	// The rules see documents with their defaults filled in: these leave out none of the fields
	// a rule reads.
	registry := func(name, spec string) config.Document {
		return builtinDoc(t, config.OCIAPI, "Registry", name, spec)
	}
	for _, tc := range []struct {
		name string
		docs []config.Document
		want []string
	}{
		{"one per host", []config.Document{
			registry("a", `{"host": "ghcr.io", "username": "u", "password": {"secretRef": {"name": "s", "key": "k"}}, "ca": null}`),
			registry("b", `{"host": "quay.io", "username": null, "password": null, "ca": null}`)}, nil},
		{"a user alone", []config.Document{registry("a", `{"host": "ghcr.io", "username": "u", "password": null, "ca": null}`)},
			[]string{"Registry a: give username and password together, or neither to pull anonymously"}},
		{"a CA of the cluster or PEM", []config.Document{
			registry("a", `{"host": "[fd00::11]:5000", "username": null, "password": null, "ca": "cluster", "clientCertificate": "cluster"}`),
			registry("b", `{"host": "lab.example:5000", "username": null, "password": null, "ca": "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"}`)}, nil},
		{"a misspelt CA", []config.Document{registry("a", `{"host": "ghcr.io", "username": null, "password": null, "ca": "clustre"}`)},
			[]string{"Registry a: ca is clustre; give cluster, or the PEM certificates that verify the host"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantFailures(t, set, Input{Documents: config.Redact(tc.docs), Node: "n1"}, tc.want)
		})
	}
}

// An Endpoint's host is a DNS name: dotted digits, which its pattern lets through, are refused,
// as they belong in its addresses.
func TestEndpointHostRule(t *testing.T) {
	set := builtinRules(t)
	endpoint := func(name, host string) config.Document {
		return builtinDoc(t, config.CoreAPI, "Endpoint", name, `{"host": `+host+`, "addresses": ["192.168.1.10"], "ports": []}`)
	}
	for _, tc := range []struct {
		name string
		docs []config.Document
		want []string
	}{
		{"a name", []config.Document{endpoint("api", `"api.lab.example.com"`)}, nil},
		{"no host", []config.Document{endpoint("api", "null")}, nil},
		{"an address", []config.Document{endpoint("api", `"192.168.1.10"`), endpoint("web", `"web.example.com"`)},
			[]string{"Endpoint api: host 192.168.1.10 is an address; list it in spec.addresses"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantFailures(t, set, Input{Documents: config.Redact(tc.docs), Node: "n1"}, tc.want)
		})
	}
}

func TestOf(t *testing.T) {
	set := builtinRules(t)
	storage := set.Of("storage.chalkos.dev/v1alpha1")
	if len(storage.Programs) != 9 {
		t.Errorf("the storage kinds have %d rules, want 9", len(storage.Programs))
	}
	for _, p := range storage.Programs {
		if p.Kind.Kind != "Volume" && p.Kind.Kind != "SystemDisk" {
			t.Errorf("Of kept a rule of %s", p.Kind.Kind)
		}
	}
}

// storageConfig is a node's config with the SystemDisk and Volume specs given, as JSON. The
// storage rules name the node by node.name.
func storageConfig(t *testing.T, systemDisk string, volumes map[string]string) []config.Document {
	t.Helper()
	docs := []config.Document{
		builtinDoc(t, config.StorageAPI, "SystemDisk", "system", systemDisk),
	}
	for name, spec := range volumes {
		docs = append(docs, builtinDoc(t, config.StorageAPI, "Volume", name, spec))
	}
	return docs
}

// builtinRules compiles the built-in kinds' rules.
func builtinRules(t *testing.T) *Set {
	t.Helper()
	set, err := Compile(schematest.Load(t, schematest.Builtin))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// storageFacts are the facts of a node whose disk data is pinned and plugged in, whose recorded
// section has the volumes given, and which was sent a fallback secret that matches.
type storageFacts map[string]any

func (f storageFacts) Fact(name string) (any, error) { return f[name], nil }

const (
	systemDisk = `{"disk": {"path": "/dev/vda"}, "encryption": {"mode": "tpm2", "fallback": "recovery-key"}, "var": {"size": "2G", "encryption": {"mode": null}}}`
	dataVolume = `{"disk": {"serial": "d"}, "size": "1G", "format": "xfs", "mountPoint": "/var/lib/data", "encryption": {"mode": null}}`
)

func recordedOf(volumes map[string]map[string]any) map[string]any {
	vs := map[string]any{"var": map[string]any{"disk": "system", "label": "var", "format": "ext4", "mountPoint": "/var", "encryption": "tpm2", "size": "2G"}}
	for name, v := range volumes {
		vs[name] = v
	}
	return map[string]any{"volumes": vs, "fallback": "recovery-key", "encryption": "tpm2"}
}

// The storage kinds' rules take a reset for what chalkctl storage reset recreates, a reinstall
// for VAR, a removed volume and one that moves to another disk, and refuse a missing fallback
// secret; a larger volume, a moved mount point and a new volume pass.
func TestStorageRules(t *testing.T) {
	set := builtinRules(t)
	data := map[string]any{"disk": "data", "label": "data", "format": "xfs", "mountPoint": "/var/lib/data", "encryption": "tpm2", "size": "1G"}
	with := func(changes map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range data {
			out[k] = v
		}
		for k, v := range changes {
			out[k] = v
		}
		return out
	}
	edit := func(spec string, key, value string) string {
		var m map[string]any
		if err := json.Unmarshal([]byte(spec), &m); err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal([]byte(value), &v); err != nil {
			t.Fatal(err)
		}
		m[key] = v
		out, _ := json.Marshal(m)
		return string(out)
	}
	for _, tc := range []struct {
		name       string
		systemDisk string
		volumes    map[string]string
		recorded   map[string]any
		fallback   map[string]any
		unplugged  bool
		// presentError is why the node cannot tell whether the disk is plugged in.
		presentError string
		want         []string
		takes        schema.Takes
		reason       reason.Reason
	}{
		{name: "unchanged", volumes: map[string]string{"data": dataVolume}},
		{name: "a new volume", volumes: map[string]string{"data": dataVolume, "extra": `{"disk": null, "size": "1G", "format": "ext4", "mountPoint": null, "encryption": {"mode": null}}`}},
		{name: "larger", volumes: map[string]string{"data": edit(dataVolume, "size", `"2G"`)}},
		{name: "filling its disk", volumes: map[string]string{"data": edit(dataVolume, "size", "null")}},
		{name: "the same size written differently", volumes: map[string]string{"data": edit(dataVolume, "size", `"1024M"`)}},
		// A size of the same bytes is no change, so a missing disk does not matter.
		{name: "the same size written differently on an unplugged disk", volumes: map[string]string{"data": edit(dataVolume, "size", `"1024M"`)}, unplugged: true},
		{name: "a larger size on an unplugged disk", volumes: map[string]string{"data": edit(dataVolume, "size", `"2G"`)}, unplugged: true, takes: schema.Refuse,
			want: []string{`Volume data: its disk data (serial "d") is not plugged in; plug it in`}},
		{name: "a larger size on a disk the node cannot tell is plugged in", volumes: map[string]string{"data": edit(dataVolume, "size", `"2G"`)}, unplugged: true, presentError: "two disks have its identity", takes: schema.Refuse,
			want: []string{"Volume data: the node cannot find its disk data: two disks have its identity; try again once it can"}},
		{name: "mounted elsewhere", volumes: map[string]string{"data": edit(dataVolume, "mountPoint", `"/srv/data"`)}},
		{name: "smaller", volumes: map[string]string{"data": edit(dataVolume, "size", `"512M"`)}, takes: schema.Reset,
			want: []string{"Volume data: smaller: 512M instead of 1G; reset it with chalkctl storage reset n1 data"}},
		{name: "another format", volumes: map[string]string{"data": edit(dataVolume, "format", `"ext4"`)}, takes: schema.Reset,
			want: []string{"Volume data: format ext4 instead of xfs; reset it with chalkctl storage reset n1 data"}},
		{name: "raw instead of formatted", volumes: map[string]string{"data": edit(edit(dataVolume, "format", `"raw"`), "mountPoint", "null")}, takes: schema.Reset,
			want: []string{"Volume data: format raw instead of xfs; reset it with chalkctl storage reset n1 data"}},
		{name: "raw as recorded", volumes: map[string]string{"data": edit(edit(dataVolume, "format", `"raw"`), "mountPoint", "null")}, recorded: recordedOf(map[string]map[string]any{"data": with(map[string]any{"format": "", "mountPoint": ""})})},
		{name: "formatted instead of raw", volumes: map[string]string{"data": dataVolume}, recorded: recordedOf(map[string]map[string]any{"data": with(map[string]any{"format": ""})}), takes: schema.Reset,
			want: []string{"Volume data: format xfs instead of raw; reset it with chalkctl storage reset n1 data"}},
		{name: "another encryption", volumes: map[string]string{"data": edit(dataVolume, "encryption", `{"mode": "none"}`)}, takes: schema.Reset,
			want: []string{"Volume data: encryption none instead of tpm2; reset it with chalkctl storage reset n1 data"}},
		{name: "a fixed size where it filled its disk", volumes: map[string]string{"data": dataVolume}, recorded: recordedOf(map[string]map[string]any{"data": with(map[string]any{"size": ""})}), takes: schema.Reset,
			want: []string{"Volume data: size 1G instead of filling its disk; reset it with chalkctl storage reset n1 data"}},
		// A growth is no part of what a reset recreates the volume for.
		{name: "larger and of another encryption", volumes: map[string]string{"data": edit(edit(dataVolume, "size", `"2G"`), "encryption", `{"mode": "none"}`)}, takes: schema.Reset,
			want: []string{"Volume data: encryption none instead of tpm2; reset it with chalkctl storage reset n1 data"}},
		{name: "on another disk", volumes: map[string]string{"data": edit(dataVolume, "disk", "null")}, takes: schema.Reinstall,
			want: []string{"Volume data: disk system instead of data; only a reinstall of n1 carries it out"}},
		{name: "removed", takes: schema.Reinstall, want: []string{"Volume data: the config removes it; only a reinstall of n1 removes a volume"}},
		{name: "VAR smaller", systemDisk: edit(systemDisk, "var", `{"size": "1G", "encryption": {"mode": null}}`), volumes: map[string]string{"data": dataVolume}, takes: schema.Reinstall,
			want: []string{"VAR: smaller: 1G instead of 2G; only a reinstall of n1 carries it out"}},
		{name: "VAR larger", systemDisk: edit(systemDisk, "var", `{"size": "3G", "encryption": {"mode": null}}`), volumes: map[string]string{"data": dataVolume}},
		{name: "VAR recorded with another format", volumes: map[string]string{"data": dataVolume}, recorded: func() map[string]any {
			r := recordedOf(map[string]map[string]any{"data": data})
			r["volumes"].(map[string]any)["var"].(map[string]any)["format"] = "xfs"
			return r
		}(), takes: schema.Reinstall, want: []string{"VAR: format ext4 instead of xfs; only a reinstall of n1 carries it out"}},
		// VAR is never raw, so a recorded VAR without a format has none.
		{name: "VAR recorded without a format", volumes: map[string]string{"data": dataVolume}, recorded: func() map[string]any {
			r := recordedOf(map[string]map[string]any{"data": data})
			r["volumes"].(map[string]any)["var"].(map[string]any)["format"] = ""
			return r
		}(), takes: schema.Reinstall, want: []string{"VAR: format ext4 instead of none; only a reinstall of n1 carries it out"}},
		// The volume follows the node's encryption, and VAR too.
		{name: "the node's encryption", systemDisk: edit(systemDisk, "encryption", `{"mode": "none", "fallback": "recovery-key"}`), volumes: map[string]string{"data": dataVolume}, takes: schema.Reinstall,
			want: []string{"VAR: encryption none instead of tpm2; only a reinstall of n1 carries it out", "Volume data: encryption none instead of tpm2; reset it with chalkctl storage reset n1 data"}},
		// chalkd tells this refusal apart by its reason.
		{name: "an encrypted volume without the fallback secret", volumes: map[string]string{"data": dataVolume, "extra": `{"disk": null, "size": "1G", "format": "ext4", "mountPoint": null, "encryption": {"mode": null}}`},
			fallback: map[string]any{"sent": false, "matches": nil},
			want:     []string{"Volume extra is encrypted and the node's fallback is recovery-key, but " + storage.NoFallbackSecret}, takes: schema.Refuse, reason: storage.ReasonNoFallbackSecret},
		{name: "an encrypted volume with a wrong fallback secret", volumes: map[string]string{"data": dataVolume, "extra": `{"disk": null, "size": "1G", "format": "ext4", "mountPoint": null, "encryption": {"mode": null}}`},
			fallback: map[string]any{"sent": true, "matches": false},
			want:     []string{"the fallback secret does not match the node's existing fallback keyslot"}, takes: schema.Refuse},
		{name: "an unencrypted volume without the fallback secret", volumes: map[string]string{"data": dataVolume, "extra": `{"disk": null, "size": "1G", "format": "ext4", "mountPoint": null, "encryption": {"mode": "none"}}`},
			fallback: map[string]any{"sent": false, "matches": nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sd := tc.systemDisk
			if sd == "" {
				sd = systemDisk
			}
			recorded := tc.recorded
			if recorded == nil {
				recorded = recordedOf(map[string]map[string]any{"data": data})
			}
			fallback := tc.fallback
			if fallback == nil {
				fallback = map[string]any{"sent": true, "matches": true}
			}
			facts := storageFacts{
				"recorded": recorded,
				"disks":    map[string]any{"data": map[string]any{"ref": `serial "d"`, "pinned": true, "identity": `serial "d"`, "changed": false, "found": "", "same": false, "error": "", "errorKind": "", "present": !tc.unplugged, "presentError": tc.presentError}},
				"fallback": fallback,
			}
			old := storageConfig(t, systemDisk, map[string]string{"data": dataVolume})
			failures := wantFailures(t, set, Input{Documents: config.Redact(storageConfig(t, sd, tc.volumes)), Old: config.Redact(old), Facts: facts, Node: "n1"}, tc.want)
			if len(failures) > 0 && failures[0].Takes != tc.takes {
				t.Errorf("takes = %s, want %s", failures[0].Takes, tc.takes)
			}
			if len(failures) > 0 && failures[0].Reason != tc.reason {
				t.Errorf("reason = %v, want %v", failures[0].Reason, tc.reason)
			}
			// At an install there is nothing to compare with.
			facts["recorded"] = nil
			wantFailures(t, set, Input{Documents: config.Redact(storageConfig(t, sd, tc.volumes)), Facts: facts, Node: "n1"}, nil)
		})
	}
}

// The storage rules name the node they refuse a change for by node.name.
func TestStorageRulesNameTheNode(t *testing.T) {
	set := builtinRules(t)
	data := map[string]any{"disk": "data", "label": "data", "format": "xfs", "mountPoint": "/var/lib/data", "encryption": "tpm2", "size": "1G"}
	facts := storageFacts{
		"recorded": recordedOf(map[string]map[string]any{"data": data}),
		"disks":    map[string]any{"data": map[string]any{"ref": `serial "d"`, "pinned": true, "identity": `serial "d"`, "changed": false, "found": "", "same": false, "error": "", "errorKind": "", "present": true, "presentError": ""}},
		"fallback": map[string]any{"sent": true, "matches": true},
	}
	old := storageConfig(t, systemDisk, map[string]string{"data": dataVolume})
	smaller := strings.Replace(dataVolume, `"size": "1G"`, `"size": "512M"`, 1)
	for _, tc := range []struct {
		name    string
		volumes map[string]string
		want    string
	}{
		{"reset", map[string]string{"data": smaller}, "Volume data: smaller: 512M instead of 1G; reset it with chalkctl storage reset w1 data"},
		{"reinstall", nil, "Volume data: the config removes it; only a reinstall of w1 removes a volume"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantFailures(t, set, Input{Documents: config.Redact(storageConfig(t, systemDisk, tc.volumes)), Old: config.Redact(old), Facts: facts, Node: "w1"}, []string{tc.want})
		})
	}
}
