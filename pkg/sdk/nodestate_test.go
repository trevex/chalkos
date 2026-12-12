package sdk_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/constants"
	"github.com/chalkos-dev/chalkos/pkg/fencefile"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/nodeconfig"
	"github.com/chalkos-dev/chalkos/pkg/schema/schematest"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// The state NodeState writes is an installed node's, as chalkd reads it at its start: its node
// certificate and CAs load, the slot of its image holds the config, STATE records the storage
// section and starts with the fence, and the installed marker is there. A second state in the same
// directory is refused.
func TestNodeState(t *testing.T) {
	secrets := generateSecrets(t)
	c, err := sdk.SchemaContract(nil, schematest.Files(t, schematest.Builtin, schematest.Networkd), nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Platform = constants.ContainerPlatform
	docs := parseDocuments(t, "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {path: /dev/null}, encryption: {mode: none, fallback: none}}\n", w1Network)
	d, err := sdk.Check(context.Background(), c, "w1", docs)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	root := bytes.Repeat([]byte{0xab}, 32)
	r := sdk.InstallRequest{Node: "w1", Documents: docs, Secrets: secrets}
	fence := &fencefile.Record{Cluster: "lab", Generation: 7, Executor: "chalkctl/test@host#0000", Accepted: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)}
	s := sdk.NodeStateDir{Path: dir, RootHash: root, Fence: fence}
	if err := sdk.NodeState(s, r, c, d); err != nil {
		t.Fatal(err)
	}
	if installed, err := installstate.Installed(dir); err != nil || !installed {
		t.Fatalf("Installed = %v, %v", installed, err)
	}
	if _, err := chalkd.LoadNodeCertificate(filepath.Join(dir, "chalkd")); err != nil {
		t.Errorf("chalkd does not load the node certificate: %v", err)
	}
	cmdline := filepath.Join(t.TempDir(), "cmdline")
	if err := os.WriteFile(cmdline, []byte("usrhash="+hex.EncodeToString(root)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	slotDir, err := nodeconfig.Loader{Slots: filepath.Join(dir, "config"), Cmdline: cmdline}.Slot()
	if err != nil {
		t.Fatal(err)
	}
	if stored, found, err := slot.Read(slotDir); err != nil || !found || stored.Version != d.Version {
		t.Errorf("the running image's slot holds %+v, %v, %v", stored, found, err)
	}
	if section, err := storage.ReadSection(storage.SectionFile(dir)); err != nil || section.Encryption != storage.EncryptionNone {
		t.Errorf("the recorded section is %+v, %v", section, err)
	}
	if got, err := fencefile.Read(dir); err != nil || got == nil || *got != *fence {
		t.Errorf("STATE's fence is %+v, %v", got, err)
	}
	if err := sdk.NodeState(s, r, c, d); err == nil || !strings.Contains(err.Error(), "is not empty") {
		t.Errorf("a second state = %v", err)
	}
}

// A container node has no disk to encrypt: NodeState refuses a SystemDisk that encrypts and
// writes nothing.
func TestNodeStateRefusesEncryption(t *testing.T) {
	c, err := sdk.SchemaContract(nil, schematest.Files(t, schematest.Builtin, schematest.Networkd), nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Platform = constants.ContainerPlatform
	docs := parseDocuments(t, "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {path: /dev/null}, encryption: {mode: tpm2, fallback: recovery-key}}\n", w1Network)
	d, err := sdk.Check(context.Background(), c, "w1", docs)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	r := sdk.InstallRequest{Node: "w1", Documents: docs, Secrets: generateSecrets(t)}
	err = sdk.NodeState(sdk.NodeStateDir{Path: dir, RootHash: bytes.Repeat([]byte{0xab}, 32)}, r, c, d)
	if err == nil || !strings.Contains(err.Error(), "encryption mode none and fallback none") {
		t.Errorf("NodeState = %v", err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("NodeState made the directory")
	}
}
