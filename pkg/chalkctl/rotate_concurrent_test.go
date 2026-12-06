package chalkctl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	sdkrotation "github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation/rotationtest"
)

// keyDeclarations declare a signing-key k, which no flavor rotates, every node holds with its key.
func keyDeclarations() *materials.Declarations {
	return &materials.Declarations{
		APIVersion: materials.APIVersion,
		Materials:  map[string]materials.Material{"k": {Type: materials.SigningKey, Algorithm: "ed25519"}},
		Shares:     []materials.Share{{To: "true", Key: []string{"k"}}},
	}
}

// Two rotations of different clusters run at once against one secrets file, their saves
// alternating: both finish, and the file holds what each wrote, its store version moved on once
// per save.
func TestTwoClusterRotationsInterleaveTheirSaves(t *testing.T) {
	s, err := clustersecrets.Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s.StoreVersion = 1
	if _, err := s.Sync([]clustersecrets.ClusterDeclarations{{Name: "lab", Declarations: keyDeclarations()}, {Name: "db-a", Declarations: keyDeclarations()}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "secrets.json")
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	nodes := rotationtest.New(t, s, []rotationtest.Spec{{Name: "l1", Cluster: "lab"}, {Name: "d1", Cluster: "db-a"}})

	type run struct {
		cluster string
		store   *rotationtest.FileStore
		done    chan error
	}
	var runs []*run
	for _, c := range []struct{ cluster, node string }{{"lab", "l1"}, {"db-a", "d1"}} {
		r := &run{cluster: c.cluster, done: make(chan error, 1),
			store: &rotationtest.FileStore{Path: path, Cluster: c.cluster, Gate: make(chan struct{}), Saved: make(chan sdkrotation.Transition)}}
		runs = append(runs, r)
		ns := nodes.RotationNodes(c.node)
		ns[0].Declarations = keyDeclarations()
		go func() {
			d := &sdkrotation.Driver{Client: "rotation-test"}
			req := sdkrotation.Request{Target: clustersecrets.Target{Cluster: r.cluster, Name: "k"}, Declarations: keyDeclarations(), Begin: true}
			for range 50 {
				p, err := d.Step(context.Background(), r.store, ns, req)
				if err != nil || p.Finished != nil {
					r.done <- err
					return
				}
				req.Begin = false
			}
			r.done <- fmt.Errorf("rotation %s did not finish", r.cluster)
		}()
	}
	// Each run saves in turn: lab, db-a, lab, …, until both finished.
	saves := 0
	finished := map[string]bool{}
	for len(finished) < len(runs) {
		for _, r := range runs {
			if finished[r.cluster] {
				continue
			}
			select {
			case r.store.Gate <- struct{}{}:
				select {
				case <-r.store.Saved:
					saves++
				case err := <-r.done:
					t.Fatalf("rotation %s: save: %v", r.cluster, err)
				}
			case err := <-r.done:
				if err != nil {
					t.Fatalf("rotation %s: %v", r.cluster, err)
				}
				finished[r.cluster] = true
			}
		}
	}
	after, err := clustersecrets.ReadLocked(clustersecrets.Wait{}, path, clustersecrets.JSONCodec{})
	if err != nil {
		t.Fatal(err)
	}
	for _, cluster := range []string{"lab", "db-a"} {
		c := after.Clusters[cluster]
		if c.Rotation != nil || c.Materials["k"].Current.Key == s.Clusters[cluster].Materials["k"].Current.Key || len(c.Materials["k"].Accepted) != 0 {
			t.Errorf("cluster %s after its rotation: record %v, key rotated %v", cluster, c.Rotation, c.Materials["k"].Current.Key != s.Clusters[cluster].Materials["k"].Current.Key)
		}
	}
	if after.StoreVersion != s.StoreVersion+uint64(saves) {
		t.Errorf("store version %d, want %d after %d saves", after.StoreVersion, s.StoreVersion+uint64(saves), saves)
	}
}

// lineWriter is a writer safe for concurrent use that tells waiting once a line holds want.
type lineWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	want    string
	waiting chan struct{}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	had := strings.Contains(w.buf.String(), w.want)
	n, err := w.buf.Write(p)
	if !had && strings.Contains(w.buf.String(), w.want) {
		close(w.waiting)
	}
	return n, err
}

func (w *lineWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// An OS CA rotation started while a rotation of lab holds lab's run lock waits for it, naming its
// holder, and begins once it is released; the rotation of lab, stopped, stays recorded beside it.
func TestOSCARotationWaitsForAClusterRotation(t *testing.T) {
	l := newRotationLab(t)
	// cp2's unit granted the materials does not start again, so the rotation of lab stops.
	l.Nodes["cp2"].Stuck = []string{"chalktest.service"}
	if err := l.rotate("tokenKey", "--timeout", "200ms"); err == nil {
		t.Fatal("the rotation of tokenKey did not stop at cp2")
	}
	held, err := engine.OpenFileStore(filepath.Join(l.ta.dir, "runs"), "lab", "chalkctl rotate lab/tokenKey (pid 7)")
	if err != nil {
		t.Fatal(err)
	}
	out := &lineWriter{want: "waiting for the run of lab (chalkctl rotate lab/tokenKey (pid 7))", waiting: make(chan struct{})}
	l.ta.app.stdout = out
	done := make(chan error, 1)
	go func() { done <- l.rotate("os-ca") }()
	select {
	case <-out.waiting:
	case err := <-done:
		t.Fatalf("rotate os-ca ended while lab's run lock was held: %v\n%s", err, out)
	}
	if s := l.secrets(); s.Rotation != nil {
		t.Errorf("the OS CA's rotation began while lab's run lock was held: %v", s.Rotation)
	}
	held.Close()
	if err := <-done; err != nil {
		t.Fatalf("rotate os-ca: %v\n%s", err, out)
	}
	s := l.secrets()
	if s.Rotation == nil || s.Rotation.Phase != clustersecrets.PhaseAccept || !s.Rotation.Applied {
		t.Errorf("the OS CA's rotation is %v, want its accept phase applied", s.Rotation)
	}
	if r := s.RotationOf("lab"); r == nil || r.Target != "tokenKey" || r.Phase != clustersecrets.PhaseAccept || r.Applied {
		t.Errorf("lab's rotation is %v, want tokenKey stopped in its accept phase", r)
	}
}

// An OS CA rotation that holds the secrets file's lock for its life, as with --out, takes the run
// locks without waiting: the rotation of the cluster that holds one waits for the secrets file's
// lock at its next save, so waiting for it would hold both. It fails naming the holder, and the
// secrets file is free again for that rotation's save.
func TestOSCARotationWithOutDoesNotWaitForARunLock(t *testing.T) {
	l := newRotationLab(t)
	held, err := engine.OpenFileStore(filepath.Join(l.ta.dir, "runs"), "lab", "chalkctl rotate lab/tokenKey (pid 7)")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	out := filepath.Join(l.ta.dir, "rotated.json")
	// A regression that waits for the lock ends with the context, not the suite's timeout.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	err = l.rotateWith(ctx, "os-ca", "--out", out, "--public-out", filepath.Join(l.ta.dir, "rotated.pub.json"))
	var locked *engine.LockedError
	if !errors.As(err, &locked) || locked.Holder != "chalkctl rotate lab/tokenKey (pid 7)" {
		t.Fatalf("rotate os-ca --out while lab's run lock is held = %v, want the run lock's refusal", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("the refused rotation wrote its secrets file")
	}
	// The secrets file's lock went with the refused command.
	f, _, err := clustersecrets.Open(filepath.Join(l.ta.dir, "secrets.json"))
	if err != nil {
		t.Fatalf("the secrets file is still locked: %v", err)
	}
	f.Close()
}
