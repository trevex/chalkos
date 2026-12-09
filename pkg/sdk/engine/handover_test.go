package engine

import (
	"context"
	"testing"
	"time"
)

// A run started over a record that holds a handover keeps it: chalkctl --take-over runs the
// cluster once and leaves the handover in place.
func TestStartKeepsTheHandover(t *testing.T) {
	l := newLab(t, "cp1")
	store := &MemoryStore{}
	at := time.Date(2026, 12, 10, 14, 2, 11, 0, time.UTC)
	if _, err := store.Save(context.Background(), &Record{APIVersion: APIVersion,
		Handover: &Handover{To: "kubernetes://admin@lab/chalkos", At: at}}, ""); err != nil {
		t.Fatal(err)
	}
	var out lines
	if _, err := l.upgrade(l.engineOf(&out), store, "cp1"); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	rec, _, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rec.Handover == nil || rec.Handover.To != "kubernetes://admin@lab/chalkos" || !rec.Handover.At.Equal(at) {
		t.Fatalf("handover %+v, want the one saved before the run", rec.Handover)
	}
}
