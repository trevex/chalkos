// Package chalkdtest holds the fixtures of the tests that run chalkd's server: an image's
// effects. It does not import chalkd, so chalkd's own tests share it.
package chalkdtest

import (
	"encoding/json"
	"os"
	"testing"
)

// effectsFixture is a test image's effects.json, test/fixtures/kinds/effects.json,
// relative to the directory go test runs a package's tests in, the package's own. Effects reads
// it from there, so only the tests of a package two directories below the repository root, such
// as pkg/chalkd or pkg/chalkctl, call it. The path is not resolved from this file's, which a
// build with -trimpath, as Nix's, does not record.
const effectsFixture = "../../test/fixtures/kinds/effects.json"

// Effects are the test image's effects by name.
func Effects(t testing.TB) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(effectsFixture)
	if err != nil {
		t.Fatal(err)
	}
	var defs map[string]json.RawMessage
	if err := json.Unmarshal(data, &defs); err != nil {
		t.Fatal(err)
	}
	return defs
}
