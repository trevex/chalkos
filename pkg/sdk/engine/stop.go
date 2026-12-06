package engine

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// Stopper asks the runs whose context carries it to stop at their next safe point: between two
// waves, once every node of the wave that runs reached its release or its trial's end.
type Stopper struct {
	mu        sync.Mutex
	stop      chan struct{}
	listening int
}

// NewStopper is a Stopper nothing asked yet.
func NewStopper() *Stopper { return &Stopper{stop: make(chan struct{})} }

type stopperKey struct{}

// WithStopper is ctx whose runs s asks to stop.
func WithStopper(ctx context.Context, s *Stopper) context.Context {
	return context.WithValue(ctx, stopperKey{}, s)
}

// StopperOf is the Stopper of ctx; nil without one.
func StopperOf(ctx context.Context) *Stopper {
	s, _ := ctx.Value(stopperKey{}).(*Stopper)
	return s
}

// Stop asks the runs to stop and reports whether a run listens, which stops at its next safe
// point; false when none runs, so the caller ends what runs otherwise.
func (s *Stopper) Stop() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	return s.listening > 0
}

// Listen registers a listening run until t ends. It is for a front end's test of its signal
// handling, in another package; a run listens through Engine.Run.
func (s *Stopper) Listen(t interface{ Cleanup(func()) }) {
	_, done := s.listen()
	t.Cleanup(done)
}

// listen registers a run that listens for the stop until done.
func (s *Stopper) listen() (stopped <-chan struct{}, done func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listening++
	return s.stop, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.listening--
	}
}

// StoppedError is Run's error once a stop request stopped the run ID after the nodes of the wave
// After names, as "w1 and w2", or, during a pause or a settle, at the safe point At, as "before
// w2's hold".
type StoppedError struct {
	ID, After, At string
}

func (e *StoppedError) Error() string {
	if e.At != "" {
		return fmt.Sprintf("stopped %s %s", e.ID, e.At)
	}
	return fmt.Sprintf("stopped %s after %s", e.ID, e.After)
}

// stopped is the error of a run a stop request stopped after wave.
func (e *Engine) stopped(wave []string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return &StoppedError{ID: e.rec.ID, After: strs.And(wave)}
}

// Open says what a run that stopped at once or failed left open on its nodes, by node, as
// "w2: cordoned, staged k8s-metal": the nodes their flavor holds, images staged that a reboot did
// not boot yet, and trials left open.
func (e *Engine) Open() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.open()
}

// open is Open with the record held.
func (e *Engine) open() []string {
	var open []string
	for _, name := range slices.Sorted(maps.Keys(e.nodes)) {
		n := e.nodes[name]
		var what []string
		if n.held && n.member() {
			what = append(what, strings.TrimPrefix(n.heldNote(), "it stays "))
		}
		if r := e.nodeRecord(name); r != nil {
			switch r.State {
			case Staged, Holding, Activating:
				if n.image != nil {
					what = append(what, "staged "+n.image.Name())
				}
			case Trial, Confirming:
				if r.Trial != nil {
					what = append(what, "config "+r.Trial.Version+" on trial until "+r.Trial.Deadline.Format(time.RFC3339))
				}
			}
		}
		if len(what) > 0 {
			open = append(open, name+": "+strings.Join(what, ", "))
		}
	}
	return open
}
