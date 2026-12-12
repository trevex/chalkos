package installstate_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/trustlists"
)

// An install's files: the node's key readable by root alone in a directory of root's, the CAs and
// trust world-readable, the config slot of the image whose root hash it names, and the marker last.
func TestWriteIdentityAndMark(t *testing.T) {
	dir := t.TempDir()
	if installed, err := installstate.Installed(dir); err != nil || installed {
		t.Fatalf("Installed of an empty STATE = %v, %v", installed, err)
	}
	root := []byte{0xab, 0xcd}
	stored := slot.Stored{Version: "v1", Identity: []byte(`{"hostname":"n1"}`)}
	f := installstate.Files{NodeFile: []byte("node"), CA: []byte("ca"), Trust: []byte("{}\n"), Config: stored}
	if err := installstate.WriteIdentity(dir, f, root); err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]fs.FileMode{
		"chalkd":            fs.ModeDir | 0o700,
		"chalkd/node.pem":   0o600,
		"chalkd/ca.crt":     0o644,
		"chalkd/trust.json": 0o644,
	} {
		fi, err := os.Stat(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode() != mode {
			t.Errorf("%s has mode %v, want %v", path, fi.Mode(), mode)
		}
	}
	got, found, err := slot.Read(slot.Dir(filepath.Join(dir, "config"), root))
	if err != nil || !found || got.Version != "v1" {
		t.Fatalf("the slot holds %+v, %v, %v", got, found, err)
	}
	if err := installstate.MarkInstalled(dir, time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if installed, err := installstate.Installed(dir); err != nil || !installed {
		t.Fatalf("Installed after MarkInstalled = %v, %v", installed, err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "installed")); string(data) != "2026-12-12T00:00:00Z\n" {
		t.Errorf("the marker holds %q", data)
	}
}

// A trust file names the bundle's cluster, node issuers, generation and lists, as trustlists reads it.
func TestTrustJSON(t *testing.T) {
	b := &nodev1.TrustBundle{Cluster: "lab", NodeIssuer: []byte("issuer"), Generation: 3,
		Revocations: &nodev1.SignedList{Version: 2, List: []byte("[]"), Signature: []byte("sig")}}
	want := trustlists.File{Cluster: "lab", NodeIssuer: "issuer", Generation: 3,
		Revocations: &trustlists.SignedList{Version: 2, List: []byte("[]"), Signature: []byte("sig")}}
	if got := installstate.Trust(b); !reflect.DeepEqual(got, want) {
		t.Errorf("Trust = %+v, want %+v", got, want)
	}
	data, err := installstate.TrustJSON(b)
	if err != nil || data[len(data)-1] != '\n' {
		t.Fatalf("TrustJSON = %q, %v", data, err)
	}
	var got trustlists.File
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("TrustJSON reads back as %+v, want %+v", got, want)
	}
}

// NodeFile refuses a certificate the CA did not issue through a node issuer.
func TestNodeFileRefusesAStrangeChain(t *testing.T) {
	ca, err := pki.NewClusterCA("lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installstate.NodeFile([]byte(ca.Certificate), []byte(ca.Key), []byte(ca.Certificate)); err == nil {
		t.Error("NodeFile took the cluster CA as a node certificate")
	}
}
