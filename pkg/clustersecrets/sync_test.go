package clustersecrets

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/materials"
)

// acmeDeclarations are a third party's: a replication CA and a cluster token.
func acmeDeclarations() *materials.Declarations {
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Flavor:     "acmedb",
		Materials: map[string]materials.Material{
			"replicationCA": {Type: materials.X509CA, Subject: &materials.Subject{CommonName: "acmedb replication"}, Algorithm: "ecdsa-p256", Lifetime: "5y"},
			"clusterToken":  {Type: materials.Random, Bytes: 32},
		},
	}
}

// acme is the secrets of the acmedb cluster db-a, without materials.
func acme(t *testing.T) Secrets {
	t.Helper()
	s, err := Generate("db-a", "acmedb", now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// what lists the changes as "<material> <what>".
func what(changes []Change) []string {
	var out []string
	for _, c := range changes {
		out = append(out, strings.Join(slices.DeleteFunc([]string{c.Material, c.What}, func(s string) bool { return s == "" }), " "))
	}
	return out
}

func TestSyncAddsMaterials(t *testing.T) {
	s := acme(t)
	changes, err := s.Sync(acmeDeclarations(), now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"clusterToken generated", "replicationCA generated"}
	if !slices.Equal(what(changes), want) {
		t.Errorf("changes %v, want %v", what(changes), want)
	}
	if changes[0].Description != "random, 32 bytes" || changes[1].Description != "x509-ca, CN acmedb replication" {
		t.Errorf("descriptions %q and %q", changes[0].Description, changes[1].Description)
	}
	token := s.Materials["clusterToken"]
	if len(token.Current.Value) != 32 || token.Declaration != acmeDeclarations().Materials["clusterToken"].Digest() {
		t.Errorf("clusterToken = %v, declared %s", token, token.Declaration)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if !AnyChanged(changes) {
		t.Error("the changes changed nothing")
	}
	again, err := s.Sync(acmeDeclarations(), now)
	if err != nil || len(again) != 0 {
		t.Errorf("a second sync: %v, %v", what(again), err)
	}
}

func TestSyncOrphansAndDeclaresAgain(t *testing.T) {
	s := acme(t)
	if _, err := s.Sync(acmeDeclarations(), now); err != nil {
		t.Fatal(err)
	}
	token := s.Materials["clusterToken"].Current
	without := acmeDeclarations()
	delete(without.Materials, "clusterToken")
	changes, err := s.Sync(without, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"clusterToken orphaned"}; !slices.Equal(what(changes), want) {
		t.Errorf("changes %v, want %v", what(changes), want)
	}
	if !s.Materials["clusterToken"].Orphaned {
		t.Error("clusterToken is not orphaned")
	}
	changes, err = s.Sync(acmeDeclarations(), now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"clusterToken declared again"}; !slices.Equal(what(changes), want) {
		t.Errorf("changes %v, want %v", what(changes), want)
	}
	m := s.Materials["clusterToken"]
	if m.Orphaned || string(m.Current.Value) != string(token.Value) {
		t.Error("declared again, clusterToken is orphaned or has a new value")
	}
}

func TestSyncReportsChangedGenerationParameters(t *testing.T) {
	s := generate(t)
	before := s.Materials["ca"]
	changed := testDeclarations()
	ca := changed.Materials["ca"]
	ca.Subject = &materials.Subject{CommonName: "chalktest-ca"}
	changed.Materials["ca"] = ca
	changes, err := s.Sync(changed, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ca rotate to adopt"}; !slices.Equal(what(changes), want) {
		t.Fatalf("changes %v, want %v", what(changes), want)
	}
	if !strings.HasPrefix(changes[0].Detail, "generation parameters changed (declaration sha256:") {
		t.Errorf("detail %q", changes[0].Detail)
	}
	after := s.Materials["ca"]
	if after.Current.Certificate != before.Current.Certificate || after.Declaration != before.Declaration {
		t.Error("the sync changed the CA or its declaration")
	}
	if AnyChanged(changes) {
		t.Error("a rotation to adopt counts as a change of the file")
	}
	if adopt := s.Adopt(changed); len(adopt) != 1 || adopt[0].Material != "ca" {
		t.Errorf("Adopt = %v", adopt)
	}
}

func TestSyncRefusesAChangedType(t *testing.T) {
	s := generate(t)
	before, _ := json.Marshal(s)
	changed := testDeclarations()
	changed.Materials["ca"] = materials.Material{Type: materials.SigningKey, Algorithm: "ed25519"}
	_, err := s.Sync(changed, now)
	want := "cluster lab: material ca is x509-ca in the secrets file and signing-key in the image's declarations; a material keeps its type, so declare a new name"
	if err == nil || err.Error() != want {
		t.Errorf("Sync = %v, want %q", err, want)
	}
	if after, _ := json.Marshal(s); string(after) != string(before) {
		t.Error("a refused sync changed the file")
	}
}

// TestSyncRefusesAnInvalidFile refuses declarations that decode but generate a file ReadJSON
// rejects, such as a named key whose name holds a space, and changes nothing.
func TestSyncRefusesAnInvalidFile(t *testing.T) {
	s, err := Generate("db-b", "chalktest", now)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(s)
	short := testDeclarations()
	short.Materials["encryptionKey"] = materials.Material{Type: materials.NamedSymmetricKey, Bytes: 32, NameTemplate: "chalkos {time}"}
	_, err = s.Sync(short, now)
	if err == nil || !strings.Contains(err.Error(), "encryptionKey") {
		t.Errorf("Sync = %v, want an error naming encryptionKey", err)
	}
	if after, _ := json.Marshal(s); string(after) != string(before) {
		t.Error("a refused sync changed the file")
	}
}

func TestSyncWithoutDeclarations(t *testing.T) {
	s := generate(t)
	before, _ := json.Marshal(s)
	changes, err := s.Sync(nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"declarations not read"}; !slices.Equal(what(changes), want) {
		t.Errorf("changes %v, want %v", what(changes), want)
	}
	if after, _ := json.Marshal(s); string(after) != string(before) {
		t.Error("a sync without declarations changed the file")
	}
}

// Declarations of another flavor than the file's are refused: a cluster keeps its flavor.
func TestSyncRefusesAnotherFlavor(t *testing.T) {
	s := generate(t)
	_, err := s.Sync(acmeDeclarations(), now)
	if want := "cluster lab: the secrets file holds it as a cluster of the flavor chalktest and the documents as one of the flavor acmedb; a cluster keeps its flavor"; err == nil || err.Error() != want {
		t.Errorf("Sync = %v, want %q", err, want)
	}
	if err := s.CheckFlavor(""); err == nil || !strings.Contains(err.Error(), "as one of no flavor") {
		t.Errorf("CheckFlavor(\"\") = %v", err)
	}
}

func TestPrune(t *testing.T) {
	s := generate(t)
	s.Materials["oldToken"] = &Material{Type: "random", Current: Value{Value: []byte("old")}, Orphaned: true}
	changes := s.Prune(testDeclarations())
	if len(changes) != 1 || changes[0] != (Change{Material: "oldToken", Type: "random", Description: "random", What: "removed"}) {
		t.Errorf("Prune = %+v", changes)
	}
	if _, ok := s.Materials["oldToken"]; ok || len(s.Materials) != 6 {
		t.Errorf("after the prune: %d materials", len(s.Materials))
	}
	if changes := s.Prune(testDeclarations()); len(changes) != 0 {
		t.Errorf("a second prune: %v", changes)
	}
}

func TestMissing(t *testing.T) {
	s := acme(t)
	missing := s.Missing(acmeDeclarations())
	if want := []string{"clusterToken missing", "replicationCA missing"}; !slices.Equal(what(missing), want) {
		t.Errorf("Missing = %v, want %v", what(missing), want)
	}
	if missing[0].Type != "random" || missing[0].Description != "random, 32 bytes" || missing[1].Description != "x509-ca, CN acmedb replication" {
		t.Errorf("Missing = %+v", missing)
	}
	if missing := generate(t).Missing(testDeclarations()); len(missing) != 0 {
		t.Errorf("Missing of lab = %v", missing)
	}
}

// TestMissingReportsAnotherType reports a material the file holds as another type than the
// declared one apart from a missing one: a sync cannot fix it.
func TestMissingReportsAnotherType(t *testing.T) {
	s := acme(t)
	if _, err := s.Sync(acmeDeclarations(), now); err != nil {
		t.Fatal(err)
	}
	d := acmeDeclarations()
	d.Materials["clusterToken"] = materials.Material{Type: materials.SigningKey, Algorithm: "ed25519"}
	missing := s.Missing(d)
	if want := []string{"clusterToken of another type"}; !slices.Equal(what(missing), want) {
		t.Fatalf("Missing = %v, want %v", what(missing), want)
	}
	if missing[0].Type != "signing-key" || missing[0].Detail != "random in the secrets file" || missing[0].Changed() {
		t.Errorf("Missing = %+v", missing[0])
	}
}

// TestPruneKeepsWhatIsDeclaredAgain keeps a material marked orphaned that the declarations declare
// again, clearing the mark, and Missing names it until a sync does.
func TestPruneKeepsWhatIsDeclaredAgain(t *testing.T) {
	s := acme(t)
	if _, err := s.Sync(acmeDeclarations(), now); err != nil {
		t.Fatal(err)
	}
	without := acmeDeclarations()
	delete(without.Materials, "clusterToken")
	if _, err := s.Sync(without, now); err != nil {
		t.Fatal(err)
	}
	if missing := s.Missing(acmeDeclarations()); len(missing) != 1 || missing[0].Material != "clusterToken" {
		t.Errorf("Missing of a declared material marked orphaned = %v", what(missing))
	}
	changes := s.Prune(acmeDeclarations())
	if want := []string{"clusterToken declared again"}; !slices.Equal(what(changes), want) {
		t.Errorf("Prune = %v, want %v", what(changes), want)
	}
	if m := s.Materials["clusterToken"]; m == nil || m.Orphaned {
		t.Errorf("clusterToken after the prune: %v", m)
	}
}
