package chalkd

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/diagnostics"
	"github.com/chalkos-dev/chalkos/pkg/install"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
	"github.com/chalkos-dev/chalkos/pkg/upgrade"
)

// stalledRequests are the requests of a client that sends nothing until release is closed, and
// then closes its side. receiving is closed once the call waits for the first request.
type stalledRequests[M any] struct {
	once               sync.Once
	receiving, release chan struct{}
}

func newStalledRequests[M any]() *stalledRequests[M] {
	return &stalledRequests[M]{receiving: make(chan struct{}), release: make(chan struct{})}
}

func (r *stalledRequests[M]) Receive() (M, error) {
	r.once.Do(func() { close(r.receiving) })
	<-r.release
	var none M
	return none, io.EOF
}

// An upgrade whose client sends no header holds no lock, so a delivery goes ahead.
func TestUpgradeWithoutAHeaderHoldsNoLock(t *testing.T) {
	s, _ := configServer(t)
	in := newStalledRequests[*nodev1.UpgradeRequest]()
	done := make(chan error, 1)
	go func() {
		_, err := s.upgrade(context.Background(), in)
		done <- err
	}()
	<-in.receiving
	if _, err := sendConfig(s, nextConfig); err != nil {
		t.Errorf("the delivery during the upgrade's wait for its header: %v", err)
	}
	close(in.release)
	if err := <-done; codeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("upgrade = %v, want the missing header refused", err)
	}
}

// An install whose client sends no header holds no lock either.
func TestInstallWithoutAHeaderHoldsNoLock(t *testing.T) {
	s, _ := newTestServer(t, maintenance, vda)
	in := newStalledRequests[*nodev1.InstallRequest]()
	done := make(chan error, 1)
	go func() {
		_, err := s.install(context.Background(), in)
		done <- err
	}()
	<-in.receiving
	if !s.mu.TryLock() {
		t.Error("the install holds s.mu while it waits for its header")
	} else {
		s.mu.Unlock()
	}
	close(in.release)
	if err := <-done; codeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("install = %v, want the missing header refused", err)
	}
}

// The stream of an upgrade or an install whose client sends nothing ends after the idle bound,
// over HTTP/2 as chalkctl calls.
func TestIdleStreamsEnd(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      nodev1.Mode
		procedure string
	}{
		{"upgrade", normal, nodev1connect.NodeServiceUpgradeProcedure},
		{"install", maintenance, nodev1connect.NodeServiceInstallProcedure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestServer(t, tc.mode, vda)
			s.streamIdle = 100 * time.Millisecond
			addr := serve(t, s, newCreds(t), nil)
			// The request's body sends nothing until the test ends.
			body, w := io.Pipe()
			t.Cleanup(func() { w.Close() })
			req, err := http.NewRequest(http.MethodPost, "https://"+addr+tc.procedure, body)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/connect+proto")
			hc := &http.Client{Transport: &http.Transport{
				TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
				ForceAttemptHTTP2: true,
			}}
			t.Cleanup(hc.CloseIdleConnections)
			start := time.Now()
			resp, err := hc.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.ProtoMajor != 2 {
				t.Errorf("the call used %s, want HTTP/2", resp.Proto)
			}
			if !strings.Contains(string(got), "deadline_exceeded") || !strings.Contains(string(got), "the client sent nothing for 100ms") {
				t.Errorf("the call ended with %q, want the idle bound named", got)
			}
			if took := time.Since(start); took < s.streamIdle {
				t.Errorf("the call ended after %v, before the idle bound", took)
			}
		})
	}
}

// Reboot and Shutdown wait for a change of the node and then refuse, naming it; forced, they act
// at once. Once the change ended they act and keep the changes' locks once the node goes down,
// so no change starts and Drain waits for none; a reboot that fails to start releases them.
func TestRebootWaitsForChanges(t *testing.T) {
	s, _ := newTestServer(t, normal, vda)
	var rebooted, poweredOff int
	var rebootErr error
	s.RebootNode = func() error {
		rebooted++
		if s.upgrading.TryLock() {
			s.upgrading.Unlock()
			t.Error("the reboot does not hold the changes' locks")
		}
		return rebootErr
	}
	s.PowerOffNode = func() error { poweredOff++; return nil }
	reboot := func(force bool) error {
		_, err := s.Reboot(context.Background(), &nodev1.RebootRequest{Force: force})
		return err
	}
	shutdown := func(force bool) error {
		_, err := s.Shutdown(context.Background(), &nodev1.ShutdownRequest{Force: force})
		return err
	}
	unlock, err := s.lockSlots(context.Background(), "an upgrade")
	if err != nil {
		t.Fatal(err)
	}
	testwait.Bubble(t, func(t *testing.T) {
		for _, call := range []func(bool) error{reboot, shutdown} {
			start := time.Now()
			err := call(false)
			if codeOf(err) != connect.CodeAborted || !strings.Contains(err.Error(), "an upgrade is running") {
				t.Errorf("during an upgrade: %v, want ABORTED naming the upgrade", err)
			}
			if took := time.Since(start); took != changeWait {
				t.Errorf("refused after %v, want after %v", took, changeWait)
			}
		}
	})
	if rebooted != 0 || poweredOff != 0 {
		t.Fatalf("refused calls rebooted %d and powered off %d times", rebooted, poweredOff)
	}
	if err := reboot(true); err != nil || rebooted != 1 {
		t.Errorf("a forced reboot: %v, rebooted %d times", err, rebooted)
	}
	if err := shutdown(true); err != nil || poweredOff != 1 {
		t.Errorf("a forced shutdown: %v, powered off %d times", err, poweredOff)
	}
	unlock()
	rebootErr = errors.New("the manager refused the job")
	if err := reboot(false); err != nil || rebooted != 2 {
		t.Errorf("a reboot once the upgrade ended: %v, rebooted %d times", err, rebooted)
	}
	if !s.upgrading.TryLock() || !s.mu.TryLock() {
		t.Fatal("a reboot that failed to start keeps the changes' locks")
	}
	s.mu.Unlock()
	s.upgrading.Unlock()
	rebootErr = nil
	if err := reboot(false); err != nil || rebooted != 3 {
		t.Errorf("a reboot once the upgrade ended: %v, rebooted %d times", err, rebooted)
	}
	if s.mu.TryLock() {
		s.mu.Unlock()
		t.Error("a change may start once the reboot started")
	}
	testwait.Bubble(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		start := time.Now()
		if err := shutdown(false); codeOf(err) != connect.CodeAborted || !strings.Contains(err.Error(), "goes down") {
			t.Errorf("a shutdown once the reboot started: %v, want ABORTED", err)
		}
		if err := s.Drain(ctx); err != nil {
			t.Errorf("drain once the reboot started: %v", err)
		}
		if took := time.Since(start); took != 0 {
			t.Errorf("the shutdown and the drain took %v, want no wait", took)
		}
	})
	if poweredOff != 1 {
		t.Errorf("powered off %d times, want once", poweredOff)
	}
}

// blockedDiagnosticStream is the stream of a client that stops reading: Send blocks until
// unblock is closed. sending is closed once a send blocks.
type blockedDiagnosticStream struct {
	once             sync.Once
	sending, unblock chan struct{}
}

func (b *blockedDiagnosticStream) Send(*nodev1.RunDiagnosticResponse) error {
	b.once.Do(func() { close(b.sending) })
	<-b.unblock
	return nil
}

// diagnoseFunc is a function as a diagnostics.Runner.
type diagnoseFunc func(ctx context.Context, r diagnostics.Run, stdout, stderr io.Writer) (diagnostics.Exit, error)

func (f diagnoseFunc) Run(ctx context.Context, r diagnostics.Run, stdout, stderr io.Writer) (diagnostics.Exit, error) {
	return f(ctx, r, stdout, stderr)
}

// A diagnostic's slot is free once its unit ended, while a client that stops reading still
// blocks the send of its output.
func TestDiagnosticSlotFreeOnceTheRunEnds(t *testing.T) {
	s, _ := newTestServer(t, normal, vda)
	writeContract(t, s, contract.DiagnosticsFile, testDiagnostics)
	stream := &blockedDiagnosticStream{sending: make(chan struct{}), unblock: make(chan struct{})}
	// The unit prints and ends. The sandbox's run returns only once the copy of its output
	// returned, as exec.Cmd waits for it even after it closed the pipes.
	s.Diagnose = diagnoseFunc(func(_ context.Context, _ diagnostics.Run, stdout, _ io.Writer) (diagnostics.Exit, error) {
		stdout.Write([]byte("output"))
		return diagnostics.Exit{}, nil
	})
	ctx := context.WithValue(context.Background(), roleKey{}, pki.RoleReader)
	done := make(chan error, 1)
	go func() {
		done <- s.runDiagnostic(ctx, &nodev1.RunDiagnosticRequest{Name: "route-get", Arguments: map[string]string{"address": "192.0.2.1"}}, stream)
	}()
	<-stream.sending
	testwait.Eventually(t, "the diagnostic's slot is free", func() bool { return s.diagnosticRuns.running() == 0 })
	select {
	case err := <-done:
		t.Fatalf("the call ended while a send blocks: %v", err)
	default:
	}
	close(stream.unblock)
	if err := <-done; err != nil {
		t.Errorf("the call ended with %v once the client read again", err)
	}
}

// deadlineRecorder is a response whose read deadlines are recorded.
type deadlineRecorder struct {
	http.ResponseWriter
	deadlines []time.Time
}

func (d *deadlineRecorder) SetReadDeadline(t time.Time) error {
	d.deadlines = append(d.deadlines, t)
	return nil
}

// requestsOf are the requests msgs, then the error end, or io.EOF without one.
type requestsOf[M any] struct {
	msgs []M
	end  error
}

func (r *requestsOf[M]) Receive() (M, error) {
	var none M
	if len(r.msgs) == 0 {
		return none, cmp.Or(r.end, io.EOF)
	}
	msg := r.msgs[0]
	r.msgs = r.msgs[1:]
	return msg, nil
}

// The read deadline of an idle bound holds while a read waits and is cleared once it returned, so
// the call may take its time between reads.
func TestIdleBoundClearsTheDeadlineBetweenReads(t *testing.T) {
	rec := &deadlineRecorder{}
	ctx := context.WithValue(context.Background(), responseKey{}, http.NewResponseController(rec))
	in := requestsOf[*nodev1.UpgradeRequest]{msgs: []*nodev1.UpgradeRequest{{}, {}}}
	stream := boundIdle(ctx, &in, time.Minute)
	for range 3 {
		before := len(rec.deadlines)
		stream.Receive()
		got := rec.deadlines[before:]
		if len(got) != 2 || got[0].IsZero() || !got[1].IsZero() {
			t.Fatalf("a read set the read deadlines %v, want one ahead and then none", got)
		}
	}
}

// An install or an upgrade whose client stops sending its image fails with the idle bound's
// DEADLINE_EXCEEDED, not as a refusal.
func TestIdleImageStreamsEndWithTheDeadline(t *testing.T) {
	idle := rpc.Errorf(connect.CodeDeadlineExceeded, "the client sent nothing for 2m0s")
	t.Run("install", func(t *testing.T) {
		s, _ := newTestServer(t, maintenance, vda)
		s.Installer = true
		s.FromParts = func(_ context.Context, req install.PartsRequest) error {
			_, err := io.ReadAll(req.Parts)
			return err
		}
		h := header(t, &nodev1.InstallHeader_Disk{Disk: &nodev1.DiskReference{Serial: "chalk-target"}})
		h.Image = &nodev1.ImageHeader{
			ImageId: "chalkos", Platform: "metal", Architecture: "x86-64", RootHash: []byte{1},
			Store: &nodev1.ImagePart{Size: 1, Sha256: []byte{2}}, HashTree: &nodev1.ImagePart{Size: 3, Sha256: []byte{4}},
			Uki: &nodev1.ImagePart{Size: 5, Sha256: []byte{6}}, BootLoader: &nodev1.ImagePart{Size: 7, Sha256: []byte{8}},
		}
		contractOf(h).Schemas = fixtureSchemas(t)
		in := &requestsOf[*nodev1.InstallRequest]{msgs: []*nodev1.InstallRequest{{Message: &nodev1.InstallRequest_Header{Header: h}}}, end: idle}
		if _, err := s.install(context.Background(), in); codeOf(err) != connect.CodeDeadlineExceeded {
			t.Errorf("install = %v (%v), want DEADLINE_EXCEEDED", err, codeOf(err))
		}
	})
	t.Run("upgrade", func(t *testing.T) {
		s, _ := newTestServer(t, normal, vda)
		fakeImageSlots(t, s).install = func(_ context.Context, _ upgrade.Header, _, _ string, _ bool, r io.Reader) (upgrade.Result, imageConfig, error) {
			_, err := io.ReadAll(r)
			return upgrade.Result{}, imageConfig{}, err
		}
		h := &nodev1.UpgradeHeader{Image: &nodev1.ImageHeader{
			ImageId: "chalkos", Platform: "metal", Architecture: "x86-64", RootHash: []byte{1, 2},
			Store: &nodev1.ImagePart{Size: 1, Sha256: []byte{4}}, HashTree: &nodev1.ImagePart{Size: 2, Sha256: []byte{5}}, Uki: &nodev1.ImagePart{Size: 3, Sha256: []byte{6}},
		}}
		in := &requestsOf[*nodev1.UpgradeRequest]{msgs: []*nodev1.UpgradeRequest{{Message: &nodev1.UpgradeRequest_Header{Header: h}}}, end: idle}
		if _, err := s.upgrade(context.Background(), in); codeOf(err) != connect.CodeDeadlineExceeded {
			t.Errorf("upgrade = %v (%v), want DEADLINE_EXCEEDED", err, codeOf(err))
		}
	})
}
