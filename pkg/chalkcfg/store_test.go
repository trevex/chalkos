package chalkcfg

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
)

// writeFile writes data to path, creating its directories.
func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// testNode is a node's config directory and its image's schemas, laid out as chalkd and the image
// lay them out. The node has two Peers, backup with neighbors, and a Rack. The image also declares
// Site, of which the node has no document, Secret and Bundle, which it withholds.
func testNode(t *testing.T) store {
	t.Helper()
	dir := t.TempDir()
	s := store{run: dir, schemas: filepath.Join(dir, "schemas")}
	cfg := filepath.Join(dir, "config")
	for _, name := range []string{
		"bgp.example.org_v1alpha1_Peer.json",
		"rack.example.org_v1alpha1_Rack.json",
		"site.example.org_v1alpha1_Site.json",
		"chalkos.dev_v1alpha1_Secret.json",
	} {
		writeFile(t, filepath.Join(s.schemas, name), "{}\n")
	}
	writeFile(t, filepath.Join(s.schemas, "bundle.example.org_v1alpha1_Bundle.json"),
		`{"x-chalkos-kind":{"group":"bundle.example.org","version":"v1alpha1","kind":"Bundle","multiple":true,"withheld":true}}`+"\n")
	// A Bundle file below /run: chalkcfg never prints one, wherever it came from.
	writeFile(t, filepath.Join(cfg, "bundle.example.org", "Bundle", "manifests.json"),
		`{"apiVersion":"bundle.example.org/v1alpha1","kind":"Bundle","metadata":{"name":"manifests"},"spec":{"objects":[]}}`+"\n")
	writeFile(t, filepath.Join(cfg, "rack.example.org", "Rack", "rack.json"),
		`{"apiVersion":"rack.example.org/v1alpha1","kind":"Rack","metadata":{"name":"rack"},"spec":{"location":"rack-a/u12"}}`+"\n")
	writeFile(t, filepath.Join(cfg, "bgp.example.org", "Peer", "uplink.json"),
		`{"apiVersion":"bgp.example.org/v1alpha1","kind":"Peer","metadata":{"name":"uplink"},"spec":{"asn":4200000001,"port":179,"tags":["a","b"],"labels":{"zone-a":"z1"}}}`+"\n")
	writeFile(t, filepath.Join(cfg, "bgp.example.org", "Peer", "backup.json"),
		`{"apiVersion":"bgp.example.org/v1alpha1","kind":"Peer","metadata":{"name":"backup"},"spec":{"asn":4200000002,"port":1790,"tags":[],"labels":{},"neighbors":[{"ip":"10.0.0.1","asn":65001},{"ip":"10.0.0.2","asn":65002}]}}`+"\n")
	return s
}

// documents reads s and returns its documents of a kind, as get does.
func documents(t *testing.T, s store, kind, name string) ([]config.Document, error) {
	t.Helper()
	n, err := s.read()
	if err != nil {
		t.Fatal(err)
	}
	return n.documents(kind, name)
}

func TestKinds(t *testing.T) {
	n, err := testNode(t).read()
	if err != nil {
		t.Fatal(err)
	}
	kinds := n.kinds
	want := map[string]kindInfo{
		"Peer":   {groups: []string{"bgp.example.org"}, documents: 2},
		"Rack":   {groups: []string{"rack.example.org"}, documents: 1},
		"Site":   {groups: []string{"site.example.org"}, documents: 0},
		"Secret": {groups: []string{"chalkos.dev"}, documents: 0},
		"Bundle": {groups: []string{"bundle.example.org"}, documents: 0, withheld: true},
	}
	got := map[string]kindInfo{}
	for k, v := range kinds {
		got[k] = *v
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("kinds = %+v, want %+v", got, want)
	}
}

func TestKindInTwoGroups(t *testing.T) {
	s := testNode(t)
	writeFile(t, filepath.Join(s.run, "config", "other.example.org", "Rack", "x.json"),
		`{"apiVersion":"other.example.org/v1alpha1","kind":"Rack","metadata":{"name":"x"}}`+"\n")
	_, err := documents(t, s, "Rack", "")
	if err == nil || !strings.Contains(err.Error(), "the kind Rack is in more than one group (other.example.org, rack.example.org)") {
		t.Errorf("err = %v", err)
	}
}

// Without schemas, chalkcfg knows the kinds that have documents.
func TestWithoutSchemas(t *testing.T) {
	s := testNode(t)
	s.schemas = filepath.Join(t.TempDir(), "none")
	if docs, err := documents(t, s, "Rack", "rack"); err != nil || len(docs) != 1 {
		t.Errorf("Rack rack = %v, %v", docs, err)
	}
	if _, err := documents(t, s, "Site", ""); err == nil || !strings.Contains(err.Error(), "declares no kind Site") {
		t.Errorf("Site: err = %v", err)
	}
}

// A node without config has no /run/chalkos/config.
func TestWithoutConfig(t *testing.T) {
	s := testNode(t)
	s.run = filepath.Join(t.TempDir(), "none")
	if docs, err := documents(t, s, "Rack", ""); err != nil || len(docs) != 0 {
		t.Errorf("Rack = %v, %v; want no documents", docs, err)
	}
}

// In a unit granted Bundle, chalkcfg reads its documents from the unit's credentials, never from
// /run.
func TestGrantedWithheldKind(t *testing.T) {
	s := testNode(t)
	s.credentials = t.TempDir()
	writeFile(t, filepath.Join(s.credentials, "document_Bundle.addons.json"),
		`{"apiVersion":"bundle.example.org/v1alpha1","kind":"Bundle","metadata":{"name":"addons"},"spec":{"objects":[{"apiVersion":"v1","kind":"Secret","metadata":{"name":"s"},"data":{"k":"dg=="}}]}}`+"\n")
	docs, err := documents(t, s, "Bundle", "")
	if err != nil || len(docs) != 1 || docs[0].Name != "addons" {
		t.Errorf("Bundle = %v, %v; want addons alone", docs, err)
	}
	if _, err := documents(t, testNode(t), "Bundle", ""); err == nil || !strings.Contains(err.Error(), "printed only in a unit granted the kind") {
		t.Errorf("outside a granted unit: %v", err)
	}
}
