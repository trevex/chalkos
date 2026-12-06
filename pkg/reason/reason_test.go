package reason

import (
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/constants"
)

// Core is chalkos's core API group, as the Nix library names it too.
func TestCoreIsTheCoreGroup(t *testing.T) {
	if Core != constants.Groups["core"] {
		t.Errorf("Core = %q, the core group %q", Core, constants.Groups["core"])
	}
}

// A reason prints as domain/NAME and parses back; a bare NAME parses without a domain.
func TestParseRuleAndString(t *testing.T) {
	for in, want := range map[string]Reason{
		"NO_FALLBACK_SECRET":                   {"", "NO_FALLBACK_SECRET"},
		"cache.acme.example/REVOKED_LIST_FULL": {"cache.acme.example", "REVOKED_LIST_FULL"},
		"db.acme.example/ENGINE_CHANGE":        {"db.acme.example", "ENGINE_CHANGE"},
		"a/X":                                  {"a", "X"},
	} {
		got, err := ParseRule(in)
		if err != nil || got != want {
			t.Errorf("ParseRule(%q) = %v, %v; want %v", in, got, err, want)
		}
		if got.String() != in {
			t.Errorf("%v prints as %q", got, got.String())
		}
	}
	for _, bad := range []string{"", "engine-change", "Acme/X", "a/", "/X", "a/b/X", "-/X", "./X", "a-/X", ".a/X"} {
		if _, err := ParseRule(bad); err == nil || !strings.Contains(err.Error(), "is no reason: write NAME or domain/NAME, NAME in UPPER_SNAKE_CASE") {
			t.Errorf("ParseRule(%q) = %v", bad, err)
		}
	}
	if (Reason{}).String() != "" || !(Reason{}).IsZero() {
		t.Error("the zero Reason prints or is not zero")
	}
}

// A change rule cannot name a reason in chalkos.dev, which holds the node's own: a rule's refusal
// with INSTALLED_AND_REBOOTS would read as an accepted install. A flavor's group is its own.
func TestParseRuleRefusesTheCoreDomain(t *testing.T) {
	for _, in := range []string{"chalkos.dev/INSTALLED_AND_REBOOTS", "chalkos.dev/CONFIG_REFUSED"} {
		_, err := ParseRule(in)
		if err == nil || !strings.Contains(err.Error(), "the domain of the node's own reasons") {
			t.Errorf("ParseRule(%q) = %v", in, err)
		}
	}
}

// Every refusal by an image's own checks carries the configRefused metadata, which
// IsConfigRefused finds and nothing else gives.
func TestConfigRefusedMetadata(t *testing.T) {
	md := ConfigRefusedMetadata()
	if !IsConfigRefused(md) || md["configRefused"] != "true" {
		t.Errorf("ConfigRefusedMetadata() = %v", md)
	}
	md["other"] = "x"
	if len(ConfigRefusedMetadata()) != 1 {
		t.Error("ConfigRefusedMetadata shares its map")
	}
	for _, md := range []map[string]string{nil, {}, {"configRefused": "false"}, {"other": "true"}} {
		if IsConfigRefused(md) {
			t.Errorf("IsConfigRefused(%v)", md)
		}
	}
}

// The fencing reasons are the node's own, in the core domain.
func TestFenceReasons(t *testing.T) {
	for r, want := range map[Reason]string{
		StaleFence:    "chalkos.dev/STALE_FENCE",
		FenceRequired: "chalkos.dev/FENCE_REQUIRED",
	} {
		if r.String() != want {
			t.Errorf("%v prints as %q, want %q", r, r.String(), want)
		}
	}
}

// The hook reasons are the node's own, in the core domain.
func TestHookReasons(t *testing.T) {
	for r, want := range map[Reason]string{
		HookFailed:   "chalkos.dev/HOOK_FAILED",
		HookArgs:     "chalkos.dev/HOOK_ARGS",
		DeliveryBusy: "chalkos.dev/DELIVERY_BUSY",
	} {
		if r.String() != want {
			t.Errorf("%v prints as %q, want %q", r, r.String(), want)
		}
	}
}
