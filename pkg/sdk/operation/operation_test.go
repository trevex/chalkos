package operation

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/hookcall"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

var now = time.Date(2026, 12, 4, 9, 14, 0, 0, time.UTC)

// membersFacts lists a member's voter before its name, so its table's columns, in the order of the
// fields, are not in the order of their names.
type membersFacts struct {
	Members []struct {
		Voter bool   `json:"voter"`
		Name  string `json:"name"`
	} `json:"members"`
}

// hooks are acmedb's hooks: members reads, settle writes, refuse denies.
func hooks(t *testing.T) []byte {
	t.Helper()
	entries := map[string]any{}
	for _, h := range []hook.Handler{
		hook.Read("members", func(context.Context, hook.Call, hook.None) hook.Result[membersFacts] {
			return hook.OK(membersFacts{}, "")
		}),
		hook.Write("settle", func(context.Context, hook.Call, hook.None) hook.Result[hook.None] {
			return hook.OK(hook.None{}, "")
		}),
		hook.Read("refuse", func(context.Context, hook.Call, hook.None) hook.Result[hook.None] {
			return hook.OK(hook.None{}, "")
		}, hook.Reasons("NOT_TODAY")),
	} {
		s, err := protojson.Marshal(h.Schema())
		if err != nil {
			t.Fatal(err)
		}
		entries[h.Name()] = map[string]any{"program": []string{"/nix/store/aaaa-acmedb/bin/hooks"}, "role": "reader", "schema": json.RawMessage(s)}
	}
	data, err := json.Marshal(map[string]any{"apiVersion": hook.TableAPIVersion, "flavor": "acmedb", "hooks": entries})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

const descriptor = `{
  "apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb",
  "roles": {"coordinator": "node.name.startsWith('cp')"},
  "commands": {"names": ["acmedb"]},
  "operations": {
    "members": {"help": "List the members",
      "steps": [{"hook": "members", "on": {"anyOf": "role.coordinator"}, "output": {"name": "members", "type": "table"}}]},
    "settle": {"help": "Settle", "steps": [{"hook": "settle", "on": {"each": "role.coordinator"}}]},
    "settled": {"help": "Settle and say how",
      "steps": [{"hook": "settle", "on": {"each": "role.coordinator"}, "output": {"name": "settled", "type": "text"}}]},
    "refuse": {"help": "Refuse", "steps": [{"hook": "refuse", "on": {"anyOf": "true"}}]},
    "credential": {"help": "Write a credential", "derivesFrom": ["ca"],
      "args": {"type": "object", "properties": {
        "user": {"type": "string"}, "groups": {"type": "array", "items": {"type": "string"}},
        "validity": {"type": "string", "default": "8h"}}},
      "steps": [
        {"name": "credential", "engine": "issue", "issue": {"from": "ca", "usages": ["client"],
          "subject": {"commonName": "args.user", "organizations": "args.groups"}, "validity": "args.validity"}},
        {"engine": "render", "render": {
          "template": "server: {{.endpoint}}\nca: {{.ca}}\ncert: {{.credential.cert}}\nkey-data: {{base64 .credential.key}}\n",
          "values": {"endpoint": "endpoints.api.urls.https", "ca": "materials.ca.cert", "credential": "steps.credential"}},
          "output": {"name": "kubeconfig", "type": "credential", "file": {"default": "kubeconfig", "mode": "0600"}}}]}
  }
}`

func bundle(t *testing.T) *orchestration.Bundle {
	t.Helper()
	b, err := orchestration.Load([]byte(descriptor), hooks(t))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// node answers HookService.Run with answer, counting the calls.
type node struct {
	hookv1connect.UnimplementedHookServiceHandler
	mu     sync.Mutex
	answer func(*hookv1.RunRequest) (*hookv1.RunResponse, error)
	calls  []*hookv1.RunRequest
}

func (n *node) Run(_ context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	n.mu.Lock()
	n.calls = append(n.calls, req)
	n.mu.Unlock()
	return n.answer(req)
}

// dialer reaches the nodes given, and fails to reach any other.
func dialer(nodes map[string]*node) func(context.Context, string) (*client.Conn, error) {
	return func(_ context.Context, name string) (*client.Conn, error) {
		n, ok := nodes[name]
		if !ok {
			return nil, errors.New("connection refused")
		}
		server := connect.NewServer()
		hookv1connect.RegisterHookServiceHandler(server, n)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		return client.InProcess(mux), nil
	}
}

// ok answers OK with the facts and the message.
func ok(facts map[string]any, message string) func(*hookv1.RunRequest) (*hookv1.RunResponse, error) {
	return func(*hookv1.RunRequest) (*hookv1.RunResponse, error) {
		f, err := structpb.NewStruct(facts)
		if err != nil {
			return nil, err
		}
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Facts: f, Message: message}, nil
	}
}

func documents() map[string][]config.Document {
	endpoint := config.FromObject(map[string]any{
		"apiVersion": config.CoreAPI, "kind": "Endpoint", "metadata": map[string]any{"name": "api"},
		"spec": map[string]any{"host": "api.lab", "addresses": []any{"10.0.0.1"}, "ports": []any{map[string]any{"name": "https", "port": float64(6443)}}},
	})
	return map[string][]config.Document{"cp0": {endpoint}, "cp1": {endpoint}, "w1": {endpoint}}
}

// The first coordinator does not answer, the next does: its facts print as a table.
func TestRunHookStep(t *testing.T) {
	var out, log bytes.Buffer
	cp1 := &node{answer: ok(map[string]any{"members": []any{map[string]any{"name": "cp1", "voter": true}}}, "1 member")}
	res, err := Run(context.Background(), Request{
		Bundle: bundle(t), Name: "members", Cluster: "lab", Documents: documents(),
		Dial: dialer(map[string]*node{"cp1": cp1}), Sink: Files{Out: &out}, Log: &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The table's columns are in the order of the hook's fields.
	if want := "VOTER  NAME\ntrue   cp1\n"; out.String() != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", out.String(), want)
	}
	// The step is named once, after the word hook, as issue and render name theirs.
	last := res.Trail[len(res.Trail)-1]
	if !strings.HasPrefix(last, "hook    members on cp1 ") || !strings.HasSuffix(last, "OK  1 member") || !strings.HasPrefix(res.Trail[0], "hook    members on cp0 ") {
		t.Errorf("trail %q", res.Trail)
	}
	if log.String() != strings.Join(res.Trail, "\n")+"\n" {
		t.Errorf("log %q", log.String())
	}
	if c := cp1.calls[0]; c.Cluster != "lab" || !strings.HasPrefix(c.Run, "op-") || c.Step != "members/members" || c.Target != "cp1" {
		t.Errorf("call %v", c)
	}
}

func secrets(t *testing.T) clustersecrets.Secrets {
	t.Helper()
	s, err := clustersecrets.Generate("lab", "acmedb", now)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := clustersecrets.GenerateValue(materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: "acmedb-ca"}, Lifetime: "87600h"}, now)
	if err != nil {
		t.Fatal(err)
	}
	s.Materials = map[string]*clustersecrets.Material{"ca": {Type: materials.X509CA, Current: ca}}
	return s
}

// renderRequest is a request of the operation credential, which issues alice a certificate and
// renders it into the text output kubeconfig, from s.
func renderRequest(t *testing.T, s clustersecrets.Secrets) Request {
	return Request{
		Bundle: bundle(t), Name: "credential", Cluster: "lab", Secrets: s, Documents: documents(),
		Args: map[string]any{"user": "alice", "groups": []any{"ops"}}, Now: func() time.Time { return now },
	}
}

// recorded keeps what an operation's outputs were written as.
type recorded struct {
	got    map[string]string
	failed []string
}

func (r *recorded) Write(o orchestration.Output, text string, failed bool) (string, error) {
	if failed {
		r.failed = append(r.failed, o.Name)
		return "", nil
	}
	r.got[o.Name] = text
	return "the test's " + o.Name, nil
}

// An operation hands each output to its Sink, and the trail names where it went.
func TestOutputsGoToTheSink(t *testing.T) {
	sink := &recorded{got: map[string]string{}}
	var log strings.Builder
	req := renderRequest(t, secrets(t))
	req.Sink, req.Log = sink, &log
	if _, err := Run(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sink.got["kubeconfig"], "server: https://api.lab:6443\n") {
		t.Fatalf("outputs %v", sink.got)
	}
	if !strings.Contains(log.String(), "wrote the test's kubeconfig") {
		t.Fatalf("trail %q", log.String())
	}
}

func TestRunIssueAndRender(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kubeconfig")
	s := secrets(t)
	var out, log bytes.Buffer
	req := renderRequest(t, s)
	req.Sink, req.Log = Files{Paths: map[string]string{"kubeconfig": path}, Out: &out}, &log
	res, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}
	ca := s.Materials["ca"].Current
	text := string(data)
	if !strings.HasPrefix(text, "server: https://api.lab:6443\nca: "+ca.Certificate) || !strings.Contains(text, "cert: -----BEGIN CERTIFICATE-----") {
		t.Errorf("kubeconfig:\n%s", text)
	}
	cert, err := pki.ParseCertificate([]byte(text[strings.Index(text, "cert: ")+len("cert: "):]))
	if err != nil {
		t.Fatal(err)
	}
	if cert.Subject.CommonName != "alice" || strings.Join(cert.Subject.Organization, ",") != "ops" || cert.NotAfter.Sub(cert.NotBefore) != 8*time.Hour+pki.ClockSkew {
		t.Errorf("certificate %v, %v to %v", cert.Subject, cert.NotBefore, cert.NotAfter)
	}
	// base64 encodes a value as standard base64, as a kubeconfig's *-data fields take PEM.
	_, keyData, _ := strings.Cut(text, "key-data: ")
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(keyData))
	if err != nil || !strings.HasPrefix(string(key), "-----BEGIN ") || !strings.Contains(string(key), "PRIVATE KEY-----") {
		t.Errorf("key-data %q decodes to %q, %v", keyData, key, err)
	}
	caCert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	if err := cert.CheckSignatureFrom(caCert); err != nil {
		t.Errorf("the leaf is not issued from the material: %v", err)
	}
	if len(res.Trail) != 3 || !strings.HasPrefix(res.Trail[0], "issue   credential from lab/ca, CN=alice O=ops, 8h") || !strings.Contains(res.Trail[0], "OK  sha256:") ||
		!strings.HasSuffix(res.Trail[0], "(credential, redacted)") || res.Trail[1] != "render  kubeconfig"+strings.Repeat(" ", 42)+"OK" || res.Trail[2] != "wrote "+path+" (mode 0600)" {
		t.Errorf("trail %q", res.Trail)
	}
	if strings.Contains(strings.Join(res.Trail, "\n"), "BEGIN") || strings.Contains(log.String(), "BEGIN") || out.Len() != 0 {
		t.Errorf("a credential reached the trail or stdout: %q, %q", res.Trail, out.String())
	}

	// A file is not replaced without --overwrite; - writes to standard output.
	_, err = Run(context.Background(), Request{
		Bundle: bundle(t), Name: "credential", Cluster: "lab", Secrets: s, Documents: documents(),
		Args: map[string]any{"user": "alice"}, Sink: Files{Paths: map[string]string{"kubeconfig": path}, Out: &out},
	})
	if err == nil || err.Error() != path+" exists; pass --overwrite or --kubeconfig <another path>" {
		t.Errorf("an existing file: %v", err)
	}
	if _, err := Run(context.Background(), Request{
		Bundle: bundle(t), Name: "credential", Cluster: "lab", Secrets: s, Documents: documents(),
		Args: map[string]any{"user": "alice"}, Sink: Files{Paths: map[string]string{"kubeconfig": path}, Overwrite: true, Out: &out},
	}); err != nil {
		t.Errorf("--overwrite: %v", err)
	}
	if _, err := Run(context.Background(), Request{
		Bundle: bundle(t), Name: "credential", Cluster: "lab", Secrets: s, Documents: documents(),
		Args: map[string]any{"user": "alice"}, Sink: Files{Paths: map[string]string{"kubeconfig": "-"}, Out: &out},
	}); err != nil || !strings.HasPrefix(out.String(), "server: https://api.lab:6443\n") {
		t.Errorf("-: %v\n%s", err, out.String())
	}
}

// A DENIED step ends the operation with the hook's reason and message.
func TestDeniedStepEndsTheOperation(t *testing.T) {
	refusing := &node{answer: func(*hookv1.RunRequest) (*hookv1.RunResponse, error) {
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_DENIED, Message: "not today", Reason: &nodev1.ReasonDetail{Domain: "acmedb", Reason: "NOT_TODAY"}}, nil
	}}
	other := &node{answer: ok(nil, "")}
	_, err := Run(context.Background(), Request{
		Bundle: bundle(t), Name: "refuse", Cluster: "lab", Documents: documents(),
		Dial: dialer(map[string]*node{"cp0": refusing, "cp1": other}), Sink: Files{Out: &bytes.Buffer{}},
	})
	if d, ok := errors.AsType[*hookcall.Denied](err); !ok || d.Reason != "acmedb/NOT_TODAY" || err.Error() != "refuse: refuse denied it: acmedb/NOT_TODAY: not today" {
		t.Errorf("Run = %v", err)
	}
	if len(other.calls) != 0 {
		t.Error("a denied step was asked of another node")
	}
}

// An on.each step's text output on standard output is each node's message, which the trail then
// leaves out, so every message prints once; a RETRY's message stays in the trail. Written to a
// file, the output leaves the trail its messages.
func TestEachTextOutputOnce(t *testing.T) {
	testwait.Bubble(t, testEachTextOutputOnce)
}

func testEachTextOutputOnce(t *testing.T) {
	settling := func(req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
		if req.Attempt == 1 {
			return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_RETRY, Message: "settling", RetryAfter: durationpb.New(time.Second)}, nil
		}
		return ok(nil, "settled in 2s")(req)
	}
	nodes := map[string]*node{"cp0": {answer: settling}, "cp1": {answer: ok(nil, "settled in 3s")}}
	var out, log bytes.Buffer
	_, err := Run(context.Background(), Request{
		Bundle: bundle(t), Name: "settled", Cluster: "lab", Documents: documents(), Dial: dialer(nodes), Sink: Files{Out: &out}, Log: &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := line("hook", "settle on cp0", "RETRY in 1s  settling") + "\n" + line("hook", "settle on cp0", "OK") + "\n" + line("hook", "settle on cp1", "OK") + "\n"
	if log.String() != want || out.String() != "cp0: settled in 2s\ncp1: settled in 3s\n" {
		t.Errorf("trail:\n%s\nstdout:\n%s", log.String(), out.String())
	}

	// A node that answered keeps its message when a later node fails the step.
	out.Reset()
	log.Reset()
	failing := map[string]*node{"cp0": {answer: ok(nil, "settled in 2s")}, "cp1": {answer: func(*hookv1.RunRequest) (*hookv1.RunResponse, error) {
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_DENIED, Message: "not settled", Reason: &nodev1.ReasonDetail{Domain: "acmedb", Reason: "NOT_TODAY"}}, nil
	}}}
	_, err = Run(context.Background(), Request{
		Bundle: bundle(t), Name: "settled", Cluster: "lab", Documents: documents(), Dial: dialer(failing), Sink: Files{Out: &out}, Log: &log,
	})
	if err == nil || out.String() != "cp0: settled in 2s\n" {
		t.Errorf("Run with cp1 denied = %v, stdout:\n%s", err, out.String())
	}

	path := filepath.Join(t.TempDir(), "settled")
	log.Reset()
	_, err = Run(context.Background(), Request{
		Bundle: bundle(t), Name: "settled", Cluster: "lab", Documents: documents(), Dial: dialer(nodes), Log: &log,
		Sink: Files{Paths: map[string]string{"settled": path}, Out: &out},
	})
	if err != nil || !strings.Contains(log.String(), "OK  settled in 3s") {
		t.Errorf("Run to a file = %v, trail:\n%s", err, log.String())
	}
}

// cancelOn cancels the run once the trail has a line holding the text.
type cancelOn struct {
	bytes.Buffer
	text   string
	cancel context.CancelFunc
}

func (c *cancelOn) Write(p []byte) (int, error) {
	if strings.Contains(string(p), c.text) {
		c.cancel()
	}
	return c.Buffer.Write(p)
}

// A run cancelled after an on.each step's last answer, before its text output, still prints the
// nodes' messages, which the trail leaves to the output.
func TestCancelledAfterStepPrintsItsText(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := &cancelOn{text: "settle on cp1", cancel: cancel}
	nodes := map[string]*node{"cp0": {answer: ok(nil, "settled in 2s")}, "cp1": {answer: ok(nil, "settled in 3s")}}
	var out bytes.Buffer
	_, err := Run(ctx, Request{
		Bundle: bundle(t), Name: "settled", Cluster: "lab", Documents: documents(), Dial: dialer(nodes), Sink: Files{Out: &out}, Log: log,
	})
	if !errors.Is(err, context.Canceled) || out.String() != "cp0: settled in 2s\ncp1: settled in 3s\n" {
		t.Errorf("Run = %v, stdout:\n%s", err, out.String())
	}
}

// RETRY asks again after its delay, on every node of an on.each step, until the context ends.
func TestRetryUntilTimeout(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		retries := 0
		settling := &node{answer: func(req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
			if req.Attempt < 3 {
				retries++
				return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_RETRY, Message: "settling", RetryAfter: durationpb.New(10 * time.Second)}, nil
			}
			return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Message: "settled"}, nil
		}}
		start := time.Now()
		_, err := Run(context.Background(), Request{
			Bundle: bundle(t), Name: "settle", Cluster: "lab", Documents: documents(),
			Dial: dialer(map[string]*node{"cp0": settling, "cp1": &node{answer: ok(nil, "settled")}}), Sink: Files{Out: &bytes.Buffer{}},
		})
		if err != nil || retries != 2 || time.Since(start) != 20*time.Second {
			t.Errorf("Run = %v after %d retries in %v", err, retries, time.Since(start))
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		forever := &node{answer: func(*hookv1.RunRequest) (*hookv1.RunResponse, error) {
			return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_RETRY, Message: "settling", RetryAfter: durationpb.New(10 * time.Second)}, nil
		}}
		_, err = Run(ctx, Request{
			Bundle: bundle(t), Name: "settle", Cluster: "lab", Documents: documents(),
			Dial: dialer(map[string]*node{"cp0": forever, "cp1": forever}), Sink: Files{Out: &bytes.Buffer{}},
		})
		if _, ok := errors.AsType[*hookcall.Retry](err); !ok || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Run past its timeout = %v", err)
		}
	})
}

// An operation whose time is up runs no further step and writes no output.
func TestCancelledOperationDoesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kubeconfig")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, Request{
		Bundle: bundle(t), Name: "credential", Cluster: "lab", Secrets: secrets(t), Documents: documents(),
		Args: map[string]any{"user": "alice"}, Sink: Files{Paths: map[string]string{"kubeconfig": path}, Out: &bytes.Buffer{}},
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the output was written: %v", err)
	}
}

// A hook step whose output is a credential keeps its message, the credential, out of the trail.
func TestCredentialHookMessageRedacted(t *testing.T) {
	b, err := orchestration.Load([]byte(strings.Replace(descriptor, `"output": {"name": "members", "type": "table"}`,
		`"output": {"name": "members", "type": "credential", "file": {"default": "members"}}`, 1)), hooks(t))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "token")
	var log bytes.Buffer
	cp0 := &node{answer: ok(map[string]any{}, "s3cret")}
	res, err := Run(context.Background(), Request{
		Bundle: b, Name: "members", Cluster: "lab", Documents: documents(),
		Dial: dialer(map[string]*node{"cp0": cp0}), Sink: Files{Paths: map[string]string{"members": path}, Out: &bytes.Buffer{}}, Log: &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(res.Trail, "\n"), "s3cret") || strings.Contains(log.String(), "s3cret") {
		t.Errorf("the credential reached the trail: %q", res.Trail)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "s3cret\n" {
		t.Errorf("the credential's file: %q, %v", data, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the credential's mode: %v, %v", fi.Mode(), err)
	}
}

// materials.<name>.trust holds the certificates nodes accept for a CA besides its current one.
func TestMaterialTrust(t *testing.T) {
	s := secrets(t)
	ca := s.Materials["ca"]
	if v := materialVars(s)["ca"].(map[string]any); v["trust"] != ca.Current.Certificate {
		t.Errorf("trust without a rotation: %q", v["trust"])
	}
	other, err := clustersecrets.GenerateValue(materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: "other"}, Lifetime: "87600h"}, now)
	if err != nil {
		t.Fatal(err)
	}
	ca.Accepted = []clustersecrets.Value{{Certificate: other.Certificate}}
	if v := materialVars(s)["ca"].(map[string]any); v["trust"] != ca.Current.Certificate+other.Certificate || v["cert"] != ca.Current.Certificate {
		t.Errorf("trust with an accepted CA: %q", v["trust"])
	}
}

// materials.<name>.trust trusts the next CA only once every node accepts it, as leaves are
// issued from it from then on; before, a rendered file trusts the old CA alone.
func TestTrustFollowsIssuerOf(t *testing.T) {
	s := secretstest.Cluster(t, "lab", now)
	if err := s.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: "cas"}, secretstest.Declarations(), now); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		fps, err := pki.Fingerprints(materialVars(s)["ca"].(map[string]any)["trust"].(string))
		if err != nil {
			t.Fatal(err)
		}
		return len(fps)
	}
	if n := count(); n != 1 {
		t.Fatalf("the accept phase not applied: trust holds %d CAs, want the old one alone", n)
	}
	if err := s.RecordApplied(now); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("the accept phase applied: trust holds %d CAs, want both", n)
	}
}

// A run of an operation with derivesFrom returns the versions of those materials as it read
// them and when the first leaf it issued expires; a failed run returns neither.
func TestRunRecordsVersionsAndExpiry(t *testing.T) {
	r := renderRequest(t, secrets(t))
	r.Sink, r.Args["validity"] = &recorded{got: map[string]string{}}, "2h"
	res, err := Run(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Versions(r.Secrets, []string{"ca"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Materials, want) {
		t.Errorf("materials %+v, want %+v", res.Materials, want)
	}
	if !res.Expires.Equal(now.Add(2 * time.Hour)) {
		t.Errorf("expires %s, want %s", res.Expires, now.Add(2*time.Hour))
	}
	r.Args["validity"] = "nonsense"
	if res, err := Run(t.Context(), r); err == nil || res.Materials != nil || !res.Expires.IsZero() {
		t.Errorf("a failed run: %+v, %v", res, err)
	}
}

// An operation without derivesFrom returns no versions.
func TestRunWithoutDerivesFrom(t *testing.T) {
	r := renderRequest(t, secrets(t))
	r.Name, r.Args, r.Sink = "refuse", nil, &recorded{got: map[string]string{}}
	r.Dial = dialer(map[string]*node{"cp1": {answer: ok(nil, "")}})
	res, err := Run(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if res.Materials != nil || !res.Expires.IsZero() {
		t.Errorf("result %+v", res)
	}
}

// Files records the absolute path each output went to; one written to Out is not recorded.
func TestFilesRecordsWhereOutputsWent(t *testing.T) {
	t.Chdir(t.TempDir())
	f := Files{Paths: map[string]string{"kubeconfig": "admin.kubeconfig", "members": "-"}, Out: io.Discard, Written: map[string]string{}}
	for _, o := range []orchestration.Output{{Name: "kubeconfig", Type: orchestration.OutputCredential}, {Name: "members", Type: orchestration.OutputText}} {
		if _, err := f.Write(o, "x\n", false); err != nil {
			t.Fatal(err)
		}
	}
	wd, _ := os.Getwd()
	if !maps.Equal(f.Written, map[string]string{"kubeconfig": filepath.Join(wd, "admin.kubeconfig")}) {
		t.Errorf("written %v", f.Written)
	}
}
