package clustersecrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// twoClusters is a file with the Kubernetes clusters lab and db-a at store version 9.
func twoClusters(t *testing.T) Secrets {
	t.Helper()
	s := generate(t)
	addDeclared(t, &s, "db-a", "kubernetes", kubernetesDeclarations())
	s.StoreVersion = 9
	return s
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMergeTakesTheRunsCluster(t *testing.T) {
	fresh := twoClusters(t)
	run, _ := fresh.Clone()
	read := Part(run, "lab")
	if err := begin(&run, "serviceAccountKey", "lab", now); err != nil {
		t.Fatal(err)
	}
	// Another writer changed db-a and the core since the run read the file.
	if err := begin(&fresh, "cas", "db-a", now); err != nil {
		t.Fatal(err)
	}
	fresh.Recipients = []string{"age1other"}
	got, err := Merge(fresh, run, "lab", read, 7)
	if err != nil {
		t.Fatal(err)
	}
	if jsonOf(t, got.Clusters["lab"]) != jsonOf(t, run.Clusters["lab"]) {
		t.Error("the merge does not hold the run's lab")
	}
	if jsonOf(t, got.Clusters["db-a"]) != jsonOf(t, fresh.Clusters["db-a"]) || got.Recipients[0] != "age1other" || got.StoreVersion != 9 {
		t.Error("the merge does not keep the fresh file's db-a and core")
	}
	if err := got.Validate(); err != nil {
		t.Error(err)
	}
}

func TestMergeOfTheOSCA(t *testing.T) {
	fresh := twoClusters(t)
	run, _ := fresh.Clone()
	read := Part(run, "")
	if err := begin(&run, TargetOSCA, "", now); err != nil {
		t.Fatal(err)
	}
	if err := begin(&fresh, "encryptionKey", "lab", now); err != nil {
		t.Fatal(err)
	}
	got, err := Merge(fresh, run, "", read, 9)
	if err != nil {
		t.Fatal(err)
	}
	if got.Rotation == nil || got.OSCA != run.OSCA || len(got.Accepted.OSCA) != 1 {
		t.Error("the merge does not hold the run's OS CA rotation")
	}
	for _, c := range []string{"lab", "db-a"} {
		if jsonOf(t, got.Clusters[c].NodeCA) != jsonOf(t, run.Clusters[c].NodeCA) {
			t.Errorf("the merge does not hold the run's node CA of %s", c)
		}
	}
	if got.Clusters["lab"].Rotation == nil || jsonOf(t, got.Clusters["lab"].Materials) != jsonOf(t, fresh.Clusters["lab"].Materials) {
		t.Error("the merge does not keep the fresh file's lab materials")
	}
	if err := got.Validate(); err != nil {
		t.Error(err)
	}
}

// TestMergeCarriesTheTrust keeps the trust generation and the lists in the core part: a core run's
// revocation is merged with them, and a cluster's node CA rotation moves the generation past
// fresh's, also when another cluster's rotation moved it meanwhile.
func TestMergeCarriesTheTrust(t *testing.T) {
	fresh := twoClusters(t)
	run, _ := fresh.Clone()
	read := Part(run, "")
	if _, err := run.Revoke("cp2", "", now); err != nil {
		t.Fatal(err)
	}
	if Part(run, "") == read {
		t.Fatal("a revocation left the core part as it was")
	}
	got, err := Merge(fresh, run, "", read, 9)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.CutoffOf("cp2"); !ok || got.TrustGeneration != run.TrustGeneration {
		t.Errorf("the merge lost the revocation (generation %d, want %d)", got.TrustGeneration, run.TrustGeneration)
	}
	if err := got.Validate(); err != nil {
		t.Error(err)
	}

	fresh = twoClusters(t)
	lab, _ := fresh.Clone()
	read = Part(lab, "lab")
	if err := begin(&lab, TargetNodeCA, "lab", now); err != nil {
		t.Fatal(err)
	}
	if err := begin(&fresh, TargetNodeCA, "db-a", now); err != nil {
		t.Fatal(err)
	}
	got, err = Merge(fresh, lab, "lab", read, 9)
	if err != nil {
		t.Fatal(err)
	}
	if got.TrustGeneration != lab.TrustGeneration || got.TrustGeneration < fresh.TrustGeneration {
		t.Errorf("merged generation %d, the run's %d, fresh's %d", got.TrustGeneration, lab.TrustGeneration, fresh.TrustGeneration)
	}
}

// TestMergeKeepsTheLongestClientLifetime merges the longest client lifetime by its maximum: a
// cluster's run never lowers what a client issued meanwhile raised.
func TestMergeKeepsTheLongestClientLifetime(t *testing.T) {
	fresh := twoClusters(t)
	run, _ := fresh.Clone()
	read := Part(run, "lab")
	fresh.RaiseClientLifetime(48 * time.Hour)
	got, err := Merge(fresh, run, "lab", read, 9)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(got.LongestClientLifetime) != 48*time.Hour {
		t.Errorf("a cluster's run merged the lifetime to %v, want fresh's 48h", time.Duration(got.LongestClientLifetime))
	}

	fresh = twoClusters(t)
	run, _ = fresh.Clone()
	read = Part(run, "")
	run.RaiseClientLifetime(72 * time.Hour)
	if Part(run, "") == read {
		t.Fatal("the lifetime is not in the core part")
	}
	got, err = Merge(fresh, run, "", read, 9)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(got.LongestClientLifetime) != 72*time.Hour {
		t.Errorf("a core run merged the lifetime to %v, want the run's 72h", time.Duration(got.LongestClientLifetime))
	}
}

func TestMergeRefusesAPartChangedUnderneath(t *testing.T) {
	fresh := twoClusters(t)
	run, _ := fresh.Clone()
	read := Part(run, "lab")
	if err := begin(&fresh, "cas", "lab", now); err != nil {
		t.Fatal(err)
	}
	_, err := Merge(fresh, run, "lab", read, 7)
	if !errors.Is(err, ErrPartChanged) || err.Error() != "cluster lab changed since this rotation read it (store version 7 → 9)" {
		t.Errorf("Merge = %v", err)
	}
}

// blockingCodec is a JSON codec whose Decode tells read what it read and whose Encode waits for
// release.
type blockingCodec struct {
	read    chan Secrets
	release chan struct{}
}

func (c blockingCodec) Decode(data []byte) (Secrets, error) {
	s, err := ReadJSON(data)
	c.read <- s
	return s, err
}

func (c blockingCodec) Encode(s Secrets) ([]byte, error) {
	<-c.release
	return s.Encode()
}

func TestUpdateLocksPerWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.json")
	s := twoClusters(t)
	data, _ := s.Encode()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	first := blockingCodec{read: make(chan Secrets, 1), release: make(chan struct{})}
	second := blockingCodec{read: make(chan Secrets, 1), release: make(chan struct{})}
	done := make(chan error, 2)
	bump := func(s *Secrets) error { s.StoreVersion++; return nil }
	go func() { done <- Update(Wait{}, path, first, bump) }()
	<-first.read
	waiting := make(chan struct{})
	go func() { done <- Update(Wait{Waiting: func() { close(waiting) }}, path, second, bump) }()
	// The second writer finds the lock held and says so before it reads anything.
	<-waiting
	close(first.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := <-second.read; got.StoreVersion != 10 {
		t.Errorf("the second writer read store version %d, want the first's write, 10", got.StoreVersion)
	}
	close(second.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got, err := ReadLocked(Wait{}, path, JSONCodec{})
	if err != nil || got.StoreVersion != 11 {
		t.Errorf("after both writes: %v, %v", got.StoreVersion, err)
	}
	if _, err := os.Stat(PreviousOf(path)); err != nil {
		t.Errorf("the previous version: %v", err)
	}
}

// A writer that waits for the lock gives up once its context ends.
func TestUpdateWaitEndsWithItsContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.json")
	data, _ := twoClusters(t).Encode()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, _, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	err = Update(Wait{Ctx: ctx, Waiting: cancel}, path, JSONCodec{}, func(*Secrets) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Update after its context ended = %v", err)
	}
}

// editingCodec is a JSON codec whose Encode runs edit, as an editor that writes the file while
// it is encoded.
type editingCodec struct {
	JSONCodec
	edit func()
}

func (c editingCodec) Encode(s Secrets) ([]byte, error) {
	c.edit()
	return c.JSONCodec.Encode(s)
}

// An edit made while Update encodes, which the lock does not keep out, is kept: Update refuses
// with ErrChanged.
func TestUpdateKeepsAnEditMadeMeanwhile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.json")
	data, _ := twoClusters(t).Encode()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	edited := append(slices.Clone(data), '\n')
	codec := editingCodec{edit: func() {
		if err := os.WriteFile(path, edited, 0o600); err != nil {
			t.Fatal(err)
		}
	}}
	err := Update(Wait{}, path, codec, func(s *Secrets) error { s.StoreVersion++; return nil })
	if !errors.Is(err, ErrChanged) {
		t.Errorf("Update = %v, want ErrChanged", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, edited) {
		t.Error("Update overwrote the edit")
	}
}
