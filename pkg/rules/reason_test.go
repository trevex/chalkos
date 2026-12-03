package rules

import (
	"testing"

	"github.com/trevex/chalkos/pkg/reason"
)

// A rule's bare reason takes the API group of its kind; a domain/NAME reason keeps its domain,
// except chalkos.dev, the domain of the node's own reasons, which a rule cannot name.
func TestRuleReason(t *testing.T) {
	for _, tc := range []struct {
		name, apiVersion string
		want             reason.Reason
	}{
		{"", "db.acme.example/v1", reason.Reason{}},
		{"ENGINE_CHANGE", "db.acme.example/v1", reason.Reason{Domain: "db.acme.example", Name: "ENGINE_CHANGE"}},
		{"chalkos.dev/CONFIG_REFUSED", "db.acme.example/v1", reason.Reason{}},
		{"chalkos.dev/INSTALLED_AND_REBOOTS", "db.acme.example/v1", reason.Reason{}},
		{"kubernetes.chalkos.dev/REVOKED_LIST_FULL", "db.acme.example/v1", reason.Reason{Domain: "kubernetes.chalkos.dev", Name: "REVOKED_LIST_FULL"}},
		{"NO_FALLBACK_SECRET", "storage.chalkos.dev/v1alpha1", reason.Reason{Domain: "storage.chalkos.dev", Name: "NO_FALLBACK_SECRET"}},
	} {
		if got := ruleReason(tc.name, tc.apiVersion); got != tc.want {
			t.Errorf("ruleReason(%q, %q) = %v, want %v", tc.name, tc.apiVersion, got, tc.want)
		}
	}
}
