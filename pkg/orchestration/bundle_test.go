package orchestration

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	orch, hooks := descriptorJSON(t), tableOf(t, acmeHandlers())
	b, err := Load(orch, hooks)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(append(append([]byte{}, orch...), hooks...))
	if b.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Errorf("digest %s", b.Digest)
	}
	if b.Descriptor.Flavor != "acmedb" || b.Hooks.Flavor != "acmedb" {
		t.Errorf("bundle %+v", b)
	}

	b, err = Load(nil, hooks)
	if err != nil || b.Descriptor != nil || b.Hooks == nil {
		t.Errorf("hooks alone: %+v %v", b, err)
	}
	if b, err := Load(nil, nil); b != nil || err != nil {
		t.Errorf("neither: %+v %v", b, err)
	}
	if _, err := Load(orch, nil); err == nil || !strings.Contains(err.Error(), "orchestration.json comes without hooks.json") {
		t.Errorf("descriptor alone: %v", err)
	}
	if Digest(nil, nil) != "" {
		t.Error("an empty bundle has a digest")
	}
}
