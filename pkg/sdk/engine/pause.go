package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

// DefaultMaxPause is Request.MaxPause when it is zero.
const DefaultMaxPause = 30 * time.Minute

// The reasons of a Paused run.
const (
	// PausedDegraded is a pause for a cluster whose health is degraded unexpectedly.
	PausedDegraded = "ClusterDegraded"
	// PausedGateTimeout is a pause for a gate whose phase pauses on its timeout.
	PausedGateTimeout = "GateTimeout"
)

// errMaxPause ends a pause that lasted the run's MaxPause; errStopRequested a pause or a settle
// the run's Stopper asked to stop.
var (
	errMaxPause      = errors.New("the pause lasted --max-pause")
	errStopRequested = errors.New("a stop was requested")
)

// ErrDegraded is the error of a run that refused to start on a cluster whose health is not OK.
var ErrDegraded = errors.New("the cluster is degraded")

// degradedError is ErrDegraded with the cluster and the health it reported.
type degradedError struct {
	cluster string
	obs     HealthObservation
}

func (e degradedError) Error() string {
	return fmt.Sprintf("%s: cluster health %s; the run starts on a healthy cluster, or with --allow-degraded=<why> to start anyway", e.cluster, e.obs)
}

func (degradedError) Is(target error) bool { return target == ErrDegraded }

// stoppable is ctx, which also ends, with errStopRequested, once a stop of the run is requested.
func (e *Engine) stoppable(ctx context.Context) (context.Context, context.CancelFunc) {
	c, cancel := context.WithCancelCause(ctx)
	if stop := e.stopRequested; stop != nil {
		go func() {
			select {
			case <-stop:
				cancel(errStopRequested)
			case <-c.Done():
			}
		}()
	}
	return c, func() { cancel(nil) }
}

// stopAt stops the run at the safe point where for a stop request, as every node of the run does
// at its next safe point. pauseMu is held.
func (e *Engine) stopAt(where string) error {
	if e.pausedOut == nil {
		e.mu.Lock()
		e.pausedOut = &StoppedError{ID: e.rec.ID, At: where}
		e.mu.Unlock()
	}
	return e.pausedOut
}

// PausedError is Run's error once a pause lasted MaxPause: the run ID stopped at the safe point At,
// as "before cp2's hold", for Health, and its record says Paused; --resume continues it.
type PausedError struct {
	ID, At string
	Health HealthObservation
}

func (e *PausedError) Error() string {
	return fmt.Sprintf("paused %s %s: %s", e.ID, e.At, e.Health)
}

func (e *Engine) maxPause() time.Duration { return cmp.Or(e.req.MaxPause, DefaultMaxPause) }

// preflightHealth looks once at the cluster health of each flavor of the run whose descriptor has
// one, which the run then watches. A run refuses to start on a cluster whose health is not OK,
// unless AllowDegraded gives a reason, which its record keeps; a resume starts, and pauses at its
// first safe point until health settles.
func (e *Engine) preflightHealth(ctx context.Context) error {
	e.healths, e.degradedStart = nil, ""
	ds := e.descriptors()
	for _, fl := range slices.Sorted(maps.Keys(ds)) {
		h := newHealth(e, ds[fl])
		if h == nil {
			continue
		}
		e.healths = append(e.healths, h)
		at := time.Now()
		ok, obs, facts := h.look(ctx)
		if !ok && e.req.Resume == nil && e.req.AllowDegraded == "" {
			return degradedError{e.Nodes.Cluster().Name(), obs}
		}
		h.note(at, ok, obs, facts)
		if !ok && e.req.Resume == nil {
			e.degradedStart = e.req.AllowDegraded
		}
	}
	return nil
}

// healthOf is the cluster health of the flavor; nil without one.
func (e *Engine) healthOf(fl string) *health {
	for _, h := range e.healths {
		if h.p.flavor == fl {
			return h
		}
	}
	return nil
}

// watchHealth looks at the cluster health of the run's flavors every interval until the returned
// function ends it, which waits for the looks to end.
func (e *Engine) watchHealth(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{}, len(e.healths))
	for _, h := range e.healths {
		go func() {
			defer func() { done <- struct{}{} }()
			h.run(ctx)
		}()
	}
	return func() {
		cancel()
		for range e.healths {
			<-done
		}
	}
}

// expectFrom opens the window of the degradation the node's phase expects, which its descriptor
// declares with expectDegraded, from now to the end of the settle that follows the node.
func (e *Engine) expectFrom(n *node, ph Phase) {
	p, ok := n.policy.(*descriptorPolicy)
	if !ok {
		return
	}
	ed := p.d.Phases[string(ph)].ExpectDegraded
	if h := e.healthOf(p.flavor); h != nil && ed != nil {
		h.open(n.name, string(ph), ed)
	}
}

// settle waits until looks after the safe point find each cluster health OK continuously for its
// settle, as before the run's first wave and after each: a degradation no window covers pauses
// the run there. Each settle counts from the safe point, or from when its health turned OK. A
// health that degrades while another settles is waited for again.
func (e *Engine) settle(ctx context.Context, where string) error {
	start := time.Now()
	wait, cancel := e.stoppable(ctx)
	defer cancel()
	for {
		for _, h := range e.healths {
			if err := e.settleOne(ctx, wait, h, start, where); err != nil {
				return err
			}
		}
		if !e.anyDegraded() {
			return nil
		}
	}
}

// settleOne waits for h to settle since start, pausing the run at where for its degradations;
// wait is ctx that a stop request ends.
func (e *Engine) settleOne(ctx, wait context.Context, h *health, start time.Time, where string) error {
	for {
		degraded, err := h.await(wait, start, true)
		// A stop asked for meanwhile wins over a settle that came with it.
		if err == nil && e.stopAsked() {
			err = errStopRequested
		}
		if errors.Is(err, errStopRequested) {
			e.pauseMu.Lock()
			defer e.pauseMu.Unlock()
			return e.stopAt(where)
		}
		if err != nil {
			return err
		}
		if !degraded {
			e.say("cluster: settle %s: OK", shortDuration(h.settle))
			return nil
		}
		// A pause that finds the cluster healthy again pauses not, and the settle goes on.
		obs, _ := h.degraded()
		if err := e.pause(ctx, PausedDegraded, obs, where, e.maxPause()); err != nil {
			return err
		}
	}
}

// stopAsked reports whether the run's Stopper asked it to stop.
func (e *Engine) stopAsked() bool {
	select {
	case <-e.stopRequested:
		return e.stopRequested != nil
	default:
		return false
	}
}

// safePoint pauses the run at a safe point, as before a node's hold, while a cluster health is
// degraded unexpectedly.
func (e *Engine) safePoint(ctx context.Context, where string) error {
	for _, h := range e.healths {
		if obs, ok := h.degraded(); ok {
			return e.pause(ctx, PausedDegraded, obs, where, e.maxPause())
		}
	}
	e.pauseMu.Lock()
	defer e.pauseMu.Unlock()
	return e.pausedOut
}

// pause pauses the run at the safe point where for why, with obs: the record says Paused, and
// the run waits until each cluster health has been OK for its settle, then runs on. A pause
// longer than limit stops the run there with a *PausedError, and a stop request during it with a
// *StoppedError, which every other node of the run gets at its next safe point. One node pauses at
// a time; another that finds the run resumed runs on. A gate's timeout without cluster health to
// wait for runs the phase again at once, until limit.
func (e *Engine) pause(ctx context.Context, why string, obs HealthObservation, where string, limit time.Duration) error {
	e.pauseMu.Lock()
	defer e.pauseMu.Unlock()
	if e.pausedOut != nil {
		return e.pausedOut
	}
	if why == PausedDegraded && !e.anyDegraded() {
		return nil
	}
	if limit > 0 && len(e.healths) == 0 {
		e.say("run: %s %s: %s; running the phase again", why, where, obs)
		return nil
	}
	if err := e.paused(ctx, Paused, why, &obs); err != nil {
		return err
	}
	if limit <= 0 {
		return e.pauseEnds(where, obs)
	}
	resumes := "resumes once the cluster is healthy"
	if settle := e.longestSettle(); settle > 0 {
		resumes = fmt.Sprintf("resumes %s after the cluster is healthy", shortDuration(settle))
	}
	e.say("run: paused: %s at a safe point (%s); %s", why, where, resumes)
	stoppable, stop := e.stoppable(ctx)
	defer stop()
	wait, cancel := context.WithTimeoutCause(stoppable, limit, errMaxPause)
	defer cancel()
	start := time.Now()
	// Each health must have settled together: one that degraded while another settled is waited
	// for again. A wait that ended, for its limit or a stop, resumes nothing.
	for settled := false; !settled; {
		for _, h := range e.healths {
			err := h.awaitSettled(wait, start)
			if err == nil {
				err = context.Cause(wait)
			}
			switch {
			case errors.Is(err, errStopRequested):
				return e.stopAt(where)
			case errors.Is(err, errMaxPause):
				// A pause for degraded health ends with the health's last look; one at a gate's
				// timeout keeps the gate's answer, which paused it, though health degraded since.
				if last, ok := h.degraded(); ok && why == PausedDegraded {
					obs = last
				}
				return e.pauseEnds(where, obs)
			case err != nil:
				return err
			}
		}
		settled = !e.anyDegraded()
	}
	for _, h := range e.healths {
		e.say("cluster: settle %s: OK", shortDuration(h.settle))
	}
	if err := e.paused(ctx, Running, "", nil); err != nil {
		return err
	}
	e.say("run: resumed")
	return nil
}

// pauseEnds stops the paused run at where, for obs, which its record keeps, so every node stops at
// its next safe point. pauseMu is held.
func (e *Engine) pauseEnds(where string, obs HealthObservation) error {
	e.mu.Lock()
	e.rec.Health = &obs
	e.pausedOut = &PausedError{ID: e.rec.ID, At: where, Health: obs}
	e.mu.Unlock()
	return e.pausedOut
}

// paused records the run in state, for why with obs, and saves the record.
func (e *Engine) paused(ctx context.Context, state RunState, why string, obs *HealthObservation) error {
	e.mu.Lock()
	e.rec.State, e.rec.Reason, e.rec.Health = state, why, obs
	e.mu.Unlock()
	return e.save(ctx)
}

// anyDegraded reports whether a cluster health is degraded unexpectedly.
func (e *Engine) anyDegraded() bool {
	return slices.ContainsFunc(e.healths, func(h *health) bool {
		_, ok := h.degraded()
		return ok
	})
}

// longestSettle is the longest settle of the run's cluster healths.
func (e *Engine) longestSettle() time.Duration {
	var d time.Duration
	for _, h := range e.healths {
		d = max(d, h.settle)
	}
	return d
}

// gateTimeout is the error of a gate whose phase pauses the run on its timeout: obs is the gate's
// last answer. afterActions is set for the gates run again after the phase's actions, which hold
// the node already, so the run fails rather than pauses.
type gateTimeout struct {
	err          error
	obs          HealthObservation
	afterActions bool
}

func (g *gateTimeout) Error() string { return g.err.Error() }
func (g *gateTimeout) Unwrap() error { return g.err }

// gateAnswer is the last answer of a gate that err ended, as an observation.
func gateAnswer(err error) HealthObservation {
	if a, ok := errors.AsType[hookAnswer](err); ok && a.resp != nil {
		return observed(a.resp)
	}
	return HealthObservation{Result: "FAILED", Message: err.Error()}
}

// holdAt holds the node for the phase at its safe point, unless it is held already: it pauses
// first while the cluster is degraded, and a gate's timeout in a phase that pauses on one pauses
// there and runs the phase again once health settled, until the pauses lasted MaxPause.
func (e *Engine) holdAt(ctx context.Context, n *node, p Phase) error {
	// A node held already, as one whose image a reboot's hold activated, is at no safe point.
	if n.held {
		return e.hold(ctx, n, p)
	}
	where := fmt.Sprintf("before %s's hold", n.name)
	var since time.Time
	for {
		if err := e.safePoint(ctx, where); err != nil {
			return err
		}
		err := e.hold(ctx, n, p)
		gt, timedOut := errors.AsType[*gateTimeout](err)
		if !timedOut || gt.afterActions {
			return err
		}
		if since.IsZero() {
			since = time.Now()
		}
		gt.obs.Since = since
		if err := e.pause(ctx, PausedGateTimeout, gt.obs, where, e.maxPause()-time.Since(since)); err != nil {
			return err
		}
	}
}
