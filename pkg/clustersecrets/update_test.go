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

// stored is the chalktest cluster lab at store version 9.
func stored(t *testing.T) Secrets {
	t.Helper()
	s := generate(t)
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

// The merge holds what the run changed, and keeps what writers outside a run own: the store
// version and the recipients.
func TestMergeTakesTheRunsPart(t *testing.T) {
	fresh := stored(t)
	run, _ := fresh.Clone()
	read := Part(run)
	mustDo(t, begin(&run, TargetCA, "lab", now))
	if _, err := run.Revoke("cp2", "", now); err != nil {
		t.Fatal(err)
	}
	if Part(run) == read {
		t.Fatal("the run left its part as it was")
	}
	fresh.Recipients = []string{"age1other"}
	got, err := Merge(fresh, run, read, 7)
	if err != nil {
		t.Fatal(err)
	}
	if Part(got) != Part(run) || jsonOf(t, got.CA) != jsonOf(t, run.CA) {
		t.Error("the merge does not hold the run's part")
	}
	if _, ok := got.CutoffOf("cp2"); !ok || got.TrustGeneration != run.TrustGeneration {
		t.Errorf("the merge lost the revocation (generation %d, want %d)", got.TrustGeneration, run.TrustGeneration)
	}
	if got.Recipients[0] != "age1other" || got.StoreVersion != 9 {
		t.Error("the merge does not keep the fresh file's recipients and store version")
	}
	if err := got.Validate(); err != nil {
		t.Error(err)
	}
}

// TestMergeKeepsTheLongestClientLifetime merges the longest client lifetime by its maximum: a run
// never lowers what a client issued meanwhile raised, and a client issued meanwhile changes no part
// of a run.
func TestMergeKeepsTheLongestClientLifetime(t *testing.T) {
	fresh := stored(t)
	run, _ := fresh.Clone()
	read := Part(run)
	fresh.RaiseClientLifetime(48 * time.Hour)
	got, err := Merge(fresh, run, read, 9)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(got.LongestClientLifetime) != 48*time.Hour {
		t.Errorf("a run merged the lifetime to %v, want fresh's 48h", time.Duration(got.LongestClientLifetime))
	}
	run.RaiseClientLifetime(72 * time.Hour)
	got, err = Merge(fresh, run, read, 9)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(got.LongestClientLifetime) != 72*time.Hour {
		t.Errorf("a run merged the lifetime to %v, want the run's 72h", time.Duration(got.LongestClientLifetime))
	}
}

func TestMergeRefusesAPartChangedUnderneath(t *testing.T) {
	fresh := stored(t)
	run, _ := fresh.Clone()
	read := Part(run)
	if err := begin(&fresh, "cas", "lab", now); err != nil {
		t.Fatal(err)
	}
	_, err := Merge(fresh, run, read, 7)
	if !errors.Is(err, ErrPartChanged) || err.Error() != "the secrets file changed since the run read it (store version 7, now 9)" {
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
	s := stored(t)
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
	data, _ := stored(t).Encode()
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
	data, _ := stored(t).Encode()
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
