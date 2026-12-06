package hooktest_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"reflect"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/hook/hooktest"
	"github.com/chalkos-dev/chalkos/test/fixtures/hooks/fixture"
)

func TestMain(m *testing.M) {
	switch os.Getenv("HOOKTEST_FIXTURE") {
	case "1":
		hook.Serve(fixture.Handlers()...)
	case "bad":
		os.Exit(serveBad())
	}
	os.Exit(m.Run())
}

func fixtureProgram() hooktest.Program {
	return hooktest.Program{Path: os.Args[0], Env: []string{"HOOKTEST_FIXTURE=1"}, Calls: []hooktest.Call{
		{Hook: "echo", Args: map[string]any{"message": "hi"}, Want: "RESULT_OK"},
		{Hook: "settle", Want: "RESULT_RETRY"},
		{Hook: "settle", Attempt: 2, Want: "RESULT_OK"},
		{Hook: "refuse", Want: "RESULT_DENIED"},
		{Hook: "peek", Args: map[string]any{"path": "."}, Want: "RESULT_OK"},
	}}
}

func TestConformance(t *testing.T) { hooktest.Conform(t, fixtureProgram()) }

// badHandlers describe the bad program's hooks; it answers them itself.
func badHandlers() []hook.Handler {
	none := func(context.Context, hook.Call, hook.None) hook.Result[hook.None] { return hook.OK(hook.None{}, "") }
	return []hook.Handler{
		hook.Read("two-docs", none),
		hook.Read("chatty", none),
		hook.Read("undeclared", none, hook.Reasons("LAGGING")),
	}
}

const (
	twoDocs = `{"run":{"result":"RESULT_OK","message":"one"}}` + "\n" + `{"run":{"result":"RESULT_OK","message":"two"}}` + "\n"
	chatty  = "starting\n" + `{"run":{"result":"RESULT_OK","message":"done"}}` + "\n"
)

// serveBad is a program that breaks the protocol: it ignores deadlines, exits 1 for a hook it
// lacks, writes two documents or text to standard output, and denies with a reason it does not
// declare.
func serveBad() int {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return hook.ExitBadRequest
	}
	var req hookv1.ProgramRequest
	if err := protojson.Unmarshal(data, &req); err != nil {
		return hook.ExitBadRequest
	}
	if req.Method == hookv1.ProgramRequest_METHOD_DESCRIBE {
		b, err := protojson.Marshal(&hookv1.ProgramResponse{
			Response: &hookv1.ProgramResponse_Description{Description: hook.Describe(badHandlers()...)}})
		if err != nil {
			return hook.ExitFailed
		}
		os.Stdout.Write(b)
		return 0
	}
	var out string
	switch req.GetRun().GetHook() {
	case "two-docs":
		out = twoDocs
	case "chatty":
		out = chatty
	case "undeclared":
		out = `{"run":{"result":"RESULT_DENIED","message":"no","reason":{"reason":"NOPE"}}}`
	default:
		return hook.ExitFailed
	}
	os.Stdout.WriteString(out)
	return 0
}

// TestConformanceFindsBreaches: Check names each breach of the bad program.
func TestConformanceFindsBreaches(t *testing.T) {
	p := hooktest.Program{Path: os.Args[0], Env: []string{"HOOKTEST_FIXTURE=bad"}, Calls: []hooktest.Call{
		{Hook: "two-docs", Want: "RESULT_OK"},
		{Hook: "chatty", Want: "RESULT_OK"},
		{Hook: "undeclared", Want: "RESULT_DENIED"},
	}}
	want := []string{
		"a call of a hook it lacks: exit status 1, want 64",
		"a call past its deadline: exit status 0, want 3",
		fmt.Sprintf("a call past its deadline: standard output is not empty: %q", twoDocs),
		"two-docs: standard output holds more than one JSON document",
		"chatty: standard output holds no JSON document",
		"undeclared: denied with NOPE, which it does not declare",
	}
	if got := hooktest.Check(t.Context(), p); !reflect.DeepEqual(got, want) {
		t.Errorf("problems:\n%q\nwant:\n%q", got, want)
	}
}
