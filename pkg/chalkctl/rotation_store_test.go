package chalkctl

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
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
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if file.secrets.Rotating() {
		t.Fatal("changing what Load returned changed the store's secrets")
	}
	if err := store.Save(ctx, s, v1, sdkrotation.TransitionBegin); err != nil {
		t.Fatal(err)
	}
	if got := ta.readSecrets(t); got.RotationOf("lab") == nil || got.RotationOf("lab").Target != clustersecrets.TargetNodeCA {
		t.Fatalf("the file records %v, want the node CA's rotation", got.RotationOf("lab"))
	}
	s2, v2, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v2 == v1 {
		t.Fatal("the version did not move on with the save")
	}
	s.Clusters["lab"].Rotation = nil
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
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, nil, time.Now()); err != nil {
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
