package chalkctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/types/known/timestamppb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// timeSync is a TimeSync document of the server given, to make n1's config another version.
func timeSync(host string) string {
	return "apiVersion: time.chalkos.dev/v1alpha1\nkind: TimeSync\nmetadata: {name: default}\nspec: {servers: [{host: " + host + "}]}\n"
}

// rewriteTrial changes the fields of the trial record of a node installedNode made, as chalkd
// writes them, such as one a rollback at the deadline left.
func rewriteTrial(t *testing.T, s *chalkd.Server, fields map[string]any) {
	t.Helper()
	path := filepath.Join(s.Paths.StateDir, "chalkd", "trial")
	r := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range fields {
		r[k] = v
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data))
}

// TestApplyConfigOnTrial confirms a config on trial once the node is healthy, and a trial left open
// with --no-confirm holds back other deliveries until config confirm or config rollback ends it.
func TestApplyConfigOnTrial(t *testing.T) {
	ta := newTestApp(t)
	ta.pollInterval = 20 * time.Millisecond
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	run := ta.runner(addr)
	contains := func(lines ...string) {
		t.Helper()
		for _, line := range lines {
			if !strings.Contains(ta.stdout.String(), line) {
				t.Errorf("output lacks %q:\n%s", line, ta.stdout)
			}
		}
	}
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	first := ta.configVersion(t)
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp.lan"))
	second := ta.configVersion(t)
	if err := run("config", "apply", "n1", "--try", "1m"); err != nil {
		t.Fatalf("%v\n%s", err, ta.stdout)
	}
	contains("n1: delivering config "+second+" on trial until ",
		"n1 runs config "+second+" on trial; it rolls back to config "+first+" by itself unless confirmed within 1m0s",
		"n1: waiting for a new connection and the node's health to confirm config "+second,
		"n1 keeps config "+second+": the trial is confirmed")
	// The confirmation came over a connection of its own, not the delivery's.
	applied, confirmed := ta.remotes("ApplyConfig"), ta.remotes("ConfirmConfig")
	if len(applied) != 2 || len(confirmed) == 0 || slices.Contains(applied, confirmed[len(confirmed)-1]) {
		t.Errorf("deliveries from %q, confirmations from %q", applied, confirmed)
	}
	if err := run("config", "apply", "n1", "--try", "1m"); err == nil || !strings.Contains(err.Error(), "n1 runs config "+second+" already; --try needs a config that changes it") {
		t.Errorf("--try with the running config: %v", err)
	}

	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp2.lan"))
	third := ta.configVersion(t)
	if err := run("config", "apply", "n1", "--try", "1m", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	contains(engine.EndTrialHint("n1"))
	if err := run("status", "n1"); err != nil {
		t.Fatal(err)
	}
	contains("config " + third + " on trial until ")
	contains(": it rolls back to config " + second + " unless config confirm confirms it")
	if err := run("config", "apply", "n1"); err == nil || !strings.Contains(err.Error(), "n1 runs config "+third+" on trial until ") || !strings.Contains(err.Error(), "confirm it with chalkctl config confirm n1, or roll it back with chalkctl config rollback n1, first") {
		t.Errorf("a delivery during the trial: %v", err)
	}
	if err := run("config", "apply", "n1", "--diff"); err != nil {
		t.Errorf("--diff during the trial: %v", err)
	}
	if err := run("config", "confirm", "n1"); err != nil {
		t.Fatal(err)
	}
	contains("n1 keeps config " + third + ": the trial is confirmed")
	recordedTrialEnd(t, ta, "n1", engine.Done, engine.Succeeded)
	if err := run("config", "confirm", "n1"); err == nil || !strings.Contains(err.Error(), "n1 has no open trial to confirm; it runs config "+third) {
		t.Errorf("confirm without a trial: %v", err)
	}

	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp3.lan"))
	fourth := ta.configVersion(t)
	if err := run("config", "apply", "n1", "--try", "1m", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	if err := run("config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
	contains("n1 runs config "+third+" again; config "+fourth+" is its previous one now", "n1: the trial of config "+fourth+" ended")
	recordedTrialEnd(t, ta, "n1", engine.Pending, engine.RolledBack)
	if v, _ := slot.Version(slotOf(t, s)); v != third {
		t.Errorf("the node runs %s, want %s", v, third)
	}
	if err := run("config", "apply", "n1"); err != nil {
		t.Errorf("a delivery after the trial ended: %v", err)
	}
}

// recordedTrialEnd fails unless the cluster's run record has the node called name in state and the run in
// run, as config confirm or config rollback leave the run that left the node's trial open.
func recordedTrialEnd(t *testing.T, ta *testApp, name string, state engine.NodeState, run engine.RunState) {
	t.Helper()
	rec, err := engine.ReadRecord(filepath.Join(ta.dir, "runs"), "lab")
	if err != nil || rec == nil {
		t.Fatalf("the run record: %v, %v", rec, err)
	}
	var nr *engine.NodeRecord
	for _, st := range rec.Plan {
		if st.Nodes[name] != nil {
			nr = st.Nodes[name]
		}
	}
	if nr == nil || nr.State != state || nr.Step != "" || rec.State != run {
		t.Errorf("run %s, node %+v; want run %s, node %s", rec.State, nr, run, state)
	}
}

// TestApplyConfigOnTrialUnconfirmed: a node not found healthy within its trial rolls the config
// back by itself at the deadline; chalkctl says so and fails with the reason.
func TestApplyConfigOnTrialUnconfirmed(t *testing.T) {
	defer func(m time.Duration) { minTrial = m }(minTrial)
	minTrial = time.Second
	ta := newTestApp(t)
	ta.pollInterval = 50 * time.Millisecond
	s, _ := installedNode(t, ta, []byte(`{}`))
	s.Healthy = func(context.Context, []string) error { return errors.New("units failed: demo.service") }
	addr := ta.startNode(t, s)
	run := ta.runner(addr)
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	first := ta.configVersion(t)
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp.lan"))
	second := ta.configVersion(t)
	err := run("config", "apply", "n1", "--try", "1s")
	if err == nil || !strings.Contains(err.Error(), "n1: config "+second+" was not confirmed within its trial: ") || !strings.Contains(err.Error(), "the node is not healthy: units failed: demo.service") {
		t.Fatalf("an unconfirmed trial = %v\n%s", err, ta.stdout)
	}
	if !strings.Contains(ta.stdout.String(), "n1 rolled back to config "+first+" at the trial's deadline") {
		t.Errorf("output lacks the rollback:\n%s", ta.stdout)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != first {
		t.Errorf("the node runs %s, want %s", v, first)
	}
}

// holdAnswer has the node carry out each request for the procedure, then drop the connection
// without an answer, as a config that cuts chalkctl off does, or, with late, answer only once
// chalkctl stopped waiting for it.
func holdAnswer(procedure string, late bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/"+procedure) {
				next.ServeHTTP(w, r)
				return
			}
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r.WithContext(context.WithoutCancel(r.Context())))
			if !late {
				panic(http.ErrAbortHandler)
			}
			<-r.Context().Done()
			maps.Copy(w.Header(), rec.Header())
			w.WriteHeader(rec.Code)
			w.Write(rec.Body.Bytes())
		})
	}
}

// refuse has the node refuse each request for the procedure with err.
func refuse(procedure string, err *connect.Error) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/"+procedure) {
				next.ServeHTTP(w, r)
				return
			}
			connecthttp.NewErrorWriter().Write(w, r, err)
		})
	}
}

// trialNode serves n1, which runs the cluster files' config, lets --try take a second, and has
// the cluster files give n1 a second config. It returns the node, a run of chalkctl against it,
// and the versions of the first config and the second.
func trialNode(t *testing.T, ta *testApp) (s *chalkd.Server, run func(ctx context.Context, args ...string) error, first, second string) {
	t.Helper()
	m := minTrial
	t.Cleanup(func() { minTrial = m })
	minTrial = time.Second
	ta.pollInterval = 20 * time.Millisecond
	s, _ = installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	run = func(ctx context.Context, args ...string) error {
		ta.stdout.Reset()
		return ta.run(ctx, ta.args(args, addr))
	}
	if err := run(context.Background(), "config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	first = ta.configVersion(t)
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp.lan"))
	return s, run, first, ta.configVersion(t)
}

// TestApplyConfigOnTrialAnswerLost: a delivery on trial whose answer is lost or late is not
// confirmed; chalkctl waits for the node to roll it back and fails.
func TestApplyConfigOnTrialAnswerLost(t *testing.T) {
	for name, late := range map[string]bool{"dropped": false, "late": true} {
		t.Run(name, func(t *testing.T) {
			ta := newTestApp(t)
			s, run, first, second := trialNode(t, ta)
			ta.setWrap(holdAnswer("ApplyConfig", late))
			err := run(context.Background(), "config", "apply", "n1", "--try", "1s")
			if err == nil || !strings.Contains(err.Error(), "n1: config "+second+" was not confirmed within its trial: the answer to its delivery did not come: ") {
				t.Fatalf("a delivery on trial whose answer was lost = %v\n%s", err, ta.stdout)
			}
			if strings.Contains(err.Error(), "failed_precondition") || strings.Contains(ta.stdout.String(), "waiting") {
				t.Errorf("chalkctl tried to confirm config %s: %v\n%s", second, err, ta.stdout)
			}
			for _, want := range []string{"n1: delivering config " + second + " on trial until ", "n1 rolled back to config " + first + " at the trial's deadline"} {
				if !strings.Contains(ta.stdout.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, ta.stdout)
				}
			}
			if v, _ := slot.Version(slotOf(t, s)); v != first {
				t.Errorf("the node runs %s, want %s", v, first)
			}
		})
	}
}

// TestTrialRolledBackBeforeTheRun: a node that rolled its trial back by itself at the deadline,
// just before chalkctl's own rollback reached it, refuses that rollback. chalkctl says the trial
// was rolled back, without a warning, and the run ends RolledBack, with nothing to resume.
func TestTrialRolledBackBeforeTheRun(t *testing.T) {
	ta := newTestApp(t)
	s, run, first, second := trialNode(t, ta)
	var delivered atomic.Bool
	ta.setWrap(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/ApplyConfig"):
				defer delivered.Store(true)
			// After the delivery, the flavor's check never finds the node serving, so chalkctl
			// waits until the deadline and then rolls the trial back itself.
			case strings.HasSuffix(r.URL.Path, "/Info") && delivered.Load():
				connecthttp.NewErrorWriter().Write(w, r, connect.NewError(connect.CodeUnavailable, "not serving"))
				return
			// The node rolls back first, as at its own deadline.
			case strings.HasSuffix(r.URL.Path, "/RollbackConfig"):
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				own := r.Clone(context.WithoutCancel(r.Context()))
				own.Body = io.NopCloser(bytes.NewReader(body))
				next.ServeHTTP(httptest.NewRecorder(), own)
				r.Body = io.NopCloser(bytes.NewReader(body))
			}
			next.ServeHTTP(w, r)
		})
	})
	err := run(context.Background(), "config", "apply", "n1", "--try", "1s")
	if err == nil || !strings.Contains(err.Error(), "n1: config "+second+" was not confirmed within its trial: ") {
		t.Fatalf("a trial the node rolled back = %v\n%s", err, ta.stdout)
	}
	if strings.Contains(err.Error(), "continues it") || strings.Contains(ta.stderr.String(), "rolling config") {
		t.Errorf("a rolled back trial is resumable or warned of:\n%v\n%s", err, ta.stderr)
	}
	if !strings.Contains(ta.stdout.String(), "n1 rolled back to config "+first+" at the trial's deadline") {
		t.Errorf("output lacks the rollback:\n%s", ta.stdout)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != first {
		t.Errorf("the node runs %s, want %s", v, first)
	}
	records, _ := filepath.Glob(filepath.Join(ta.dir, "runs", "*.json"))
	if len(records) != 1 {
		t.Fatalf("run records %v", records)
	}
	rec, err := engine.ReadRecord(filepath.Join(ta.dir, "runs"), strings.TrimSuffix(filepath.Base(records[0]), ".json"))
	if err != nil || rec.State != engine.RolledBack || rec.Unfinished() || rec.Plan[0].Nodes["n1"].State != engine.Pending {
		t.Errorf("the run's record: %+v, %v", rec, err)
	}
}

// TestConfirmAnswerLate: a confirmation the node carried out, whose answer came after chalkctl
// stopped waiting at the deadline, is found in the node's status and reported as confirmed.
func TestConfirmAnswerLate(t *testing.T) {
	ta := newTestApp(t)
	s, run, _, second := trialNode(t, ta)
	ta.setWrap(holdAnswer("ConfirmConfig", true))
	if err := run(context.Background(), "config", "apply", "n1", "--try", "1s"); err != nil {
		t.Fatalf("%v\n%s", err, ta.stdout)
	}
	if want := "n1 keeps config " + second + ": the trial is confirmed"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, ta.stdout)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != second {
		t.Errorf("the node runs %s, want %s", v, second)
	}
}

// TestConfirmInterrupted: chalkctl stopped while it waits to confirm leaves the trial open, and
// says until when and how to end it.
func TestConfirmInterrupted(t *testing.T) {
	ta := newTestApp(t)
	_, run, _, second := trialNode(t, ta)
	// chalkctl is interrupted once it asks for the confirmation, which the node refuses meanwhile.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	unhealthy := refuse("ConfirmConfig", connect.NewError(connect.CodeUnavailable, "the node is not healthy: units failed: demo.service"))
	ta.setWrap(func(next http.Handler) http.Handler {
		h := unhealthy(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/ConfirmConfig") {
				cancel()
			}
			h.ServeHTTP(w, r)
		})
	})
	err := run(ctx, "config", "apply", "n1", "--try", "1m")
	if err == nil || !strings.Contains(err.Error(), "; n1 runs config "+second+" on trial until ") || !strings.Contains(err.Error(), "; "+engine.EndTrialHint("n1")) {
		t.Errorf("an interrupted confirmation = %v\n%s", err, ta.stdout)
	}
}

// TestConfirmRefused: a confirmation the node refuses for good, or fails with an internal error
// other than an unreadable record, ends the attempts and leaves the trial open; chalkctl says when
// the node rolls back and how to end the trial before.
func TestConfirmRefused(t *testing.T) {
	for _, err := range []*connect.Error{
		connect.NewError(connect.CodeFailedPrecondition, "the trial is of config x, not y"),
		connect.NewError(connect.CodeInternal, "end the trial: remove chalkd/trial: read-only file system"),
	} {
		ta := newTestApp(t)
		_, run, _, _ := trialNode(t, ta)
		ta.setWrap(refuse("ConfirmConfig", err))
		got := run(context.Background(), "config", "apply", "n1", "--try", "1m")
		if got == nil || !strings.Contains(got.Error(), err.Message()+"; it rolls back at ") || !strings.Contains(got.Error(), " unless confirmed; "+engine.EndTrialHint("n1")) {
			t.Errorf("a confirmation that fails with %v = %v\n%s", err, got, ta.stdout)
		}
	}
}

// spoilTrial has the node carry out each request for the procedure after it made the record of
// its trial unreadable; with drop, it does so after the request and drops the connection without
// an answer.
func spoilTrial(s *chalkd.Server, procedure string, drop bool) func(http.Handler) http.Handler {
	spoil := func() { os.WriteFile(filepath.Join(s.Paths.StateDir, "chalkd", "trial"), []byte("{"), 0o600) }
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case !strings.HasSuffix(r.URL.Path, "/"+procedure):
				next.ServeHTTP(w, r)
			case drop:
				next.ServeHTTP(httptest.NewRecorder(), r.WithContext(context.WithoutCancel(r.Context())))
				spoil()
				panic(http.ErrAbortHandler)
			default:
				spoil()
				next.ServeHTTP(w, r)
			}
		})
	}
}

// TestUnreadableTrialAfterDelivery: a lost answer followed by an unreadable trial record is not
// reported as confirmed.
func TestUnreadableTrialAfterDelivery(t *testing.T) {
	ta := newTestApp(t)
	s, run, _, second := trialNode(t, ta)
	ta.setWrap(spoilTrial(s, "ApplyConfig", true))
	err := run(context.Background(), "config", "apply", "n1", "--try", "1m")
	if err == nil || !strings.Contains(err.Error(), "n1: config "+second+" was not confirmed within its trial: ") || !strings.Contains(err.Error(), "; the record of its trial cannot be read: parse the trial record: unexpected end of JSON input; chalkctl config rollback n1 restores the previous config") {
		t.Errorf("a delivery whose trial record cannot be read = %v\n%s", err, ta.stdout)
	}
	if strings.Contains(ta.stdout.String(), "the trial is confirmed") {
		t.Errorf("chalkctl reports the trial confirmed:\n%s", ta.stdout)
	}
}

// TestConfirmUnreadableTrial: a confirmation the node refuses because it cannot read the record of
// the trial names the rollback that ends it, and no deadline or config confirm.
func TestConfirmUnreadableTrial(t *testing.T) {
	ta := newTestApp(t)
	s, run, _, second := trialNode(t, ta)
	ta.setWrap(spoilTrial(s, "ConfirmConfig", false))
	err := run(context.Background(), "config", "apply", "n1", "--try", "1m")
	if err == nil || !strings.Contains(err.Error(), "n1: config "+second+" was not confirmed within its trial: ") || !strings.Contains(err.Error(), "chalkctl config rollback n1 restores the previous config") {
		t.Fatalf("a confirmation of a trial whose record cannot be read = %v\n%s", err, ta.stdout)
	}
	if strings.Contains(err.Error(), "it rolls back at") || strings.Contains(err.Error(), "confirm n1 keeps it") {
		t.Errorf("chalkctl names a deadline or config confirm: %v", err)
	}
}

// TestTrialRollbackWaitInterrupted: chalkctl stopped while it waits for the node to end a trial
// whose delivery did not answer leaves the trial open, and says until when and how to end it.
func TestTrialRollbackWaitInterrupted(t *testing.T) {
	ta := newTestApp(t)
	_, run, _, second := trialNode(t, ta)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lost := holdAnswer("ApplyConfig", false)
	var delivered atomic.Bool
	ta.setWrap(func(next http.Handler) http.Handler {
		h := lost(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/ApplyConfig"):
				delivered.Store(true)
			case strings.HasSuffix(r.URL.Path, "/Status") && delivered.Load():
				cancel()
			}
			h.ServeHTTP(w, r)
		})
	})
	err := run(ctx, "config", "apply", "n1", "--try", "1m")
	if err == nil || !strings.Contains(err.Error(), "the answer to its delivery did not come: ") || !strings.Contains(err.Error(), "; n1 may run config "+second+" on trial until ") || !strings.Contains(err.Error(), "; "+engine.EndTrialHint("n1")) {
		t.Errorf("an interrupted wait for the rollback = %v\n%s", err, ta.stdout)
	}
}

// TestUnreadableTrialRecord: a trial whose record the node cannot read shows in status, holds back
// deliveries, and config rollback warns which config it delivers, which ends it.
func TestUnreadableTrialRecord(t *testing.T) {
	ta := newTestApp(t)
	s, run, first, _ := trialNode(t, ta)
	if err := run(context.Background(), "config", "apply", "n1", "--try", "1m", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.Paths.StateDir, "chalkd", "trial"), "{")
	if err := run(context.Background(), "status", "n1"); err != nil || !strings.Contains(ta.stdout.String(), "\nthe record of a config's trial cannot be read: parse the trial record: unexpected end of JSON input; other changes are refused until config rollback restores the previous config\n") {
		t.Errorf("status = %v:\n%s", err, ta.stdout)
	}
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp2.lan"))
	if err := run(context.Background(), "config", "apply", "n1"); err == nil || !strings.Contains(err.Error(), "n1: the record of a config's trial cannot be read: parse the trial record: unexpected end of JSON input; other changes are refused until chalkctl config rollback n1 restores the previous config") {
		t.Errorf("a delivery past a record that cannot be read: %v", err)
	}
	if err := run(context.Background(), "config", "confirm", "n1"); err == nil || !strings.Contains(err.Error(), "n1: the record of a config's trial cannot be read: parse the trial record: unexpected end of JSON input; other changes are refused until chalkctl config rollback n1 restores the previous config") {
		t.Errorf("confirm past a record that cannot be read: %v", err)
	}
	ta.stderr.Reset()
	if err := run(context.Background(), "config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
	if want := "chalkctl: warning: n1: the record of a config's trial cannot be read: parse the trial record: unexpected end of JSON input; the rollback delivers config " + first + ", the node's previous config, which is the config on trial if a rollback at the trial's deadline replaced it already; if it is, a second config rollback undoes it"; !strings.Contains(ta.stderr.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, ta.stderr)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != first {
		t.Errorf("the node runs %s, want %s", v, first)
	}
	if err := run(context.Background(), "status", "n1"); err != nil || strings.Contains(ta.stdout.String(), "trial") {
		t.Errorf("status after the rollback = %v:\n%s", err, ta.stdout)
	}
}

// TestUnreadableTrialAfterDeadlineRollback: after a rollback at the deadline, a rollback past an
// unreadable record delivers the config on trial, and a second undoes it.
func TestUnreadableTrialAfterDeadlineRollback(t *testing.T) {
	ta := newTestApp(t)
	s, run, first, second := trialNode(t, ta)
	if err := run(context.Background(), "config", "apply", "n1", "--try", "1m", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	if err := slot.RestorePrevious(slotOf(t, s)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.Paths.StateDir, "chalkd", "trial"), "{")
	ta.stderr.Reset()
	if err := run(context.Background(), "config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
	if want := "the rollback delivers config " + second + ", the node's previous config, which is the config on trial if a rollback at the trial's deadline replaced it already; if it is, a second config rollback undoes it"; !strings.Contains(ta.stderr.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, ta.stderr)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != second {
		t.Fatalf("the node runs %s, want %s", v, second)
	}
	if err := run(context.Background(), "config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != first {
		t.Errorf("after a second rollback the node runs %s, want %s", v, first)
	}
}

// TestUnreadableTrialWithoutPreviousConfig: without a previous config, a rollback past an
// unreadable record redelivers the running config.
func TestUnreadableTrialWithoutPreviousConfig(t *testing.T) {
	ta := newTestApp(t)
	s, run, first, _ := trialNode(t, ta)
	if err := run(context.Background(), "config", "apply", "n1", "--try", "1m", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	dir := slotOf(t, s)
	if err := slot.RestorePrevious(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(slot.Previous(dir)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.Paths.StateDir, "chalkd", "trial"), "{")
	ta.stderr.Reset()
	if err := run(context.Background(), "config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
	if want := "chalkctl: warning: n1: the record of a config's trial cannot be read: parse the trial record: unexpected end of JSON input; the node keeps no previous config, so the rollback delivers config " + first + ", the config it runs, again"; !strings.Contains(ta.stderr.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, ta.stderr)
	}
	if want := "n1 runs config " + first + ", delivered again\n"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, ta.stdout)
	}
	if v, _ := slot.Version(dir); v != first {
		t.Errorf("the node runs %s, want %s", v, first)
	}
	if _, err := os.Stat(filepath.Join(s.Paths.StateDir, "chalkd", "trial")); !os.IsNotExist(err) {
		t.Errorf("the trial record stays: %v", err)
	}
}

// TestConfirmAfterAFailedRollback confirms a trial whose rollback past the deadline failed until
// the rollback changed the node.
func TestConfirmAfterAFailedRollback(t *testing.T) {
	ta := newTestApp(t)
	ta.pollInterval = 20 * time.Millisecond
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	run := ta.runner(addr)
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp.lan"))
	second := ta.configVersion(t)
	if err := run("config", "apply", "n1", "--try", "1m", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	// The armed deadline is of the record as written, so it leaves the rewritten one alone.
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	rewriteTrial(t, s, map[string]any{"deadline": past, "error": "output demo failed", "attempts": 1})
	if err := run("status", "n1"); err != nil || !strings.Contains(ta.stdout.String(), "; an attempt to roll the config back failed and is tried again each minute: output demo failed") {
		t.Errorf("status = %v:\n%s", err, ta.stdout)
	}
	if err := run("config", "confirm", "n1"); err != nil {
		t.Fatalf("confirm after a failed rollback = %v\n%s", err, ta.stdout)
	}
	if want := "n1 keeps config " + second + ": the trial is confirmed"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, ta.stdout)
	}

	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp2.lan"))
	if err := run("config", "apply", "n1", "--try", "1m", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	rewriteTrial(t, s, map[string]any{"deadline": past, "error": "restart demo.service failed", "attempts": 1, "changed": true})
	if err := run("status", "n1"); err != nil || !strings.Contains(ta.stdout.String(), "; an attempt to roll the config back failed after it changed the node and is tried again each minute: restart demo.service failed; config confirm no longer keeps the config, and config rollback finishes the rollback now") {
		t.Errorf("status = %v:\n%s", err, ta.stdout)
	}
	err := run("config", "confirm", "n1")
	if err == nil || !strings.Contains(err.Error(), "chalkctl config rollback n1 finishes it now") {
		t.Errorf("confirm after a rollback that changed the node = %v", err)
	}
	if strings.Contains(ta.stdout.String(), "rolled back") {
		t.Errorf("chalkctl reports a rollback:\n%s", ta.stdout)
	}
}

// TestTrialThatEnded: a trial whose slot runs the config from before it holds back no delivery.
func TestTrialThatEnded(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	run := ta.runner(addr)
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	first := ta.configVersion(t)
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp.lan"))
	second := ta.configVersion(t)
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	// The slot runs second with first as its previous config: the trial of first ended.
	ended := map[string]any{"slot": filepath.Base(slotOf(t, s)), "version": first, "previous": second, "deadline": time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano), "error": "restart demo.service failed", "changed": true}
	rewriteTrial(t, s, ended)
	if err := run("config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
	if want := "n1 runs config " + second + " again; config " + first + " is its previous one now"; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout lacks %q:\n%s", want, ta.stdout)
	}
	if v, _ := slot.Version(slotOf(t, s)); v != second {
		t.Errorf("the node runs %s, want %s", v, second)
	}

	rewriteTrial(t, s, ended)
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp2.lan"))
	if err := run("config", "apply", "n1"); err != nil {
		t.Errorf("a delivery past an ended trial: %v", err)
	}
}

// TestApplyConfigOnTrialPartlyFailed: a delivery on trial that failed after it wrote the slot
// leaves the trial open, and chalkctl says how to end it.
func TestApplyConfigOnTrialPartlyFailed(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	run := ta.runner(addr)
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp.lan"))
	second := ta.configVersion(t)
	r.setFail("chalkos-chrony-dhcp.service")
	err := run("config", "apply", "n1", "--try", "1m")
	if err == nil || !strings.Contains(err.Error(), "config "+second+" stays on trial until ") || !strings.Contains(err.Error(), engine.EndTrialHint("n1")) {
		t.Fatalf("a delivery on trial that failed = %v\n%s", err, ta.stdout)
	}
	if strings.Contains(ta.stdout.String(), "waiting") {
		t.Errorf("chalkctl waited to confirm:\n%s", ta.stdout)
	}
	r.setFail("")
	if err := run("config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
}

// The flags of a trial refuse what they do not go with before any node is reached.
func TestApplyConfigTrialUsage(t *testing.T) {
	ta := newTestApp(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--no-confirm"}, "--no-confirm goes with --try"},
		{[]string{"--try", "5s"}, "--try takes from 10s to 24h0m0s, not 5s"},
		{[]string{"--try", "25h"}, "--try takes from 10s to 24h0m0s, not 25h0m0s"},
		{[]string{"--try", "1m", "--staged"}, "[staged try] were all set"},
		{[]string{"--try", "1m", "--diff"}, "[diff try] were all set"},
		{[]string{"--try", "1m", "--materials"}, "[materials try] were all set"},
		{[]string{"--ignore-unit", "late.service"}, "--ignore-unit goes with --try"},
	} {
		err := ta.run(context.Background(), ta.args(append([]string{"config", "apply", "n1"}, tc.args...), "127.0.0.1:1"))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestFailedUnitsWarning(t *testing.T) {
	if got := failedUnitsWarning([]string{"late.service"}, []string{"late.service"}); got != "" {
		t.Errorf("all left out: %q", got)
	}
	want := "units failed already: a.service, c.service; the trial rolls back at its deadline unless they recover, the image ignores them or --ignore-unit leaves them out"
	if got := failedUnitsWarning([]string{"a.service", "b.service", "c.service"}, []string{"b.service"}); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// TestApplyConfigOnTrialIgnoresUnits warns of a unit that failed before the trial unless
// --ignore-unit leaves it out of the health check.
func TestApplyConfigOnTrialIgnoresUnits(t *testing.T) {
	ta := newTestApp(t)
	ta.pollInterval = 20 * time.Millisecond
	s, r := installedNode(t, ta, []byte(`{}`))
	r.failedUnits = "late.service loaded failed failed Late\n"
	s.Healthy = func(_ context.Context, ignore []string) error {
		if !slices.Contains(ignore, "late.service") {
			return errors.New("units failed: late.service")
		}
		return nil
	}
	addr := ta.startNode(t, s)
	run := func(args ...string) error {
		ta.stdout.Reset()
		ta.stderr.Reset()
		return ta.run(context.Background(), ta.args(args, addr))
	}
	warning := "chalkctl: warning: n1: units failed already: late.service; the trial rolls back at its deadline unless they recover, the image ignores them or --ignore-unit leaves them out"
	if err := run("config", "apply", "n1"); err != nil {
		t.Fatal(err)
	}
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp.lan"))
	second := ta.configVersion(t)
	if err := run("config", "apply", "n1", "--try", "1m", "--ignore-unit", "late.service", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ta.stderr.String(), "warning") {
		t.Errorf("a unit left out was warned of:\n%s", ta.stderr)
	}
	if err := run("status", "n1"); err != nil || !strings.Contains(ta.stdout.String(), "; its health check leaves out late.service") {
		t.Errorf("status = %v:\n%s", err, ta.stdout)
	}
	if err := run("config", "confirm", "n1"); err != nil || !strings.Contains(ta.stdout.String(), "n1 keeps config "+second+": the trial is confirmed") {
		t.Fatalf("confirm = %v:\n%s", err, ta.stdout)
	}
	ta.writeNode(t, n1SystemDisk, n1Network, timeSync("ntp2.lan"))
	if err := run("config", "apply", "n1", "--try", "1m", "--no-confirm"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stderr.String(), warning) {
		t.Errorf("stderr lacks %q:\n%s", warning, ta.stderr)
	}
	// The trial's health check cannot pass: it ends with a rollback on request.
	if err := run("config", "rollback", "n1"); err != nil {
		t.Fatal(err)
	}
}

// TestTrialOpen refuses a change to a node with an open trial or a trial record it cannot read,
// but not to one that runs the config from before its trial again, which the node finishes.
func TestTrialOpen(t *testing.T) {
	tr := &nodev1.ConfigTrial{Version: "v2", PreviousVersion: "v1", Deadline: timestamppb.New(time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC))}
	for _, tc := range []struct {
		st   *nodev1.StatusResponse
		want string
	}{
		{&nodev1.StatusResponse{ConfigVersion: "v1"}, ""},
		{&nodev1.StatusResponse{ConfigVersion: "v2", Trial: tr}, "n1 runs config v2 on trial until 2026-10-29T12:00:00Z; confirm it with chalkctl config confirm n1, or roll it back with chalkctl config rollback n1, first"},
		{&nodev1.StatusResponse{ConfigVersion: "v1", Trial: tr}, ""},
		{&nodev1.StatusResponse{ConfigVersion: "v2", TrialError: "parse the trial record: unexpected EOF"}, "n1: the record of a config's trial cannot be read: parse the trial record: unexpected EOF; other changes are refused until chalkctl config rollback n1 restores the previous config"},
	} {
		err := engine.TrialOpen("n1", tc.st)
		if got := fmt.Sprint(err); tc.want == "" && err != nil || tc.want != "" && got != tc.want {
			t.Errorf("%v: %v, want %q", tc.st, err, tc.want)
		}
	}
}

// runner runs chalkctl against the node at addr with the cluster files, each run with stdout
// emptied.
func (ta *testApp) runner(addr string) func(args ...string) error {
	return func(args ...string) error {
		ta.stdout.Reset()
		return ta.run(context.Background(), ta.args(args, addr))
	}
}

// A run whose trial of one node was interrupted resumes it: the node runs the config the run's
// own trial delivered, which the refusal of a new single-node trial of the running config does
// not apply to, and the resume confirms it.
func TestResumeAnInterruptedSingleNodeTrial(t *testing.T) {
	ta := newTestApp(t)
	_, run, _, second := trialNode(t, ta)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	unhealthy := refuse("ConfirmConfig", connect.NewError(connect.CodeUnavailable, "the node is not healthy: units failed: demo.service"))
	ta.setWrap(func(next http.Handler) http.Handler {
		h := unhealthy(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/ConfirmConfig") {
				cancel()
			}
			h.ServeHTTP(w, r)
		})
	})
	if err := run(ctx, "config", "apply", "n1", "--try", "1m"); err == nil {
		t.Fatal("the interrupted trial passed")
	}
	ta.setWrap(func(next http.Handler) http.Handler { return next })
	if err := run(context.Background(), "config", "apply", "n1", "--resume"); err != nil {
		t.Fatalf("--resume of the interrupted trial: %v\n%s", err, ta.stdout)
	}
	if !strings.Contains(ta.stdout.String(), "n1 keeps config "+second+": the trial is confirmed") {
		t.Errorf("output:\n%s", ta.stdout)
	}
}
