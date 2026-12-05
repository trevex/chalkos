package clustersecrets

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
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
	go func() { done <- Update(path, first, bump) }()
	<-first.read
	go func() { done <- Update(path, second, bump) }()
	select {
	case <-second.read:
		t.Fatal("the second writer read the file while the first held its lock")
	default:
	}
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
	got, err := ReadLocked(path, JSONCodec{})
	if err != nil || got.StoreVersion != 11 {
		t.Errorf("after both writes: %v, %v", got.StoreVersion, err)
	}
	if _, err := os.Stat(PreviousOf(path)); err != nil {
		t.Errorf("the previous version: %v", err)
	}
}
