package chalkctl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	sdkrotation "github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
)

// The secrets file as a store: Load hands out a copy, Save writes the file and moves the version
// on, and a Save of a version that moved on is a conflict that writes nothing.
func TestFileStore(t *testing.T) {
	ta := newTestApp(t)
	file, err := ta.openSecrets(context.Background(), flavor.SecretsFlags{Path: filepath.Join(ta.dir, "secrets.json")}, changeFlags{})
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	store := &fileStore{a: ta.app, file: file}
	ctx := context.Background()
	s, v1, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeIssuer}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if file.secrets.Rotating() {
		t.Fatal("changing what Load returned changed the store's secrets")
	}
	if err := store.Save(ctx, s, v1, sdkrotation.TransitionBegin); err != nil {
		t.Fatal(err)
	}
	if got := ta.readSecrets(t); got.Rotation == nil || got.Rotation.Target != clustersecrets.TargetNodeIssuer {
		t.Fatalf("the file records %v, want the node issuer's rotation", got.Rotation)
	}
	s2, v2, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v2 == v1 {
		t.Fatal("the version did not move on with the save")
	}
	s.Rotation = nil
	if err := store.Save(ctx, s, v1, sdkrotation.TransitionNone); !errors.Is(err, sdkrotation.ErrConflict) {
		t.Fatalf("a save of the old version: %v, want ErrConflict", err)
	}
	if got := ta.readSecrets(t); !got.Rotating() {
		t.Error("a conflicting save wrote the file")
	}
	if err := store.Save(ctx, s2, v2, sdkrotation.TransitionNone); err != nil {
		t.Errorf("a save of the current version: %v", err)
	}
}

// A Save whose main write succeeds but whose public write then fails still holds the new secrets
// and moves the version on, so a retry's Save sees what the file already holds instead of
// wrongly finding a stale version.
func TestFileStoreVersionAdvancesDespiteAFailedPublicWrite(t *testing.T) {
	ta := newTestApp(t)
	publicOut := filepath.Join(ta.dir, "missing", "secrets.pub.json")
	file, err := ta.openSecrets(context.Background(), flavor.SecretsFlags{Path: filepath.Join(ta.dir, "secrets.json")}, changeFlags{publicOut: publicOut})
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	store := &fileStore{a: ta.app, file: file}
	ctx := context.Background()
	s, v1, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeIssuer}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, s, v1, sdkrotation.TransitionBegin); err == nil {
		t.Fatal("a public half that cannot be written: want an error")
	}
	if got := ta.readSecrets(t); !got.Rotating() {
		t.Fatal("the main write did not go through")
	}
	if _, v2, err := store.Load(ctx); err != nil {
		t.Fatal(err)
	} else if v2 == v1 {
		t.Error("the version did not move on although the held secrets changed")
	}
}

// openPerWrite opens the secrets file at path for a rotation of lab, with the identity parses of a
// command.
func openPerWrite(t *testing.T, ta *testApp, path string) *fileStore {
	t.Helper()
	ta.app.identityParses = &identityCache{parsed: map[string]func() ([]age.Identity, error){}}
	ctx := context.Background()
	file, err := ta.openSecretsPerWrite(ctx, flavor.SecretsFlags{Path: path}, changeFlags{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	if !file.perWrite {
		t.Fatal("the file is not written per write")
	}
	return &fileStore{a: ta.app, ctx: ctx, file: file, resume: "chalkctl rotate lab/node-issuer --resume"}
}

// step loads the store, changes what it loaded and saves it.
func step(t *testing.T, store *fileStore, change func(s *clustersecrets.Secrets) error) {
	t.Helper()
	s, version, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := change(&s); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(context.Background(), s, version, sdkrotation.TransitionNone); err != nil {
		t.Fatal(err)
	}
}

// A rotation's saves leave what another writer wrote between them, the longest client lifetime a
// client file raised, and write lab.pub.json, the public half of the file as written last.
func TestRotationStoreSavesBesideAnotherWriter(t *testing.T) {
	ta := newTestApp(t)
	path := filepath.Join(ta.dir, "secrets.json")
	store := openPerWrite(t, ta, path)
	step(t, store, func(s *clustersecrets.Secrets) error {
		return s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeIssuer}, nil, time.Now())
	})
	if err := clustersecrets.Update(clustersecrets.Wait{}, path, clustersecrets.JSONCodec{}, func(s *clustersecrets.Secrets) error {
		s.StoreVersion++
		s.RaiseClientLifetime(1000 * 24 * time.Hour)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	step(t, store, func(s *clustersecrets.Secrets) error { return s.RecordApplied(time.Now()) })
	got := ta.readSecrets(t)
	if time.Duration(got.LongestClientLifetime) != 1000*24*time.Hour || got.Rotation == nil || !got.Rotation.Applied {
		t.Fatalf("the file holds the lifetime %v and lab's rotation %v", time.Duration(got.LongestClientLifetime), got.Rotation)
	}
	data, err := os.ReadFile(filepath.Join(ta.dir, "lab.pub.json"))
	if err != nil {
		t.Fatal(err)
	}
	public, err := clustersecrets.ReadPublic(data)
	if err != nil {
		t.Fatal(err)
	}
	if public.Cluster != "lab" || len(public.NodeIssuer) != 1 || public.NodeIssuer[0] != got.NodeIssuer.Current.Certificate {
		t.Errorf("lab.pub.json = %+v", public)
	}
}

// A rotation's Steps of an encrypted file parse the identities once and decrypt only what another
// writer wrote; a save keeps the recipients that writer encrypted the file to.
func TestFileStoreDecryptsOnlyNewWrites(t *testing.T) {
	ta := newTestApp(t)
	id, _ := age.GenerateX25519Identity()
	other, _ := age.GenerateX25519Identity()
	writeFile(t, filepath.Join(ta.dir, ".config", "sops", "age", "keys.txt"), id.String()+"\n")
	path := filepath.Join(ta.dir, "secrets.age")
	encrypt := func(s clustersecrets.Secrets, ids ...*age.X25519Identity) {
		t.Helper()
		var recipients []age.Recipient
		s.Recipients = nil
		for _, i := range ids {
			recipients = append(recipients, i.Recipient())
			s.Recipients = append(s.Recipients, i.Recipient().String())
		}
		data, err := s.Encrypt(recipients...)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, string(data))
	}
	encrypt(ta.secrets, id)
	store := openPerWrite(t, ta, path)
	step(t, store, func(s *clustersecrets.Secrets) error {
		return s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeIssuer}, nil, time.Now())
	})
	for range 3 {
		step(t, store, func(s *clustersecrets.Secrets) error { return nil })
	}
	if store.file.decrypts != 1 || ta.app.identityParses.parses != 1 {
		t.Errorf("%d decrypts and %d identity parses over four Steps, want one each", store.file.decrypts, ta.app.identityParses.parses)
	}
	// Another writer encrypts the file to another recipient too.
	data, _ := os.ReadFile(path)
	s, err := clustersecrets.Read(data, func() ([]age.Identity, error) { return []age.Identity{id}, nil })
	if err != nil {
		t.Fatal(err)
	}
	encrypt(s, id, other)
	step(t, store, func(s *clustersecrets.Secrets) error { return s.RecordApplied(time.Now()) })
	if store.file.decrypts != 2 || ta.app.identityParses.parses != 1 {
		t.Errorf("after another writer: %d decrypts and %d identity parses, want 2 and 1", store.file.decrypts, ta.app.identityParses.parses)
	}
	data, _ = os.ReadFile(path)
	if _, err := clustersecrets.Read(data, func() ([]age.Identity, error) { return []age.Identity{other}, nil }); err != nil {
		t.Errorf("the rotation's save dropped the recipient another writer added: %v", err)
	}
}

// A record of what was done, as the cluster's pending revocations that ran, is written although the
// command's context ended, as on Ctrl-C, while another command held the file's lock.
func TestRotationStoreRecordsAfterItsContextEnded(t *testing.T) {
	ta := newTestApp(t)
	path := filepath.Join(ta.dir, "secrets.json")
	store := openPerWrite(t, ta, path)
	held, _, err := clustersecrets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	out := &lineWriter{want: "waiting for another command that changes " + path, waiting: make(chan struct{})}
	ta.app.stdout = out
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		done <- store.update(ctx, sdkrotation.TransitionNone, func(s *clustersecrets.Secrets) error {
			s.RecordPending([]clustersecrets.PendingRevocation{{Name: "w1", Retired: true}}, time.Now())
			return nil
		})
	}()
	<-out.waiting
	held.Close()
	if err := <-done; err != nil {
		t.Fatalf("the record after the context ended: %v", err)
	}
	if got := ta.readSecrets(t).PendingRevocations; len(got) != 1 || got[0].Name != "w1" {
		t.Errorf("the file records %v", got)
	}
}
