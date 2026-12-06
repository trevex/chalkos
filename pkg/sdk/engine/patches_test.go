package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// A merge patch follows RFC 7386: null deletes, objects merge, anything else replaces.
func TestMergePatch(t *testing.T) {
	for _, tc := range []struct{ dst, patch, want string }{
		{`{"a": 1}`, `{"a": 2}`, `{"a":2}`},
		{`{"a": 1, "b": 2}`, `{"a": null}`, `{"b":2}`},
		{`{"a": {"b": 1, "c": 2}}`, `{"a": {"b": 3, "d": 4}}`, `{"a":{"b":3,"c":2,"d":4}}`},
		{`{"a": [1, 2]}`, `{"a": [3]}`, `{"a":[3]}`},
		{`{"a": 1}`, `{"a": {"b": null, "c": 1}}`, `{"a":{"c":1}}`},
		{`{"a": {"b": 1}}`, `{"a": "x"}`, `{"a":"x"}`},
		{`{}`, `{"a": {"b": {"c": null}}}`, `{"a":{"b":{}}}`},
	} {
		var dst, patch map[string]any
		if err := json.Unmarshal([]byte(tc.dst), &dst); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(tc.patch), &patch); err != nil {
			t.Fatal(err)
		}
		before, _ := json.Marshal(dst)
		got, _ := json.Marshal(mergePatch(dst, patch))
		if string(got) != tc.want {
			t.Errorf("mergePatch(%s, %s) = %s, want %s", tc.dst, tc.patch, got, tc.want)
		}
		if after, _ := json.Marshal(dst); string(after) != string(before) {
			t.Errorf("mergePatch changed its dst: %s", after)
		}
	}
}

func docs(t *testing.T, text string) []config.Document {
	t.Helper()
	d, err := config.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const (
	runningDocs = `apiVersion: k.dev/v1
kind: Cluster
metadata: {name: default}
spec: {images: {api: v1, proxy: p1}}
---
apiVersion: k.dev/v1
kind: Network
metadata: {name: lan}
spec: {mtu: 1500}
---
apiVersion: k.dev/v1
kind: Old
metadata: {name: gone}
spec: {}
---
apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: token}
spec: {data: {token: hidden}}
`
	desiredDocs = `apiVersion: k.dev/v1
kind: Cluster
metadata: {name: default}
spec: {images: {api: v2, proxy: p2}}
---
apiVersion: k.dev/v1
kind: Network
metadata: {name: lan}
spec: {mtu: 9000}
---
apiVersion: k.dev/v1
kind: Added
metadata: {name: new}
spec: {}
---
apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: token}
spec: {data: {token: s3cr3t}}
`
)

// A stage's intermediate config is the node's running documents with the patches merged in, but
// the documents whose values the running ones hide come from the desired documents.
func TestIntermediateDocuments(t *testing.T) {
	running := config.Redact(docs(t, runningDocs))
	patches := []orchestration.StagePatch{{Kind: "Cluster", Name: "default", Patch: map[string]any{"spec": map[string]any{"images": map[string]any{"api": "v2"}}}}}
	got, err := IntermediateDocuments(running, docs(t, desiredDocs), patches)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range got {
		data, _ := json.Marshal(d.Object["spec"])
		out = append(out, d.Kind+"/"+d.Name+" "+string(data))
	}
	want := []string{
		`Cluster/default {"images":{"api":"v2","proxy":"p1"}}`,
		`Network/lan {"mtu":1500}`,
		`Old/gone {}`,
		`Secret/token {"data":{"token":"s3cr3t"}}`,
	}
	if strings.Join(out, "\n") != strings.Join(want, "\n") {
		t.Errorf("documents\n%s\nwant\n%s", strings.Join(out, "\n"), strings.Join(want, "\n"))
	}
}

// A patch of a document the node does not run, or of one whose values the running one hides, is
// refused.
func TestIntermediateDocumentsRefuses(t *testing.T) {
	running := config.Redact(docs(t, runningDocs))
	for _, tc := range []struct {
		patch orchestration.StagePatch
		err   string
	}{
		{orchestration.StagePatch{Kind: "Cluster", Name: "other", Patch: map[string]any{}}, "a patch of Cluster other, which the node does not run"},
		{orchestration.StagePatch{Kind: "Secret", Name: "token", Patch: map[string]any{}}, "a patch of Secret token, whose values the node does not show"},
	} {
		if _, err := IntermediateDocuments(running, docs(t, desiredDocs), []orchestration.StagePatch{tc.patch}); err == nil || err.Error() != tc.err {
			t.Errorf("err = %v, want %s", err, tc.err)
		}
	}
}
