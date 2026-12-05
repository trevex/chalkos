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

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// DefaultHealthInterval is how often a run looks at its cluster's health when the descriptor
// gives no interval.
const DefaultHealthInterval = 10 * time.Second

// The reasons of the unhealthy looks the engine finds itself.
var (
	reasonExpectFailed   = reason.Reason{Domain: reason.Core, Name: "EXPECT_FAILED"}.String()
	reasonNodesUnhealthy = reason.Reason{Domain: reason.Core, Name: "NODES_UNHEALTHY"}.String()
)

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
	// said is the health the trail said last, as "OK".
	said    string
	windows []*window
	// changed is closed, and replaced, after each look.
	changed  chan struct{}
	attempts uint32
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
		vars, err := h.expectVars(facts, h.target())
		ok := false
		if err == nil {
			ok, err = h.p.c.Bool(orchestration.PlaceExpect, expr, vars)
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
		resp, err := h.call(ctx, conn, step, s, name)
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
	if err != nil {
		return failed(err)
	}
	for _, resp := range answers {
		switch resp.Result {
		case hookv1.RunResponse_RESULT_OK:
			merge(facts, resp.Facts.AsMap())
		case hookv1.RunResponse_RESULT_DENIED:
			return HealthObservation{Result: "DENIED", Reason: resp.Reason.GetDomain() + "/" + resp.Reason.GetReason(), Message: resp.Message}, false
		default:
			return HealthObservation{Result: strings.TrimPrefix(resp.Result.String(), "RESULT_"), Message: resp.Message}, false
		}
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

// call calls the health hook s once on node, about node, for the step.
func (h *health) call(ctx context.Context, conn *client.Conn, step string, s orchestration.Step, node string) (*hookv1.RunResponse, error) {
	in, err := h.p.args(s, node, node)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.attempts++
	attempt := h.attempts
	h.mu.Unlock()
	return hookv1connect.NewHookServiceClient(conn.RPC()).Run(ctx, &hookv1.RunRequest{
		Hook: s.Hook, Cluster: h.e.Nodes.Cluster().Name(), Run: h.e.runID(), Step: step, Target: node, Args: in, Attempt: attempt,
	})
}

// nodes counts the nodes of the flavor's cluster outside the run's current wave that the engine
// finds unhealthy itself: unreachable, or whose boot was not found healthy. More than
// tolerate.maxUnhealthyNodes is unhealthy, naming them.
func (h *health) nodes(ctx context.Context) (HealthObservation, bool) {
	current := h.e.current()
	var bad []string
	for _, name := range h.p.clusterNodes() {
		if slices.Contains(current, name) {
			continue
		}
		var st *nodev1.StatusResponse
		err := h.e.Nodes.Call(ctx, name, flavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
			return conn.Status(ctx, &nodev1.StatusRequest{})
		}))
		switch boot := st.GetBoot(); {
		case err != nil:
			bad = append(bad, name+" is unreachable")
		case boot.GetError() != "":
			bad = append(bad, name+"'s boot is unknown")
		case !boot.GetBlessed():
			bad = append(bad, name+"'s boot was not found healthy")
		}
	}
	if limit := h.p.d.Health.Tolerate.MaxUnhealthyNodes; len(bad) > limit {
		return HealthObservation{Result: "DENIED", Reason: reasonNodesUnhealthy, Message: fmt.Sprintf("%s; %d tolerated", strings.Join(bad, ", "), limit)}, false
	}
	return HealthObservation{}, true
}

// target is the node health's expect sees as target: the first node of the flavor in the run's
// current wave; none outside a wave.
func (h *health) target() map[string]any {
	for _, name := range h.e.current() {
		if n := h.e.nodes[name]; n != nil && n.policy == Policy(h.p) {
			return h.p.nodeVars(name)
		}
	}
	return map[string]any{}
}

// expectVars are the variables of health's expect and an expectDegraded's when.
func (h *health) expectVars(facts, target map[string]any) (map[string]any, error) {
	cluster, err := h.p.clusterVars()
	if err != nil {
		return nil, err
	}
	return map[string]any{"facts": facts, "target": target, "cluster": cluster, "flags": h.p.flags}, nil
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
// or another unhealthy answer, or the use of the window that covers it.
func (h *health) note(at time.Time, ok bool, obs HealthObservation, facts map[string]any) {
	expected, line := false, ""
	if !ok {
		expected, line = h.expected(obs, facts, at)
	}
	h.mu.Lock()
	if !h.looked || ok != h.ok {
		h.since = at
	}
	h.looked, h.lookedAt, h.ok, h.unexpected = true, at, ok, !ok && !expected
	state := "OK"
	if !ok {
		obs.Since = h.since
		h.last = obs
		state = obs.String()
	}
	say := !expected && state != h.said
	if !expected {
		h.said = state
	}
	close(h.changed)
	h.changed = make(chan struct{})
	h.mu.Unlock()
	if line != "" {
		h.e.say("%s", line)
	}
	if say {
		h.e.say("cluster: health %s", state)
	}
}

// expected reports whether an open window covers the unhealthy look: one within its limit whose
// when holds over the look's facts with its node as target. line says the window's use when its
// message changed.
func (h *health) expected(obs HealthObservation, facts map[string]any, now time.Time) (bool, string) {
	h.mu.Lock()
	windows := slices.Clone(h.windows)
	h.mu.Unlock()
	for _, w := range windows {
		elapsed := now.Sub(w.start)
		if elapsed > w.limit {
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
		if same {
			return true, ""
		}
		return true, fmt.Sprintf("%s: expected degradation: %s, %s of %s", w.node, obs.Message, shortDuration(elapsed.Round(time.Second)), shortDuration(w.limit))
	}
	return false, ""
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

// run looks every interval until ctx ends.
func (h *health) run(ctx context.Context) {
	for {
		at := time.Now()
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

// await waits, from look to look, until a look that started after after finds health OK
// continuously for settle, or, with pausing, a degradation no window covers, which it reports.
func (h *health) await(ctx context.Context, after time.Time, pausing bool) (degraded bool, err error) {
	for {
		h.mu.Lock()
		fresh := h.looked && h.lookedAt.After(after)
		settled := fresh && h.ok && time.Since(h.since) >= h.settle
		degraded := fresh && !h.ok && h.unexpected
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

// awaitSettled waits until a look that started after after finds health OK continuously for
// settle, or ctx ends.
func (h *health) awaitSettled(ctx context.Context, after time.Time) error {
	_, err := h.await(ctx, after, false)
	return err
}

// degraded is the last unhealthy observation no window covers; false while health is OK.
func (h *health) degraded() (HealthObservation, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last, h.looked && !h.ok && h.unexpected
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
