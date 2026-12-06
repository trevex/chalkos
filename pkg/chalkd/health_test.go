package chalkd

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf16"

	"google.golang.org/protobuf/encoding/protojson"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/hook/runner"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/testwait"
	"github.com/trevex/chalkos/pkg/tool/tooltest"
	"github.com/trevex/chalkos/pkg/uki/ukitest"
)

// bootUnits is what systemctl lists of the units multi-user.target and sysinit.target pull in.
const bootUnits = "multi-user.target\n  chalkd.service\n  broken.service\n  timers.target\n  cleanup.timer\nsysinit.target\n  systemd-journald.service\n"

// chalkdServing stands for chalkd: a TLS server that completes handshakes with the node's
// certificate, whose file it returns with its address.
func chalkdServing(t *testing.T) (addr, cert string) {
	t.Helper()
	self, err := pki.SelfSigned("n1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cert = filepath.Join(t.TempDir(), "node.pem")
	write(t, cert, self.Certificate+self.Key)
	pair, err := tls.X509KeyPair([]byte(self.Certificate), []byte(self.Key))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), cert
}

func TestHealthOfAPlainImage(t *testing.T) {
	addr, cert := chalkdServing(t)
	other, _ := chalkdServing(t)
	units := tooltest.Rule{Prefix: "systemctl list-dependencies --all --plain --no-legend --no-pager multi-user.target sysinit.target", Out: bootUnits}
	failed := func(names ...string) tooltest.Rule {
		var out string
		for _, n := range names {
			out += n + " loaded failed failed Something\n"
		}
		return tooltest.Rule{Prefix: "systemctl list-units --state=failed", Out: out}
	}
	for _, tc := range []struct {
		name   string
		chalkd string
		rules  []tooltest.Rule
		ignore []string
		want   string
	}{
		{"healthy", addr, []tooltest.Rule{units}, nil, ""},
		{"chalkd not serving", "127.0.0.1:1", []tooltest.Rule{units}, nil, "chalkd does not serve"},
		{"another server than chalkd", other, []tooltest.Rule{units}, nil, "does not present the node's certificate"},
		{"config not applied", addr, []tooltest.Rule{{Prefix: "systemctl is-active chalkos-config.service", Err: errors.New("inactive")}, units}, nil, "the config was not applied"},
		{"a failed unit of the boot", addr, []tooltest.Rule{units, failed("broken.service", "cleanup.service")}, nil, "units failed: broken.service"},
		// A job a timer or a socket started is not part of the boot.
		{"a failed timer job", addr, []tooltest.Rule{units, failed("cleanup.service")}, nil, ""},
		{"a failed unit ignored", addr, []tooltest.Rule{units, failed("broken.service")}, []string{"broken.service"}, ""},
		{"the boot's units unknown", addr, []tooltest.Rule{{Prefix: "systemctl list-dependencies", Err: errors.New("exit status 1")}, failed("broken.service")}, nil, "the units of the boot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &Health{Run: &tooltest.Runner{Rules: tc.rules}, Chalkd: tc.chalkd, NodeCertificate: cert, IgnoreUnits: tc.ignore}
			checkHealth(t, h, tc.want)
		})
	}
}

// healthHook is a flavor's health check with a fixed verdict.
type healthHook struct {
	checked bool
	err     error
}

func (h healthHook) Health(context.Context) (bool, error) { return h.checked, h.err }

// The flavor decides once it checked; until then, and on a plain image, the common checks decide.
func TestHealthAsksTheFlavor(t *testing.T) {
	addr, cert := chalkdServing(t)
	notApplied := tooltest.Rule{Prefix: "systemctl is-active chalkos-config.service", Err: errors.New("inactive")}
	for _, tc := range []struct {
		name   string
		flavor flavor.Health
		want   string
		// common is whether the common checks run.
		common bool
	}{
		{"the flavor decides", healthHook{true, errors.New("the service is not ready")}, "the service is not ready", false},
		{"the flavor does not decide", healthHook{}, "the config was not applied", true},
		{"the flavor is healthy", healthHook{true, nil}, "", false},
		{"a plain image", nil, "the config was not applied", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &tooltest.Runner{Rules: []tooltest.Rule{notApplied}}
			checkHealth(t, &Health{Run: r, Flavor: tc.flavor, Chalkd: addr, NodeCertificate: cert}, tc.want)
			if common := len(r.Calls) > 0; common != tc.common {
				t.Errorf("common checks ran: %v, want %v (%q)", common, tc.common, r.Calls)
			}
		})
	}
}

func checkHealth(t *testing.T, h *Health, want string) {
	t.Helper()
	err := h.Check(context.Background())
	switch {
	case want == "" && err != nil:
		t.Errorf("not healthy: %v", err)
	case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
		t.Errorf("health = %v, want %q", err, want)
	}
}

// espWith is a health check of a node whose ESP holds the UKIs; see writeESP.
func espWith(t *testing.T, booted string, files ...string) *Health {
	t.Helper()
	root := t.TempDir()
	h := &Health{ESP: filepath.Join(root, "esp"), EFIVars: filepath.Join(root, "efivars"), Cmdline: filepath.Join(root, "cmdline"),
		Record: filepath.Join(root, "var", "failed-boot")}
	writeESP(t, h.ESP, h.EFIVars, h.Cmdline, booted, files...)
	return h
}

// writeESP writes UKIs to an ESP, chalkos_<generation>.efi with or without a tries counter or
// staged as .staged-chalkos_<generation>.efi, each booting the store whose root hash repeats the
// generation's digit in ASCII, 0x32 for generation 2, and marks the named one as the entry the
// node booted from that store.
func writeESP(t *testing.T, esp, efivars, cmdline, booted string, files ...string) {
	t.Helper()
	hash := func(file string) string {
		return strings.Repeat(fmt.Sprintf("%02x", strings.TrimPrefix(strings.TrimPrefix(file, ".staged-"), "chalkos_")[0]), 32)
	}
	for _, f := range files {
		write(t, filepath.Join(esp, "EFI", "Linux", f), string(ukitest.UKI(map[string]string{"IMAGE_ID": "chalkos", "IMAGE_VERSION": ""}, "usrhash="+hash(f))))
	}
	value := []byte{7, 0, 0, 0}
	for _, u := range utf16.Encode([]rune(booted + "\x00")) {
		value = binary.LittleEndian.AppendUint16(value, u)
	}
	write(t, filepath.Join(efivars, "LoaderEntrySelected-4a67b082-0a4c-41cf-b6c7-440b29bb8c4f"), string(value))
	write(t, cmdline, "init=/x usrhash="+hash(booted)+"\n")
}

// journalRule is the journal of a boot that never became healthy.
var journalRule = tooltest.Rule{Prefix: "journalctl --boot --no-pager --output=short-iso --lines=30 --unit=chalkd.service --unit=chalkos-health.service", Out: "chalkd[1]: not healthy yet: chalkd does not serve\n"}

// failedHeader is the first line of a record of a failed boot of generation 2, as writeESP builds
// it.
var failedHeader = "usrhash=" + strings.Repeat("32", 32) + " generation=2"

// TestHealthWaitReboots waits for a boot that never becomes healthy, records its journal on VAR,
// and reboots only while the boot loader counts it and has somewhere to go.
func TestHealthWaitReboots(t *testing.T) {
	_, cert := chalkdServing(t)
	for _, tc := range []struct {
		name   string
		h      *Health
		reboot bool
	}{
		{"a try with tries left", espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi"), true},
		{"the last try", espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+0-3.efi"), true},
		{"a blessed boot", espWith(t, "chalkos_2.efi", "chalkos_1+0-3.efi", "chalkos_2.efi"), false},
		{"nothing to fall back to", espWith(t, "chalkos_2.efi", "chalkos_2+0-4.efi"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &tooltest.Runner{Rules: []tooltest.Rule{journalRule}}
			tc.h.Run, tc.h.Chalkd, tc.h.NodeCertificate, tc.h.Interval = r, "127.0.0.1:1", cert, 10*time.Millisecond
			err := tc.h.Wait(context.Background(), 50*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), "did not become healthy") {
				t.Errorf("wait = %v", err)
			}
			rebooted := strings.Contains(strings.Join(r.Calls, "\n"), "systemctl reboot --no-block")
			if rebooted != tc.reboot {
				t.Errorf("rebooted: %v, want %v", rebooted, tc.reboot)
			}
			record, _ := os.ReadFile(tc.h.Record)
			if lines := strings.Split(string(record), "\n"); len(lines) != 4 || lines[0] != failedHeader || lines[1] != "chalkd[1]: not healthy yet: chalkd does not serve" || !strings.HasPrefix(lines[2], "the node did not become healthy within 50ms: chalkd does not serve") {
				t.Errorf("record:\n%s", record)
			}
		})
	}
}

// TestHealthWaitHealthy finds a boot healthy without rebooting, and forgets the record of a
// failed boot once a boot the loader counts was found healthy: that image boots for good now.
func TestHealthWaitHealthy(t *testing.T) {
	addr, cert := chalkdServing(t)
	for _, tc := range []struct {
		name   string
		h      *Health
		forget bool
	}{
		{"a counted boot", espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi"), true},
		{"a blessed boot", espWith(t, "chalkos_2.efi", "chalkos_3+0-3.efi", "chalkos_2.efi"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &tooltest.Runner{}
			tc.h.Run, tc.h.Chalkd, tc.h.NodeCertificate = r, addr, cert
			write(t, tc.h.Record, "usrhash="+strings.Repeat("33", 32)+" generation=3\nchalkd[1]: not healthy yet\n")
			if err := tc.h.Wait(context.Background(), time.Minute); err != nil || len(r.Calls) == 0 || strings.Contains(strings.Join(r.Calls, "\n"), "reboot") {
				t.Errorf("a healthy boot: %v, %q", err, r.Calls)
			}
			if _, err := os.Stat(tc.h.Record); errors.Is(err, fs.ErrNotExist) != tc.forget {
				t.Errorf("the record of the failed boot: %v, want it forgotten: %v", err, tc.forget)
			}
		})
	}
}

// TestHealthWaitEndsAtTheDeadline gives up once the timeout passed, also while a check hangs:
// systemd's own timeout must not stop the health check before it decided.
func TestHealthWaitEndsAtTheDeadline(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	// A server that accepts connections and never answers a handshake.
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { conn.Close() })
		}
	}()
	h := espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi")
	r := &tooltest.Runner{Rules: []tooltest.Rule{journalRule}}
	_, cert := chalkdServing(t)
	h.Run, h.Chalkd, h.NodeCertificate = r, ln.Addr().String(), cert
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- h.Wait(context.Background(), 300*time.Millisecond) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "did not become healthy") {
			t.Errorf("wait = %v", err)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("the wait of 300ms took %v", took)
		}
		if !strings.Contains(strings.Join(r.Calls, "\n"), "systemctl reboot --no-block") {
			t.Error("the node was not rebooted")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wait of 300ms still runs after 10s")
	}
}

// TestHealthStopped reboots a counted boot whose health check ended before it decided, stopped by
// systemd or crashed, as Wait would have, and nothing after a check that decided.
func TestHealthStopped(t *testing.T) {
	for _, tc := range []struct {
		name           string
		h              *Health
		result, status string
		reboot         bool
	}{
		{"a check that decided", espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi"), "exit-code", "1", false},
		{"a healthy boot", espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi"), "success", "0", false},
		{"a check timed out", espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi"), "timeout", "1", true},
		{"a check killed", espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+0-3.efi"), "signal", "KILL", true},
		{"a check that crashed", espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi"), "exit-code", "2", true},
		{"a check timed out with nothing to fall back to", espWith(t, "chalkos_2.efi", "chalkos_2+0-4.efi"), "timeout", "1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &tooltest.Runner{Rules: []tooltest.Rule{journalRule}}
			tc.h.Run = r
			tc.h.Stopped(context.Background(), tc.result, tc.status)
			if rebooted := strings.Contains(strings.Join(r.Calls, "\n"), "systemctl reboot --no-block"); rebooted != tc.reboot {
				t.Errorf("rebooted: %v, want %v", rebooted, tc.reboot)
			}
			record, _ := os.ReadFile(tc.h.Record)
			if decided := tc.status == "1" && tc.result == "exit-code" || tc.result == "success"; decided != (len(record) == 0) {
				t.Errorf("record:\n%s", record)
			}
		})
	}
}

// TestHealthPresentsTheNodeCertificate checks that the health check completes chalkd's handshake
// with the node's certificate, so chalkd has no refusal to log every few seconds.
func TestHealthPresentsTheNodeCertificate(t *testing.T) {
	self, err := pki.SelfSigned("n1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "node.pem")
	write(t, path, self.Certificate+self.Key)
	pair, err := tls.X509KeyPair([]byte(self.Certificate), []byte(self.Key))
	if err != nil {
		t.Fatal(err)
	}
	presented := make(chan int, 1)
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequireAnyClientCert, VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
		presented <- len(raw)
		return nil
	}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	checkHealth(t, &Health{Run: &tooltest.Runner{}, Chalkd: srv.Listener.Addr().String(), NodeCertificate: path}, "")
	select {
	case n := <-presented:
		if n != 1 {
			t.Errorf("the check presented %d certificates", n)
		}
	case <-time.After(10 * time.Second):
		t.Error("chalkd never saw the node's certificate")
	}
}

// A trial's health check leaves out its own units besides the image's, and leaves the image's
// check as it was.
func TestHealthCheckIgnoring(t *testing.T) {
	addr, cert := chalkdServing(t)
	units := tooltest.Rule{Prefix: "systemctl list-dependencies --all --plain --no-legend --no-pager multi-user.target sysinit.target", Out: bootUnits}
	failed := tooltest.Rule{Prefix: "systemctl list-units --state=failed", Out: "broken.service loaded failed failed Something\nchalkd.service loaded failed failed Something\n"}
	h := &Health{Run: &tooltest.Runner{Rules: []tooltest.Rule{units, failed}}, Chalkd: addr, NodeCertificate: cert, IgnoreUnits: []string{"chalkd.service"}}
	if err := h.CheckIgnoring(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "units failed: broken.service") || strings.Contains(err.Error(), "chalkd.service") {
		t.Errorf("without the trial's units: %v", err)
	}
	if err := h.CheckIgnoring(context.Background(), []string{"broken.service"}); err != nil {
		t.Errorf("with broken.service left out: %v", err)
	}
	if len(h.IgnoreUnits) != 1 {
		t.Errorf("the image's units became %q", h.IgnoreUnits)
	}
}

// bootArgs are the arguments of the node health hook of nodeHealth.
type bootArgs struct {
	Node string `json:"node"`
}

// nodeHealth is the health check of node n1 of the hook tests' image, serving at addr with the
// certificate cert, whose descriptor names the node health hook local-ready, of the timeout given.
// local-ready answers each look with the next of answers, RunResponses in JSON, and with the last
// once they ran out.
func nodeHealth(t *testing.T, addr, cert string, timeout time.Duration, answers ...string) (*Health, *fixtureRunner, *fakeJournal) {
	t.Helper()
	s, r, j, b := nodeHookServer(t, timeout, answers...)
	h := &Health{Run: &tooltest.Runner{}, Chalkd: addr, NodeCertificate: cert}
	if err := h.UseNodeHooks(s, b, "n1"); err != nil {
		t.Fatal(err)
	}
	return h, r, j
}

// nodeHookServer is the server of nodeHealth and the bundle of its image.
func nodeHookServer(t *testing.T, timeout time.Duration, answers ...string) (*Server, *fixtureRunner, *fakeJournal, *orchestration.Bundle) {
	t.Helper()
	s, r, j := hookServer(t)
	write(t, s.Paths.BootID, "b00t\n")
	s.HookTable = hookTable(t, func(schemas map[string]*hookv1.HookSchema) {
		schemas["local-ready"] = hook.Read("local-ready", func(context.Context, hook.Call, bootArgs) hook.Result[hook.None] {
			return hook.OK(hook.None{}, "")
		}, hook.Reasons("WAL_CORRUPT"), hook.Timeout(timeout)).Schema()
	})
	var looks int
	r.script = func(context.Context, runner.Program, io.Writer) ([]byte, error) {
		answer := answers[min(looks, len(answers)-1)]
		looks++
		return []byte(`{"run": ` + answer + `}`), nil
	}
	b := &orchestration.Bundle{Hooks: s.HookTable, Descriptor: &orchestration.Descriptor{APIVersion: orchestration.APIVersion, Flavor: hookFlavor,
		Health: &orchestration.Health{Node: []orchestration.Step{{Hook: "local-ready", Args: map[string]string{"node": "node.name"}}}}}}
	return s, r, j, b
}

// programRequest is the request a hook program read.
func programRequest(t *testing.T, p runner.Program) *hookv1.ProgramRequest {
	t.Helper()
	var req hookv1.ProgramRequest
	if err := protojson.Unmarshal(p.Stdin, &req); err != nil {
		t.Fatal(err)
	}
	return &req
}

// A node health hook runs on the booting node after the other checks, for a run of the boot.
func TestHealthNodeHookOK(t *testing.T) {
	addr, cert := chalkdServing(t)
	h, r, _ := nodeHealth(t, addr, cert, time.Minute, `{"result": "RESULT_OK", "message": "ready"}`)
	if err := h.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := r.programs()
	if len(calls) != 1 {
		t.Fatalf("%d calls", len(calls))
	}
	req := programRequest(t, calls[0])
	if run := req.Run; run.Hook != "local-ready" || run.Run != "boot-b00t" || run.Step != "health/n1/local-ready" || run.Target != "n1" ||
		run.Args.AsMap()["node"] != "n1" || req.Self != "n1" {
		t.Errorf("request %v", req)
	}
	// A boot whose common checks fail does not ask the hook.
	h.Run = &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "systemctl is-active chalkos-config.service", Err: errors.New("inactive")}}}
	if err := h.Check(context.Background()); err == nil || len(r.programs()) != 1 {
		t.Errorf("a boot without its config: %v after %d calls", err, len(r.programs()))
	}
}

// A hook's RETRY keeps the check waiting for the delay it asks.
func TestHealthNodeHookRetry(t *testing.T) {
	addr, cert := chalkdServing(t)
	retry := `{"result": "RESULT_RETRY", "retryAfter": "5s", "message": "replaying the WAL"}`
	h, r, _ := nodeHealth(t, addr, cert, time.Minute, retry, retry, `{"result": "RESULT_OK"}`)
	h.Interval = time.Hour
	testwait.Bubble(t, func(t *testing.T) {
		start := time.Now()
		if err := h.Wait(context.Background(), time.Minute); err != nil {
			t.Fatal(err)
		}
		if looks, took := len(r.programs()), time.Since(start); looks != 3 || took != 10*time.Second {
			t.Errorf("healthy after %d looks and %v, want 3 and 10s", looks, took)
		}
	})
}

// A hook's DENIED fails the boot at once, and the record of the failed boot says why.
func TestHealthNodeHookDenied(t *testing.T) {
	addr, cert := chalkdServing(t)
	h, r, _ := nodeHealth(t, addr, cert, time.Minute,
		`{"result": "RESULT_DENIED", "reason": {"reason": "WAL_CORRUPT"}, "message": "wal segment 0000000A unreadable"}`)
	e := espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi")
	h.ESP, h.EFIVars, h.Cmdline, h.Record = e.ESP, e.EFIVars, e.Cmdline, e.Record
	h.Run = &tooltest.Runner{Rules: []tooltest.Rule{journalRule}}
	const want = `health check acmedb/local-ready DENIED acmedb/WAL_CORRUPT "wal segment 0000000A unreadable"`
	if err := h.Wait(context.Background(), time.Hour); err == nil || err.Error() != want {
		t.Errorf("wait = %v, want %s", err, want)
	}
	if looks := len(r.programs()); looks != 1 {
		t.Errorf("%d looks, want 1", looks)
	}
	record, _ := os.ReadFile(h.Record)
	if lines := strings.Split(strings.TrimSpace(string(record)), "\n"); lines[0] != failedHeader || lines[len(lines)-1] != want {
		t.Errorf("record:\n%s", record)
	}
}

// Once the flavor's own check fails, the hooks are not asked.
func TestHealthNodeHookAfterPlugin(t *testing.T) {
	addr, cert := chalkdServing(t)
	h, r, _ := nodeHealth(t, addr, cert, time.Minute, `{"result": "RESULT_OK"}`)
	h.Flavor = healthHook{true, errors.New("the service is not ready")}
	if err := h.Check(context.Background()); err == nil || err.Error() != "the service is not ready" || len(r.programs()) != 0 {
		t.Errorf("check = %v after %d calls", err, len(r.programs()))
	}
	// A flavor that found the node healthy leaves the hooks to decide.
	h.Flavor = healthHook{true, nil}
	if err := h.Check(context.Background()); err != nil || len(r.programs()) != 1 {
		t.Errorf("check = %v after %d calls", err, len(r.programs()))
	}
}

// A hook has what is left of the boot's health deadline, at most its own timeout.
func TestHealthNodeHookTimeout(t *testing.T) {
	addr, cert := chalkdServing(t)
	for _, tc := range []struct {
		name          string
		timeout, want time.Duration
	}{
		{"the boot's deadline", 5 * time.Minute, time.Minute},
		{"the hook's timeout", 10 * time.Second, 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, r, _ := nodeHealth(t, addr, cert, tc.timeout, `{"result": "RESULT_OK"}`)
			testwait.Bubble(t, func(t *testing.T) {
				start := time.Now()
				if err := h.Wait(context.Background(), time.Minute); err != nil {
					t.Fatal(err)
				}
				if deadline := programRequest(t, r.programs()[0]).Deadline.AsTime(); !deadline.Equal(start.Add(tc.want)) {
					t.Errorf("deadline %v after the start, want %v", deadline.Sub(start), tc.want)
				}
			})
		})
	}
}

func TestNodeNameOf(t *testing.T) {
	_, cert := chalkdServing(t)
	if name, err := NodeNameOf(cert); err != nil || name != "n1" {
		t.Errorf("name %q, %v", name, err)
	}
}

// blockingHook has r's program wait until release closes or its call's context ends, and answer
// OK then.
func blockingHook(r *fixtureRunner, release <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.script = func(ctx context.Context, _ runner.Program, _ io.Writer) ([]byte, error) {
		select {
		case <-release:
			return []byte(`{"run": {"result": "RESULT_OK"}}`), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Status's checks share one run of the node health hooks and reuse its answer for a while, without
// logging it; the boot's health check and a trial's confirmation always ask the hooks again.
func TestHealthNodeHookRecent(t *testing.T) {
	addr, cert := chalkdServing(t)
	h, r, j := nodeHealth(t, addr, cert, time.Minute, `{"result": "RESULT_OK"}`)
	testwait.Bubble(t, func(t *testing.T) {
		looks := func() int { return len(r.programs()) }
		release := make(chan struct{})
		blockingHook(r, release)
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				if err := h.CheckRecent(context.Background()); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		if n := looks(); n != 1 {
			t.Errorf("two status checks at once ran the hook %d times, want once", n)
		}
		close(release)
		wg.Wait()
		for _, l := range j.all() {
			if strings.Contains(l.line.Message, "answered") {
				t.Errorf("a status check logged %q", l.line.Message)
			}
		}
		time.Sleep(recentHooks - time.Second)
		if err := h.CheckRecent(context.Background()); err != nil || looks() != 1 {
			t.Errorf("a status check within %v: %v after %d looks, want the answer before", recentHooks, err, looks())
		}
		if err := h.CheckIgnoring(context.Background(), nil); err != nil || looks() != 2 {
			t.Errorf("a trial's check: %v after %d looks, want a look of its own", err, looks())
		}
		if last := j.all()[len(j.all())-1].line.Message; last != "local-ready answered RESULT_OK: " {
			t.Errorf("a trial's check logged %q last, want its answer", last)
		}
		time.Sleep(time.Second)
		if err := h.CheckRecent(context.Background()); err != nil || looks() != 3 {
			t.Errorf("a status check after %v: %v after %d looks, want a new look", recentHooks, err, looks())
		}
	})
}

// A status check whose caller gives up ends the shared run for it alone: a caller that waited for
// that run starts its own, whose answer the next check reuses.
func TestHealthNodeHookRecentCanceled(t *testing.T) {
	addr, cert := chalkdServing(t)
	h, r, _ := nodeHealth(t, addr, cert, time.Minute, `{"result": "RESULT_OK"}`)
	testwait.Bubble(t, func(t *testing.T) {
		looks := func() int { return len(r.programs()) }
		release := make(chan struct{})
		blockingHook(r, release)
		ctx, cancel := context.WithCancel(context.Background())
		var errA, errB error
		var wg sync.WaitGroup
		wg.Go(func() { errA = h.CheckRecent(ctx) })
		synctest.Wait()
		wg.Go(func() { errB = h.CheckRecent(context.Background()) })
		synctest.Wait()
		cancel()
		synctest.Wait()
		if !errors.Is(errA, context.Canceled) {
			t.Errorf("the caller that gave up: %v, want %v", errA, context.Canceled)
		}
		if n := looks(); n != 2 {
			t.Errorf("%d looks once the first caller gave up, want 2", n)
		}
		close(release)
		wg.Wait()
		if errB != nil {
			t.Errorf("the caller that waited: %v", errB)
		}
		if err := h.CheckRecent(context.Background()); err != nil || looks() != 2 {
			t.Errorf("the next status check: %v after %d looks, want the waiting caller's answer", err, looks())
		}
	})
}

// The boot's health check sets the node health hooks up in its checks: a node certificate written
// late is waited for, and a bundle that does not load leaves each check unhealthy with the error,
// trying again, until the wait's deadline records the boot.
func TestHealthNodeHooksSetUpInTheChecks(t *testing.T) {
	addr, cert := chalkdServing(t)
	data, err := os.ReadFile(cert)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("a certificate written late", func(t *testing.T) {
		s, r, _, b := nodeHookServer(t, time.Minute, `{"result": "RESULT_OK"}`)
		late := filepath.Join(t.TempDir(), "node.pem")
		h := &Health{Run: &tooltest.Runner{}, Chalkd: addr, NodeCertificate: late}
		h.NodeHooksAtCheck(s, func() (*orchestration.Bundle, error) { return b, nil })
		testwait.Bubble(t, func(t *testing.T) {
			go func() {
				time.Sleep(12 * time.Second)
				write(t, late, string(data))
			}()
			start := time.Now()
			if err := h.Wait(context.Background(), time.Minute); err != nil {
				t.Fatal(err)
			}
			if took, looks := time.Since(start), len(r.programs()); took != 15*time.Second || looks != 1 {
				t.Errorf("healthy after %v and %d looks, want 15s and 1", took, looks)
			}
			if run := programRequest(t, r.programs()[0]).Run; run.Target != "n1" {
				t.Errorf("request %v", run)
			}
		})
	})
	t.Run("a bundle that does not load", func(t *testing.T) {
		s, r, _, _ := nodeHookServer(t, time.Minute, `{"result": "RESULT_OK"}`)
		h := espWith(t, "chalkos_2.efi", "chalkos_1.efi", "chalkos_2+2-1.efi")
		h.Run, h.Chalkd, h.NodeCertificate = &tooltest.Runner{Rules: []tooltest.Rule{journalRule}}, addr, cert
		loads := 0
		h.NodeHooksAtCheck(s, func() (*orchestration.Bundle, error) {
			loads++
			return nil, errors.New("hooks.json: unexpected end of JSON input")
		})
		const want = "the node health hooks: hooks.json: unexpected end of JSON input"
		for range 2 {
			if err := h.Check(context.Background()); err == nil || err.Error() != want {
				t.Errorf("check = %v, want %s", err, want)
			}
		}
		if loads != 2 {
			t.Errorf("%d loads, want one per check", loads)
		}
		// The wait ends at its deadline with the boot recorded; its last check, which the deadline
		// may cut short in chalkd's handshake, gives the record's line.
		h.Interval = 10 * time.Millisecond
		if err := h.Wait(context.Background(), 50*time.Millisecond); err == nil || !strings.HasPrefix(err.Error(), "the node did not become healthy within 50ms: ") {
			t.Errorf("wait = %v", err)
		}
		record, _ := os.ReadFile(h.Record)
		if lines := strings.Split(strings.TrimSpace(string(record)), "\n"); !strings.HasPrefix(lines[len(lines)-1], "the node did not become healthy within 50ms: ") || len(r.programs()) != 0 {
			t.Errorf("record:\n%s", record)
		}
	})
}

// The units the image requires must be active: one that is starting keeps the boot from being
// healthy and says what it waits for, as must one that is inactive or failed.
func TestHealthRequiredUnits(t *testing.T) {
	addr, cert := chalkdServing(t)
	units := tooltest.Rule{Prefix: "systemctl list-dependencies --all --plain --no-legend --no-pager multi-user.target sysinit.target", Out: bootUnits}
	show := func(out string) tooltest.Rule {
		return tooltest.Rule{Prefix: "systemctl show --property=Id,ActiveState,StatusText acme-agent.service", Out: out}
	}
	for _, tc := range []struct {
		name string
		show tooltest.Rule
		want string
	}{
		{"active", show("Id=acme-agent.service\nActiveState=active\nStatusText=serving\n"), ""},
		{"starting", show("Id=acme-agent.service\nActiveState=activating\nStatusText=waiting for member db-2\n"),
			`acme-agent.service is activating ("waiting for member db-2")`},
		{"inactive", show("Id=acme-agent.service\nActiveState=inactive\nStatusText=\n"), "acme-agent.service is inactive"},
		{"unknown", tooltest.Rule{Prefix: "systemctl show", Err: errors.New("exit status 1")}, "the units the image requires"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &Health{Run: &tooltest.Runner{Rules: []tooltest.Rule{units, tc.show}}, Chalkd: addr, NodeCertificate: cert, RequireUnits: []string{"acme-agent.service"}}
			checkHealth(t, h, tc.want)
		})
	}
}
