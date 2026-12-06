package engine

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// DefaultHealthInterval is how often a run looks at its cluster's health when the descriptor
// gives no interval.
const DefaultHealthInterval = 10 * time.Second

// The reasons of the unhealthy looks the engine finds itself.
var (
	reasonExpectFailed   = reason.Reason{Domain: reason.Core, Name: "EXPECT_FAILED"}.String()
	reasonNodesUnhealthy = reason.Reason{Domain: reason.Core, Name: "NODES_UNHEALTHY"}.String()
)

// reasonOf is a denial's reason as domain/REASON.
func reasonOf(resp *hookv1.RunResponse) string {
	return resp.Reason.GetDomain() + "/" + resp.Reason.GetReason()
}

// observed is a hook's answer as an observation: its result without the enum's prefix, a
// denial's reason and its message.
func observed(resp *hookv1.RunResponse) HealthObservation {
	obs := HealthObservation{Result: strings.TrimPrefix(resp.Result.String(), "RESULT_"), Message: resp.Message}
	if resp.Result == hookv1.RunResponse_RESULT_DENIED {
		obs.Reason = reasonOf(resp)
	}
	return obs
}

// String is the observation as the trail says it, as `DENIED acmedb/LAGGING "behind"`.
func (o HealthObservation) String() string {
	words := []string{o.Result}
	if o.Reason != "" {
		words = append(words, o.Reason)
	}
	if o.Message != "" {
		words = append(words, fmt.Sprintf("%q", o.Message))
	}
	return strings.Join(words, " ")
}

// health evaluates a descriptor's cluster health: its hooks on the nodes their on picks, an
// on.anyOf's pinned as any step's choice, their facts merged, the nodes outside the run's current
// wave counted, and expect over the facts. It looks every interval while the run runs and keeps
// the last look; a look that an expectDegraded window covers is no degradation.
type health struct {
	e        *Engine
	p        *descriptorPolicy
	interval time.Duration
	settle   time.Duration

	mu sync.Mutex
	// looked is set once a look was noted, which started at lookedAt; ok is the last look's verdict
	// and since when health has been so; last the last unhealthy observation, unexpected whether no
	// window covered it.
	looked, ok bool
	lookedAt   time.Time
	since      time.Time
	last       HealthObservation
	unexpected bool
	// excusedUntil is the end of the window that covered the last unhealthy look.
	excusedUntil time.Time
	// said is the health the trail said last, as "OK".
	said    string
	windows []*window
	// changed is closed, and replaced, after each look.
	changed chan struct{}
}

// window is the degradation a phase of a node expects: looks its when holds for, from the phase's
// start for at most limit, are no degradation.
type window struct {
	node, phase, when string
	limit             time.Duration
	start             time.Time
	// said is the message the trail said of the window last.
	said string
}

// newHealth is the cluster health of the descriptor; nil when it names no cluster health hooks.
func newHealth(e *Engine, p *descriptorPolicy) *health {
	h := p.d.Health
	if h == nil || len(h.Cluster) == 0 {
		return nil
	}
	return &health{
		e: e, p: p, interval: cmp.Or(time.Duration(h.Interval), DefaultHealthInterval),
		settle: time.Duration(h.Settle), changed: make(chan struct{}),
	}
}

// look evaluates health once: each hook's answer, the nodes outside the current wave, then
// expect over the hooks' facts. A hook that answers RETRY or DENIED, or that failed, makes health
// unhealthy with its answer.
func (h *health) look(ctx context.Context) (bool, HealthObservation, map[string]any) {
	facts := map[string]any{}
	for i, s := range h.p.d.Health.Cluster {
		if obs, ok := h.ask(ctx, i, s, facts); !ok {
			return false, obs, facts
		}
	}
	if obs, ok := h.nodes(ctx); !ok {
		return false, obs, facts
	}
	if expr := h.p.d.Health.Expect; expr != "" {
		vars, err := h.expectVars(facts, nil)
		ok := false
		if err == nil {
			ok, err = h.p.c.Bool(orchestration.PlaceHealth, expr, vars)
		}
		switch {
		case err != nil:
			return false, HealthObservation{Result: "FAILED", Reason: reasonExpectFailed, Message: fmt.Sprintf("health.expect: %v", err)}, facts
		case !ok:
			return false, HealthObservation{Result: "DENIED", Reason: reasonExpectFailed, Message: expr}, facts
		}
	}
	return true, HealthObservation{Result: "OK"}, facts
}

// ask calls the i-th health hook s on the node its on.anyOf picks, or on each node of its on.each,
// and merges the facts of OK answers into facts: lists of one key concatenate, else the first
// answer's value stays. It reports the first answer that is not OK.
func (h *health) ask(ctx context.Context, i int, s orchestration.Step, facts map[string]any) (HealthObservation, bool) {
	step := fmt.Sprintf("health/%s/cluster[%d]/%s", h.p.flavor, i, s.Hook)
	failed := func(err error) (HealthObservation, bool) {
		obs := HealthObservation{Result: "FAILED", Message: err.Error()}
		if client.IsReason(err, reason.HookFailed) {
			obs.Reason = reason.HookFailed.String()
		}
		return obs, false
	}
	names, err := h.on(s)
	if err != nil {
		return failed(err)
	}
	if len(names) == 0 {
		return failed(fmt.Errorf("no node of the cluster is one of %s's on %q", s.Hook, cmp.Or(s.On.AnyOf, s.On.Each)))
	}
	var answers []*hookv1.RunResponse
	call := func(name string, conn *client.Conn) error {
		resp, err := h.p.run(ctx, conn, s, step, name, name)
		if err == nil {
			answers = append(answers, resp)
		}
		return err
	}
	if s.On.AnyOf != "" {
		// A node not reached is passed over for the next.
		_, err = h.e.viaNodes(ctx, step, false, names, func(err error) bool { return !client.FromNode(err) }, call)
	} else {
		for _, name := range names {
			if err = h.e.call(ctx, name, func(conn *client.Conn) error { return call(name, conn) }); err != nil {
				break
			}
		}
	}
	// The facts of the answers before a failure stay, so an expected degradation can match them.
	for _, resp := range answers {
		if resp.Result != hookv1.RunResponse_RESULT_OK {
			return observed(resp), false
		}
		merge(facts, resp.Facts.AsMap())
	}
	if err != nil {
		return failed(err)
	}
	return HealthObservation{}, true
}

// merge adds the facts of an answer to facts: a list under a key facts has a list under too is
// appended to it; another key facts has keeps its value.
func merge(facts, answer map[string]any) {
	for _, k := range slices.Sorted(maps.Keys(answer)) {
		have, ok := facts[k]
		if !ok {
			facts[k] = answer[k]
			continue
		}
		a, okA := have.([]any)
		b, okB := answer[k].([]any)
		if okA && okB {
			facts[k] = append(slices.Clone(a), b...)
		}
	}
}

// on are the nodes the health hook s runs on, by name: those of the flavor's cluster its on.anyOf
// or on.each holds for, and its when, each node its own target.
func (h *health) on(s orchestration.Step) ([]string, error) {
	var names []string
	for _, name := range h.p.clusterNodes() {
		vars, err := h.p.stepVars(name, name)
		if err != nil {
			return nil, err
		}
		for _, expr := range []string{cmp.Or(s.On.AnyOf, s.On.Each), s.When} {
			if expr == "" {
				continue
			}
			ok, err := h.p.c.Bool(orchestration.PlaceStep, expr, vars)
			if err != nil {
				return nil, fmt.Errorf("%s: %s %q: %w", name, s.Hook, expr, err)
			}
			if !ok {
				vars = nil
				break
			}
		}
		if vars != nil {
			names = append(names, name)
		}
	}
	return names, nil
}

// nodes counts the nodes of the flavor's cluster outside the run's current wave that the engine
// finds unhealthy itself: unreachable, or whose boot was not found healthy, each asked at once.
// More than tolerate.maxUnhealthyNodes is unhealthy, naming them.
func (h *health) nodes(ctx context.Context) (HealthObservation, bool) {
	current := h.e.current()
	names := slices.DeleteFunc(h.p.clusterNodes(), func(name string) bool { return slices.Contains(current, name) })
	found := make([]string, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			var st *nodev1.StatusResponse
			err := h.e.Nodes.Call(ctx, name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
				return conn.Status(ctx, &nodev1.StatusRequest{})
			}))
			switch boot := st.GetBoot(); {
			case err != nil:
				found[i] = name + " is unreachable"
			case boot.GetError() != "":
				found[i] = name + "'s boot is unknown"
			case !boot.GetBlessed():
				found[i] = name + "'s boot was not found healthy"
			}
		})
	}
	wg.Wait()
	// A node a wave took meanwhile may be rebooting already.
	current = h.e.current()
	for i, name := range names {
		if slices.Contains(current, name) {
			found[i] = ""
		}
	}
	bad := slices.DeleteFunc(found, func(s string) bool { return s == "" })
	if limit := h.p.d.Health.Tolerate.MaxUnhealthyNodes; len(bad) > limit {
		return HealthObservation{Result: "DENIED", Reason: reasonNodesUnhealthy, Message: fmt.Sprintf("%s; %d tolerated", strings.Join(bad, ", "), limit)}, false
	}
	return HealthObservation{}, true
}

// expectVars are the variables of health's expect, and with target those of an expectDegraded's
// when.
func (h *health) expectVars(facts, target map[string]any) (map[string]any, error) {
	cluster, err := h.p.clusterVars()
	if err != nil {
		return nil, err
	}
	vars := map[string]any{"facts": facts, "cluster": cluster, "flags": h.p.flags}
	if target != nil {
		vars["target"] = target
	}
	return vars, nil
}

// current are the nodes of the run's current wave.
func (e *Engine) current() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rec == nil {
		return nil
	}
	return slices.Clone(e.rec.Current)
}

// note keeps the verdict of a look that started at, and says what changed: health that turned OK
// or another unhealthy answer, or the use of the window that covers it. It says so before it
// keeps the verdict and wakes the waiters, so the trail has the health line before what a waiter
// says of it, such as a pause. Looks are noted one at a time: the preflight's, then the run's.
func (h *health) note(at time.Time, ok bool, obs HealthObservation, facts map[string]any) {
	var excused time.Time
	line := ""
	if !ok {
		excused, line = h.expected(obs, facts, at)
	}
	expected := !excused.IsZero()
	h.mu.Lock()
	since := h.since
	if !h.looked || ok != h.ok {
		since = at
	}
	state := "OK"
	if !ok {
		obs.Since = since
		state = obs.String()
	}
	say := !expected && state != h.said
	h.mu.Unlock()
	if line != "" {
		h.e.say("%s", line)
	}
	if say {
		h.e.say("cluster: health %s", state)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.since = since
	h.looked, h.lookedAt, h.ok, h.unexpected, h.excusedUntil = true, at, ok, !ok && !expected, excused
	if !ok {
		h.last = obs
	}
	if !expected {
		h.said = state
	}
	close(h.changed)
	h.changed = make(chan struct{})
}

// expected is the end of the open window that covers the unhealthy look of now, zero when none
// does: one within its limit, from its start on, whose when holds over the look's facts with its
// node as target. line says the window's use when its message changed.
func (h *health) expected(obs HealthObservation, facts map[string]any, now time.Time) (time.Time, string) {
	h.mu.Lock()
	windows := slices.Clone(h.windows)
	h.mu.Unlock()
	for _, w := range windows {
		// A look that started before the window opened saw the cluster before the phase.
		elapsed := now.Sub(w.start)
		if elapsed < 0 || elapsed > w.limit {
			continue
		}
		vars, err := h.expectVars(facts, h.p.nodeVars(w.node))
		if err != nil {
			continue
		}
		if ok, err := h.p.c.Bool(orchestration.PlaceExpect, w.when, vars); err != nil || !ok {
			continue
		}
		h.mu.Lock()
		same := w.said == obs.Message
		w.said = obs.Message
		h.mu.Unlock()
		end := w.start.Add(w.limit)
		if same {
			return end, ""
		}
		return end, fmt.Sprintf("%s: expected degradation: %s, %s of %s", w.node, obs.Message, shortDuration(elapsed.Round(time.Second)), shortDuration(w.limit))
	}
	return time.Time{}, ""
}

// open opens the window of the node's phase, unless it is open already.
func (h *health) open(node, phase string, ed *orchestration.ExpectDegraded) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.ContainsFunc(h.windows, func(w *window) bool { return w.node == node && w.phase == phase }) {
		return
	}
	h.windows = append(h.windows, &window{node: node, phase: phase, when: ed.When, limit: time.Duration(ed.For), start: time.Now()})
}

// close closes the windows of the nodes, after the settle that follows them.
func (h *health) close(nodes []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.windows = slices.DeleteFunc(h.windows, func(w *window) bool { return slices.Contains(nodes, w.node) })
}

// run looks every interval until ctx ends. Between waves, as while the run settles or pauses
// there, it reads the cluster's nodes again first, so the hooks' on sees the roles as they are.
func (h *health) run(ctx context.Context) {
	for {
		at := time.Now()
		if len(h.e.current()) == 0 {
			h.e.refresh(ctx)
		}
		ok, obs, facts := h.look(ctx)
		if ctx.Err() != nil {
			return
		}
		h.note(at, ok, obs, facts)
		t := time.NewTimer(h.interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// await waits, from look to look, until looks after after found health OK continuously for
// settle since after, or since health turned OK when that is later; or, with pausing, until a look
// finds a degradation no window covers, which it reports.
func (h *health) await(ctx context.Context, after time.Time, pausing bool) (degraded bool, err error) {
	for {
		// A wait that ended accepts no look that came with its end.
		if ctx.Err() != nil {
			return false, context.Cause(ctx)
		}
		h.mu.Lock()
		fresh := h.looked && h.lookedAt.After(after)
		settled := fresh && h.ok && time.Since(later(h.since, after)) >= h.settle
		degraded := fresh && h.degradedLocked()
		changed := h.changed
		h.mu.Unlock()
		switch {
		case settled:
			return false, nil
		case pausing && degraded:
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, context.Cause(ctx)
		case <-changed:
		}
	}
}

// later is the later of two times.
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// awaitSettled waits until looks after after found health OK continuously for settle since then,
// or ctx ends.
func (h *health) awaitSettled(ctx context.Context, after time.Time) error {
	_, err := h.await(ctx, after, false)
	return err
}

// degraded is the last unhealthy observation no window covers, or no longer covers as the window
// ended since; false while health is OK.
func (h *health) degraded() (HealthObservation, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last, h.degradedLocked()
}

// degradedLocked is degraded's verdict; h.mu is held.
func (h *health) degradedLocked() bool {
	return h.looked && !h.ok && (h.unexpected || time.Now().After(h.excusedUntil))
}

// shortDuration is d as the trail says it, without zero units at its end: "15m", "2m14s".
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
