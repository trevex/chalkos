package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
)

// serveHandlers are spec-like hooks: leader-transfer answers RETRY until its transfer is done,
// caught-up logs a line. Each call is counted in *calls.
func serveHandlers(calls *int) []Handler {
	return []Handler{
		Write("leader-transfer", func(_ context.Context, c Call, a transferArgs) Result[transferFacts] {
			*calls++
			if c.Target != "db-1" || c.Self != "db-1" || c.ID != "7f3a91c2" || c.Attempt != 3 || c.Deadline.IsZero() {
				return OK(transferFacts{}, "unexpected call %+v", c)
			}
			return Retry[transferFacts](2*time.Second, "transferring leadership from %s", a.Away)
		}),
		Read("caught-up", func(context.Context, Call, None) Result[None] {
			*calls++
			slog.Info("lag", "bytes", 5)
			return OK(None{}, "caught up")
		}),
	}
}

type served struct {
	status      int
	out, errOut string
}

func serve(t *testing.T, in string, handlers ...Handler) served {
	t.Helper()
	logger, logOut, logFlags := slog.Default(), log.Writer(), log.Flags()
	defer func() {
		slog.SetDefault(logger)
		log.SetOutput(logOut)
		log.SetFlags(logFlags)
	}()
	var out, errOut bytes.Buffer
	status := ServeIO(t.Context(), strings.NewReader(in), &out, &errOut, handlers...)
	return served{status, out.String(), errOut.String()}
}

// runRequest is testdata/run.request.json with its deadline at deadline.
func runRequest(t *testing.T, deadline time.Time) string {
	t.Helper()
	data, err := os.ReadFile("testdata/run.request.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(data), "DEADLINE", deadline.UTC().Format(time.RFC3339), 1)
}

func TestServeRun(t *testing.T) {
	var calls int
	got := serve(t, runRequest(t, time.Now().Add(time.Hour)), serveHandlers(&calls)...)
	if got.status != 0 {
		t.Fatalf("status %d, stderr %s", got.status, got.errOut)
	}
	dec := json.NewDecoder(strings.NewReader(got.out))
	var doc json.RawMessage
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if got.out != string(doc)+"\n" {
		t.Errorf("standard output is not one JSON document and a newline: %q", got.out)
	}
	sameJSON(t, "testdata/run.response.golden.json", doc)
}

func TestServeDescribe(t *testing.T) {
	var calls int
	handlers := serveHandlers(&calls)
	got := serve(t, `{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_DESCRIBE","callId":"c1"}`, handlers...)
	if got.status != 0 {
		t.Fatalf("status %d, stderr %s", got.status, got.errOut)
	}
	want, err := protojson.Marshal(&hookv1.ProgramResponse{
		Response: &hookv1.ProgramResponse_Description{Description: Describe(handlers...)}})
	if err != nil {
		t.Fatal(err)
	}
	var g, w any
	if err := json.Unmarshal([]byte(got.out), &g); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("describe answered %s, want %s", got.out, want)
	}
	if calls != 0 {
		t.Errorf("describe ran %d hooks", calls)
	}
}

func TestServeRefuses(t *testing.T) {
	if ExitBadRequest != 64 {
		t.Errorf("ExitBadRequest = %d; Go exits 2 on a panic, so a bad request exits EX_USAGE, 64", ExitBadRequest)
	}
	for name, tc := range map[string]struct{ in, stderr string }{
		"no JSON":         {`{"apiVersion":`, "the request:"},
		"another API":     {`{"apiVersion":"hook.chalkos.dev/v2","method":"METHOD_DESCRIBE"}`, `"hook.chalkos.dev/v2"`},
		"an unknown hook": {`{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","run":{"hook":"nope"}}`, "no hook called nope; this program has: caught-up, leader-transfer"},
		"no method":       {`{"apiVersion":"hook.chalkos.dev/v1"}`, "METHOD_UNSPECIFIED"},
	} {
		var calls int
		got := serve(t, tc.in, serveHandlers(&calls)...)
		if got.status != ExitBadRequest || got.out != "" || !strings.Contains(got.errOut, tc.stderr) ||
			strings.Count(got.errOut, "\n") != 1 {
			t.Errorf("%s: status %d, stdout %q, stderr %q; want %d and a line naming %q", name, got.status, got.out, got.errOut, ExitBadRequest, tc.stderr)
		}
	}
}

// TestServeIgnoresUnknownFields: a program built against an older pkg/hook serves a request with
// fields it does not know.
func TestServeIgnoresUnknownFields(t *testing.T) {
	var calls int
	in := strings.Replace(runRequest(t, time.Now().Add(time.Hour)), `"self":"db-1",`, `"self":"db-1","later":{"x":1},`, 1)
	if got := serve(t, in, serveHandlers(&calls)...); got.status != 0 {
		t.Errorf("status %d, stderr %s", got.status, got.errOut)
	}
}

func TestServeHookPanics(t *testing.T) {
	panics := Read("caught-up", func(context.Context, Call, None) Result[None] { panic("lost the replica") })
	got := serve(t, `{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","run":{"hook":"caught-up"}}`, panics)
	if got.status != ExitFailed || got.out != "" || !strings.Contains(got.errOut, "lost the replica") ||
		!strings.Contains(got.errOut, "goroutine") {
		t.Errorf("status %d, stdout %q, stderr %q; want %d and the panic with its stack", got.status, got.out, got.errOut, ExitFailed)
	}
}

func TestServeDuplicateHooks(t *testing.T) {
	var calls int
	handlers := append(serveHandlers(&calls), serveHandlers(&calls)[1])
	for _, in := range []string{
		`{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_DESCRIBE"}`,
		`{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","run":{"hook":"leader-transfer"}}`,
	} {
		got := serve(t, in, handlers...)
		if got.status != ExitFailed || got.out != "" || !strings.Contains(got.errOut, "two hooks are called caught-up") || calls != 0 {
			t.Errorf("%s: status %d, stdout %q, stderr %q, %d calls", in, got.status, got.out, got.errOut, calls)
		}
	}
}

func TestServeDeadlinePassed(t *testing.T) {
	var calls int
	got := serve(t, runRequest(t, time.Now().Add(-time.Minute)), serveHandlers(&calls)...)
	if got.status != ExitLate || got.out != "" || calls != 0 {
		t.Errorf("status %d, stdout %q, %d calls; want %d, nothing and none", got.status, got.out, calls, ExitLate)
	}
}

func TestServeHookError(t *testing.T) {
	var calls int
	in := strings.Replace(runRequest(t, time.Now().Add(time.Hour)), `"away":"db-1"`, `"away":3`, 1)
	got := serve(t, in, serveHandlers(&calls)...)
	if got.status != ExitFailed || got.out != "" || calls != 0 {
		t.Errorf("status %d, stdout %q, %d calls; want %d, nothing and none", got.status, got.out, calls, ExitFailed)
	}
}

func TestServeLogsJSON(t *testing.T) {
	var calls int
	got := serve(t, `{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","run":{"hook":"caught-up"}}`, serveHandlers(&calls)...)
	if got.status != 0 {
		t.Fatalf("status %d, stderr %s", got.status, got.errOut)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(got.errOut), &line); err != nil {
		t.Fatalf("stderr %q: %v", got.errOut, err)
	}
	if line["level"] != "INFO" || line["msg"] != "lag" || line["bytes"] != float64(5) {
		t.Errorf("stderr = %s", got.errOut)
	}
}

// Serve gives a hook the logger it writes JSON lines to standard error with.
func TestServeGivesTheCallItsLogger(t *testing.T) {
	h := Read("log", func(_ context.Context, c Call, _ None) Result[None] {
		c.Log.Warn("through the call", "n", 1)
		return OK(None{}, "fine")
	})
	got := serve(t, `{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","run":{"hook":"log"}}`, h)
	if got.status != 0 || !strings.Contains(got.errOut, `"level":"WARN","msg":"through the call","n":1`) {
		t.Errorf("status %d, stderr %s", got.status, got.errOut)
	}
}

// TestServePeer checks that a hook is told the caller chalkd verified, as the envelope names it,
// and of no caller when the envelope names none.
func TestServePeer(t *testing.T) {
	var got []*hookv1.Peer
	h := Read("who", func(_ context.Context, c Call, _ None) Result[None] {
		got = append(got, c.Peer)
		return OK(None{}, "")
	})
	for _, in := range []string{
		`{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","run":{"hook":"who"},
		  "peer":{"role":"node","commonName":"w1","dnsNames":["w1"],"ipAddresses":["10.0.0.21"],
		          "cluster":"lab","fingerprint":"ab12"}}`,
		`{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","run":{"hook":"who"}}`,
	} {
		if s := serve(t, in, h); s.status != 0 {
			t.Fatalf("status %d, stderr %s", s.status, s.errOut)
		}
	}
	want := &hookv1.Peer{Role: "node", CommonName: "w1", DnsNames: []string{"w1"}, IpAddresses: []string{"10.0.0.21"}, Cluster: "lab", Fingerprint: "ab12"}
	if len(got) != 2 || !proto.Equal(got[0], want) || got[1] != nil {
		t.Errorf("the hook was told of the callers %v, want %v and none", got, want)
	}
}
