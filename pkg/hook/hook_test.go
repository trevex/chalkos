package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/golden"
)

type transferArgs struct {
	Away string `json:"away"`
}

type transferFacts struct {
	Leader string `json:"leader"`
}

type loginArgs struct {
	User     string `json:"user"`
	Password string `json:"password" chalkos:"credential"`
}

func caughtUp() Handler {
	return Read("caught-up", func(context.Context, Call, None) Result[None] {
		return Denied[None]("LAGGING", "lagging")
	}, Reasons("LAGGING", "acmedb.example/WAL_CORRUPT"))
}

// transfer counts its calls in *called.
func transfer(called *int) Handler {
	return Write("leader-transfer", func(_ context.Context, c Call, a transferArgs) Result[transferFacts] {
		*called++
		return OK(transferFacts{Leader: "db-2"}, "moved the leader from %s at attempt %d", a.Away, c.Attempt)
	}, Timeout(2*time.Minute))
}

func login() Handler {
	return Read("login", func(context.Context, Call, loginArgs) Result[None] {
		return OK(None{}, "logged in")
	})
}

func TestDescribe(t *testing.T) {
	var called int
	d := Describe(transfer(&called), login(), caughtUp())
	b, err := protojson.MarshalOptions{Multiline: true}.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "testdata/describe.golden.json", b)
}

// sameJSON compares the JSON document got with the file at path by value, as protojson's spacing
// varies between builds; with -update it writes got there, indented.
func sameJSON(t *testing.T, path string, got []byte) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if f := flag.Lookup("update"); f != nil && f.Value.String() == "true" {
		golden.Check(t, path, golden.JSON(t, g))
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("the output differs from %s; run go test -run '%s' -update in its package and review the diff:\ngot:  %s\nwant: %s", path, t.Name(), got, want)
	}
}

func TestHandlerRun(t *testing.T) {
	var called int
	args, err := structpb.NewStruct(map[string]any{"away": "db-1"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transfer(&called).Run(t.Context(), Call{Hook: "leader-transfer", Attempt: 3}, args)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Result != hookv1.RunResponse_RESULT_OK || resp.Message != "moved the leader from db-1 at attempt 3" ||
		resp.GetFacts().GetFields()["leader"].GetStringValue() != "db-2" {
		t.Errorf("response = %v", resp)
	}
	resp, err = Read("none", func(context.Context, Call, None) Result[None] {
		return OK(None{}, "fine")
	}).Run(t.Context(), Call{}, nil)
	if err != nil || resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("nil args: %v %v", resp, err)
	}
}

func TestHandlerRefusesArgs(t *testing.T) {
	for _, tc := range []struct {
		args  map[string]any
		field string
	}{
		{map[string]any{"awy": "db-1"}, "awy"},
		{map[string]any{"away": 3}, "away"},
		{map[string]any{"away": nil}, "/args/away"},
	} {
		var called int
		args, err := structpb.NewStruct(tc.args)
		if err != nil {
			t.Fatal(err)
		}
		_, err = transfer(&called).Run(t.Context(), Call{}, args)
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%v: error %v, want one naming %s", tc.args, err, tc.field)
		}
		if called != 0 {
			t.Errorf("%v: the hook ran", tc.args)
		}
	}
}

// TestHandlerTakesAllowedNulls: a null the arguments' schema allows reaches the hook.
func TestHandlerTakesAllowedNulls(t *testing.T) {
	type args struct {
		Peers  []string `json:"peers"`
		Leader *string  `json:"leader"`
	}
	var got *args
	h := Read("peers", func(_ context.Context, _ Call, a args) Result[None] {
		got = &a
		return OK(None{}, "")
	})
	s, err := structpb.NewStruct(map[string]any{"peers": nil, "leader": nil})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Run(t.Context(), Call{}, s); err != nil || got == nil || got.Peers != nil || got.Leader != nil {
		t.Errorf("Run: %v, args %+v", err, got)
	}
}

// TestHandlerRefusesInexactIntegerFacts: an integer fact float64 cannot hold exactly is the
// hook's failure; one it holds keeps its value.
func TestHandlerRefusesInexactIntegerFacts(t *testing.T) {
	type facts struct {
		N int64  `json:"n"`
		U uint64 `json:"u"`
	}
	for _, tc := range []struct {
		facts facts
		err   string
	}{
		{facts{N: 1 << 53, U: 1 << 63}, ""},
		{facts{N: -(1 << 53)}, ""},
		{facts{N: 1<<53 + 1}, "/facts/n: 9007199254740993"},
		{facts{U: 1<<63 + 1}, "/facts/u: 9223372036854775809"},
	} {
		resp, err := Read("count", func(context.Context, Call, None) Result[facts] {
			return OK(tc.facts, "")
		}).Run(t.Context(), Call{}, nil)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%+v: error %v, want one naming %s", tc.facts, err, tc.err)
			}
			continue
		}
		f := resp.GetFacts().GetFields()
		if err != nil || f["n"].GetNumberValue() != float64(tc.facts.N) || f["u"].GetNumberValue() != float64(tc.facts.U) {
			t.Errorf("%+v: facts %v, error %v", tc.facts, resp.GetFacts(), err)
		}
	}
}

func TestResults(t *testing.T) {
	s := caughtUp().Schema()

	resp, err := Retry[None](2*time.Second, "x %d", 1).response(s)
	if err != nil || resp.Result != hookv1.RunResponse_RESULT_RETRY || resp.GetRetryAfter().AsDuration() != 2*time.Second ||
		resp.Message != "x 1" {
		t.Errorf("Retry: %v %v", resp, err)
	}

	resp, err = Denied[None]("LAGGING", "lag %d", 5).response(s)
	if err != nil || resp.Result != hookv1.RunResponse_RESULT_DENIED || resp.GetReason().GetDomain() != "" ||
		resp.GetReason().GetReason() != "LAGGING" || resp.Message != "lag 5" {
		t.Errorf("Denied: %v %v", resp, err)
	}

	resp, err = Denied[None]("acmedb.example/WAL_CORRUPT", "corrupt").response(s)
	if err != nil || resp.GetReason().GetDomain() != "acmedb.example" || resp.GetReason().GetReason() != "WAL_CORRUPT" {
		t.Errorf("Denied in another domain: %v %v", resp, err)
	}

	if _, err := Retry[None](0, "now").response(s); err == nil {
		t.Errorf("Retry without a delay: no error")
	}

	if _, err := caughtUp().Run(t.Context(), Call{}, nil); err != nil {
		t.Errorf("a declared reason: %v", err)
	}
	undeclared := Read("x", func(context.Context, Call, None) Result[None] {
		return Denied[None]("NOPE", "no")
	}, Reasons("LAGGING"))
	if _, err := undeclared.Run(t.Context(), Call{}, nil); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Errorf("an undeclared reason: %v", err)
	}
}

func TestDuplicateHook(t *testing.T) {
	defer func() {
		if r := recover(); r != "two hooks are called a" {
			t.Errorf("panic = %v", r)
		}
	}()
	Describe(
		Read("a", func(context.Context, Call, None) Result[None] { return OK(None{}, "") }),
		Write("a", func(context.Context, Call, None) Result[None] { return OK(None{}, "") }),
	)
}

func TestHandlerRefusesSchema(t *testing.T) {
	none := func(context.Context, Call, None) Result[None] { return OK(None{}, "") }
	for name, build := range map[string]func(){
		"a name in upper case":   func() { Read("Caught-Up", none) },
		"a name with a slash":    func() { Read("a/b", none) },
		"a reason in lower case": func() { Read("a", none, Reasons("lagging")) },
		"a reason of two slashes": func() {
			Read("a", none, Reasons("acmedb.example/x/LAGGING"))
		},
		"a domain in upper case": func() { Read("a", none, Reasons("ACME/LAGGING")) },
		"no timeout":             func() { Read("a", none, Timeout(0)) },
		"a negative timeout":     func() { Read("a", none, Timeout(-time.Second)) },
		"a credential fact": func() {
			Read("a", func(context.Context, Call, None) Result[struct {
				Token string `json:"token" chalkos:"credential"`
			}] {
				return Result[struct {
					Token string `json:"token" chalkos:"credential"`
				}]{}
			})
		},
	} {
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			build()
		}()
	}
}

func TestSchemaIsACopy(t *testing.T) {
	h := caughtUp()
	h.Schema().Name = "changed"
	Describe(h).Hooks[0].Reasons[0] = "CHANGED"
	if h.Name() != "caught-up" || h.Schema().Reasons[0] != "LAGGING" {
		t.Errorf("the handler's schema changed: %v", h.Schema())
	}
}

// A hook logs through Call.Log, the call's logger, or slog's default without one.
func TestCallLog(t *testing.T) {
	var got *slog.Logger
	h := Read("log", func(_ context.Context, c Call, _ None) Result[None] {
		got = c.Log
		c.Log.Info("looked")
		return OK(None{}, "fine")
	})
	var buf bytes.Buffer
	given := slog.New(slog.NewJSONHandler(&buf, nil))
	if _, err := h.Run(t.Context(), Call{Log: given}, nil); err != nil || got != given || !strings.Contains(buf.String(), `"msg":"looked"`) {
		t.Errorf("the call's logger: %v, %q", err, buf.String())
	}
	if _, err := h.Run(t.Context(), Call{}, nil); err != nil || got != slog.Default() {
		t.Errorf("without one: %v, %v", err, got)
	}
}
