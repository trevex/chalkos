package orchestration

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// Bundle is what an image carries for orchestration: its descriptor, nil without one, its hook
// table, and their joint digest, which tells images whose orchestration differs apart.
type Bundle struct {
	Descriptor *Descriptor
	Hooks      *hook.Table
	Digest     string
}

// Load reads an image's orchestration.json and hooks.json; either may be empty. A bundle of
// neither is nil. A descriptor needs a hook table of its flavor.
func Load(orchestration, hooks []byte) (*Bundle, error) {
	if len(orchestration) == 0 && len(hooks) == 0 {
		return nil, nil
	}
	b := &Bundle{Digest: Digest(orchestration, hooks)}
	if len(hooks) > 0 {
		t, err := hook.ParseTable(hooks)
		if err != nil {
			return nil, err
		}
		b.Hooks = t
	}
	if len(orchestration) > 0 {
		d, err := Decode(orchestration)
		if err != nil {
			return nil, err
		}
		if b.Hooks == nil {
			return nil, fmt.Errorf("%s comes without %s", File, hook.TableFile)
		}
		if d.Flavor != b.Hooks.Flavor {
			return nil, fmt.Errorf("%s is of flavor %s, %s of %s", File, d.Flavor, hook.TableFile, b.Hooks.Flavor)
		}
		b.Descriptor = d
	}
	return b, nil
}

// Digest is sha256: and the hex SHA-256 of orchestration.json followed by hooks.json; empty
// without either.
func Digest(orchestration, hooks []byte) string {
	if len(orchestration) == 0 && len(hooks) == 0 {
		return ""
	}
	h := sha256.New()
	h.Write(orchestration)
	h.Write(hooks)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// NodeHealth are the descriptor's node health hooks, which chalkd runs in a boot's health check;
// none for a nil bundle.
func (b *Bundle) NodeHealth() []Step {
	if b == nil || b.Descriptor == nil || b.Descriptor.Health == nil {
		return nil
	}
	return b.Descriptor.Health.Node
}
