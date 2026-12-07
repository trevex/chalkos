package constants

import "testing"

// constants.json decodes with every value set; lib/kinds/api.nix reads the same file, as the
// eval-kinds check's testSharedConstants holds.
func TestConstants(t *testing.T) {
	if Version == "" || len(Groups) == 0 || len(NetworkdKinds) == 0 || len(Normalisers) == 0 {
		t.Fatalf("constants.json: %+v", shared)
	}
	if got := APIVersion("core"); got != "chalkos.dev/v1alpha1" {
		t.Errorf("APIVersion(core) = %q", got)
	}
	for name, want := range map[string]bool{"a": true, "bird-conf": true, "a.b": false, "-a": false, "A": false, "": false} {
		if PlainName.MatchString(name) != want {
			t.Errorf("PlainName matches %q: %v, want %v", name, !want, want)
		}
	}
	for name, want := range map[string]bool{"a.b": true, "a-b.c": true, "a.": false, "A": false, "a b": false} {
		if DocumentName.MatchString(name) != want {
			t.Errorf("DocumentName matches %q: %v, want %v", name, !want, want)
		}
	}
}

// chalkos's groups and the subdomains of all but chalkos.dev are the core's; the rest of
// chalkos.dev is open to extensions.
func TestCoreGroup(t *testing.T) {
	for group, want := range map[string]bool{
		"chalkos.dev":            true,
		"storage.chalkos.dev":    true,
		"oci.chalkos.dev":        true,
		"x.oci.chalkos.dev":      true,
		"a.networkd.chalkos.dev": true,
		"k8s.chalkos.dev":        false,
		"router.chalkos.dev":     false,
		"a.b.chalkos.dev":        false,
		"xoci.chalkos.dev":       false,
		"oci.chalkos.dev.evil":   false,
		"example.org":            false,
		"notchalkos.dev":         false,
	} {
		if got := CoreGroup(group); got != want {
			t.Errorf("CoreGroup(%q) = %v, want %v", group, got, want)
		}
	}
}
