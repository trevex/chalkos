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

// chalkos.dev and its subdomains are the core's, but for the subtrees the project keeps for its
// flavors.
func TestCoreGroup(t *testing.T) {
	for group, want := range map[string]bool{
		"chalkos.dev":             true,
		"storage.chalkos.dev":     true,
		"a.b.chalkos.dev":         true,
		"router.chalkos.dev":      false,
		"x.router.chalkos.dev":    false,
		"k8s.chalkos.dev":         false,
		"x.k8s.chalkos.dev":       false,
		"xrouter.chalkos.dev":     true,
		"router.chalkos.dev.evil": false,
		"example.org":             false,
		"notchalkos.dev":          false,
	} {
		if got := CoreGroup(group); got != want {
			t.Errorf("CoreGroup(%q) = %v, want %v", group, got, want)
		}
	}
}
