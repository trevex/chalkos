package chalkd

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/fencefile"
	"github.com/chalkos-dev/chalkos/pkg/install"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
	"github.com/chalkos-dev/chalkos/pkg/upgrade"
)

// fencedNode serves a normal-mode test server and returns it with an admin's connection.
func fencedNode(t *testing.T) (*Server, *client.Conn) {
	t.Helper()
	s, _ := newTestServer(t, normal, vda)
	c := newCreds(t)
	return s, dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleAdmin])
}

// fencedCtx is a context whose calls carry the token, sent by the test executor.
func fencedCtx(token string) context.Context {
	f, err := client.ParseFence(token)
	if err != nil {
		panic(err)
	}
	f.Executor = "chalkctl/test@host"
	return client.WithFence(context.Background(), f)
}

// readStoredFence reads the node's fence file; nil without one.
func readStoredFence(t *testing.T, s *Server) *fencefile.Record {
	t.Helper()
	f, err := fencefile.Read(s.Paths.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// fence calls Fence with ctx and returns its error.
func fence(ctx context.Context, conn *client.Conn) error {
	_, err := conn.Fence(ctx, &nodev1.FenceRequest{})
	return err
}

// The first token is stored, an equal one passes, an older one is refused with the reason and its
// metadata, and a call without a token is refused once the node holds one.
func TestFenceAdmitsNewerTokens(t *testing.T) {
	s, conn := fencedNode(t)
	if err := fence(context.Background(), conn); err != nil {
		t.Fatalf("a call without a token before the first: %v", err)
	}
	if f := readStoredFence(t, s); f != nil {
		t.Fatalf("a call without a token stored %+v", f)
	}
	if err := fence(fencedCtx("lab/43"), conn); err != nil {
		t.Fatal(err)
	}
	f := readStoredFence(t, s)
	if f == nil || f.Cluster != "lab" || f.Generation != 43 || f.Executor != "chalkctl/test@host" || f.Accepted.IsZero() {
		t.Fatalf("stored %+v", f)
	}
	if err := fence(fencedCtx("lab/43"), conn); err != nil {
		t.Errorf("the same token again: %v", err)
	}
	err := fence(fencedCtx("lab/42"), conn)
	r, md := client.ReasonOf(err)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || r != reason.StaleFence || md["fence"] != "lab/42" || md["accepted"] != "lab/43" || md["acceptedAt"] == "" {
		t.Errorf("an older token: %v, %v %v", err, r, md)
	}
	if msg := err.Error(); !strings.Contains(msg, "fence lab/42 is older than lab/43, which ") || !strings.Contains(msg, " accepted at ") {
		t.Errorf("an older token's message: %v", err)
	}
	err = fence(context.Background(), conn)
	if r, md := client.ReasonOf(err); r != reason.FenceRequired || md["accepted"] != "lab/43" {
		t.Errorf("no token after the first: %v, %v %v", err, r, md)
	}
	if f := readStoredFence(t, s); f.Generation != 43 {
		t.Errorf("a refused call changed the fence to %+v", f)
	}
}

// Reads are never fenced, and the console's socket is not either.
func TestFenceLeavesReadsAndTheConsoleAlone(t *testing.T) {
	s, conn := fencedNode(t)
	if err := fence(fencedCtx("lab/43"), conn); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Info(context.Background(), &nodev1.InfoRequest{}); err != nil {
		t.Errorf("Info without a token: %v", err)
	}
	if _, err := conn.Status(fencedCtx("lab/1"), &nodev1.StatusRequest{}); err != nil {
		t.Errorf("Status with an older token: %v", err)
	}
	s.ConsoleActions = true
	// An empty rollback is refused after the authorizer, for its request.
	_, err := serveConsole(t, s).RollbackConfig(context.Background(), &nodev1.RollbackConfigRequest{})
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("the console's rollback without a token: %v", err)
	}
}

// Fence raises the node's fence and returns it; Status reports it.
func TestFenceRPCAndStatus(t *testing.T) {
	_, conn := fencedNode(t)
	resp, err := conn.Fence(context.Background(), &nodev1.FenceRequest{})
	if err != nil || resp.Fence != nil {
		t.Fatalf("Fence without a token on a node without one: %v, %v", resp, err)
	}
	if resp, err = conn.Fence(fencedCtx("lab/7"), &nodev1.FenceRequest{}); err != nil || resp.Fence.GetGeneration() != 7 || resp.Fence.GetCluster() != "lab" {
		t.Fatalf("Fence lab/7: %v, %v", resp, err)
	}
	st, err := conn.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil || st.Fence.GetGeneration() != 7 || st.Fence.GetExecutor() != "chalkctl/test@host" || !st.Fence.GetAccepted().IsValid() {
		t.Errorf("Status's fence %v, %v", st.GetFence(), err)
	}
	if err := fence(fencedCtx("lab/6"), conn); !client.IsReason(err, reason.StaleFence) {
		t.Errorf("Fence lab/6: %v", err)
	}
}

// Of calls with two tokens at once, the higher token is the one stored, its calls pass, and a
// call with the lower one is refused unless it ran first.
func TestFenceConcurrentTokens(t *testing.T) {
	s, conn := fencedNode(t)
	tokens := []string{"lab/5", "lab/9", "lab/5", "lab/9", "lab/5", "lab/9"}
	errs := make([]error, len(tokens))
	var wg sync.WaitGroup
	for i, token := range tokens {
		wg.Go(func() { errs[i] = fence(fencedCtx(token), conn) })
	}
	wg.Wait()
	if f := readStoredFence(t, s); f == nil || f.Generation != 9 {
		t.Errorf("stored %+v, want lab/9", f)
	}
	for i, token := range tokens {
		switch err := errs[i]; {
		case token == "lab/9" && err != nil:
			t.Errorf("a call with %s: %v", token, err)
		case token == "lab/5" && err != nil && !client.IsReason(err, reason.StaleFence):
			t.Errorf("a call with %s: %v, want it passed or refused as stale", token, err)
		}
	}
}

// A call admitted with a token that waits for another change while a newer token is admitted is
// refused once it holds the lock, before it changes anything, as its admission would be then.
func TestFenceCheckedAgainOnceTheCallHoldsTheLock(t *testing.T) {
	s, conn := fencedNode(t)
	s.mu.Lock()
	confirmed := make(chan error, 1)
	go func() {
		_, err := conn.ConfirmConfig(fencedCtx("lab/5"), &nodev1.ConfirmConfigRequest{Version: "v2"})
		confirmed <- err
	}()
	testwait.Eventually(t, "the confirmation is admitted", func() bool { return readStoredFence(t, s) != nil })
	if err := fence(fencedCtx("lab/6"), conn); err != nil {
		t.Fatal(err)
	}
	s.mu.Unlock()
	err := <-confirmed
	if r, md := client.ReasonOf(err); r != reason.StaleFence || md["fence"] != "lab/5" || md["accepted"] != "lab/6" {
		t.Errorf("the waiting call: %v, %v %v", err, r, md)
	}
}

// The check of a call admitted without a token refuses it once the node accepted one, and passes
// once the console cleared it; the check of one admitted with a token passes while the node holds
// that token or none.
func TestFenceStill(t *testing.T) {
	s, _ := fencedNode(t)
	none, err := s.admitFence("", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.admitFence("lab/5", "x"); err != nil {
		t.Fatal(err)
	}
	if r, md := client.ReasonOf(rpc.Codes(nil).Error(s.fenceStill(none))); r != reason.FenceRequired || md["accepted"] != "lab/5" {
		t.Errorf("admitted without a token, then lab/5: %v %v", r, md)
	}
	five, _ := client.ParseFence("lab/5")
	five.Executor = "x"
	if err := s.fenceStill(five); err != nil {
		t.Errorf("admitted with lab/5, which the node holds: %v", err)
	}
	if err := s.clearFence(); err != nil {
		t.Fatal(err)
	}
	if err := s.fenceStill(none); err != nil {
		t.Errorf("admitted without a token, the fence cleared: %v", err)
	}
}

// A reboot admitted with a token that waits for a change to end is refused, and the node stays up,
// once a newer token arrived meanwhile.
func TestFenceCheckedAgainBeforeAReboot(t *testing.T) {
	s, conn := fencedNode(t)
	s.RebootNode = func() error { t.Error("the node rebooted"); return nil }
	s.mu.Lock()
	rebooted := make(chan error, 1)
	go func() {
		_, err := conn.Reboot(fencedCtx("lab/5"), &nodev1.RebootRequest{})
		rebooted <- err
	}()
	testwait.Eventually(t, "the reboot is admitted", func() bool { return readStoredFence(t, s) != nil })
	if err := fence(fencedCtx("lab/6"), conn); err != nil {
		t.Fatal(err)
	}
	s.mu.Unlock()
	if err := <-rebooted; !client.IsReason(err, reason.StaleFence) {
		t.Errorf("the waiting reboot: %v", err)
	}
	if !s.upgrading.TryLock() || !s.mu.TryLock() {
		t.Fatal("the refused reboot kept the changes' locks")
	}
}

// An upgrade's Install activates the image it wrote through the upgrade.Node of bootDisk.installNode,
// whose CheckStaged refuses the activation once a newer token arrived during the upload. The fake
// install stands in for writing the image and then asks the node's own check, as Activate does.
func TestFenceCheckedAgainBeforeAnUpgradeActivates(t *testing.T) {
	s, conn := fencedNode(t)
	fakeImageSlots(t, s).install = func(ctx context.Context, _ upgrade.Header, _, _ string, _ bool, r io.Reader) (upgrade.Result, imageConfig, error) {
		io.Copy(io.Discard, r)
		n, err := bootDisk{s}.installNode(ctx)
		if err == nil && n.CheckStaged == nil {
			err = errors.New("the install's node activates without checking the call's token")
		}
		if err != nil {
			t.Error(err)
			return upgrade.Result{}, imageConfig{}, err
		}
		if err := n.CheckStaged([]byte{1, 2}); err != nil {
			t.Errorf("before the newer token: %v", err)
		}
		if _, err := s.admitFence("lab/6", "chalkctl/bob@x2"); err != nil {
			t.Error(err)
			return upgrade.Result{}, imageConfig{}, err
		}
		err = n.CheckStaged([]byte{1, 2})
		if !client.IsReason(err, reason.StaleFence) {
			t.Errorf("after the newer token: %v", err)
		}
		return upgrade.Result{}, imageConfig{}, &upgrade.StagedError{Result: upgrade.Result{Entry: ".staged-chalkos_2.efi"}, Err: err}
	}
	stream, err := conn.Upgrade(fencedCtx("lab/5"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = sendAll(t, stream, &nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Header{Header: &nodev1.UpgradeHeader{Image: &nodev1.ImageHeader{ImageId: "chalkos", RootHash: []byte{1, 2}}}}})
	if !client.IsReason(err, reason.StaleFence) {
		t.Errorf("the upgrade: %v", err)
	}
}

// A fence file that cannot be read refuses every fenced call and names the file and the way out:
// the console's action where the image allows it, a reinstall where it does not.
func TestFenceRefusesWhileTheFileIsUnreadable(t *testing.T) {
	for _, tc := range []struct {
		actions   bool
		way, none string
	}{
		{true, `the console's "Clear the fence" action removes`, "reinstall"},
		{false, "until it is reinstalled from the installer", "Clear the fence"},
	} {
		s, conn := fencedNode(t)
		s.ConsoleActions = tc.actions
		write(t, s.fenceFile(), "{\"cluster\":")
		err := fence(fencedCtx("lab/1"), conn)
		if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), s.fenceFile()) ||
			!strings.Contains(err.Error(), tc.way) || strings.Contains(err.Error(), tc.none) {
			t.Errorf("a fenced call with the console's actions %v: %v", tc.actions, err)
		}
	}
}

// The console clears the fence, also one the node cannot read, and calls without a token pass
// again; a call over the network may not clear it.
func TestConsoleClearsTheFence(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		s, conn := fencedNode(t)
		s.ConsoleActions = true
		if err := fence(fencedCtx("lab/43"), conn); err != nil {
			t.Fatal(err)
		}
		_, err := conn.Fence(fencedCtx("lab/43"), &nodev1.FenceRequest{Clear: true})
		if connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("a clear over the network: %v", err)
		}
		if corrupt {
			write(t, s.fenceFile(), "not json")
		}
		resp, err := serveConsole(t, s).Fence(context.Background(), &nodev1.FenceRequest{Clear: true})
		if err != nil || resp.Fence != nil {
			t.Fatalf("the console's clear (corrupt %v): %v, %v", corrupt, resp, err)
		}
		if _, err := os.Stat(s.fenceFile()); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the fence file after a clear: %v", err)
		}
		if err := fence(context.Background(), conn); err != nil {
			t.Errorf("a call without a token after a clear: %v", err)
		}
		if err := fence(fencedCtx("lab/2"), conn); err != nil {
			t.Errorf("an older token after a clear: %v", err)
		}
	}
}

// The console may not clear the fence while the image turns its actions off.
func TestConsoleClearsTheFenceOnlyWithActions(t *testing.T) {
	s, _ := fencedNode(t)
	_, err := serveConsole(t, s).Fence(context.Background(), &nodev1.FenceRequest{Clear: true})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("a clear with the console's actions off: %v", err)
	}
}

// A token that cannot be stored refuses the call and names the file.
func TestFenceRefusesWhenItCannotPersist(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	s, conn := fencedNode(t)
	if err := fence(fencedCtx("lab/1"), conn); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(s.fenceFile())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := fence(fencedCtx("lab/2"), conn); err == nil || !strings.Contains(err.Error(), "chalkd/fence.json") {
		t.Errorf("a token that cannot be stored: %v", err)
	}
}

// A malformed token is the client's error.
func TestFenceRefusesAMalformedToken(t *testing.T) {
	_, conn := fencedNode(t)
	ctx := client.WithFence(context.Background(), client.Fence{Cluster: "", Generation: 3})
	if err := fence(ctx, conn); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a token without a cluster: %v", err)
	}
}

// An install takes the token of the installing call into the request, which writes it to the new
// STATE; an install without one writes none.
func TestInstallSeedsTheFence(t *testing.T) {
	for _, tc := range []struct {
		ctx  context.Context
		want uint64
	}{{fencedCtx("lab/12"), 12}, {context.Background(), 0}} {
		s, _ := newTestServer(t, maintenance, vda)
		var got install.Request
		s.InPlace = func(_ context.Context, req install.Request, _ []byte) error { got = req; return nil }
		c := newCreds(t)
		conn := dial(t, serve(t, s, c, nil), nil)
		stream, err := conn.Install(tc.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sendAll(t, stream, &nodev1.InstallRequest{Message: &nodev1.InstallRequest_Header{Header: header(t, &nodev1.InstallHeader_InPlace{InPlace: &nodev1.InPlace{}})}}); err != nil {
			t.Fatal(err)
		}
		if tc.want == 0 {
			if got.Fence != nil {
				t.Errorf("an install without a token seeds %+v", got.Fence)
			}
			continue
		}
		if f := got.Fence; f == nil || f.Generation != tc.want || f.Cluster != "lab" || f.Executor != "chalkctl/test@host" || f.Accepted.IsZero() {
			t.Errorf("seeded %+v", f)
		}
	}
}

// An install refuses a malformed token before it takes the install's lock or checks the config.
func TestInstallRefusesAMalformedTokenFirst(t *testing.T) {
	s, _ := newTestServer(t, maintenance, vda)
	s.InPlace = func(context.Context, install.Request, []byte) error { t.Error("installed"); return nil }
	conn := dial(t, serve(t, s, newCreds(t), nil), nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	stream, err := conn.Install(client.WithFence(context.Background(), client.Fence{Cluster: "", Generation: 3}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = sendAll(t, stream, &nodev1.InstallRequest{Message: &nodev1.InstallRequest_Header{Header: header(t, &nodev1.InstallHeader_InPlace{InPlace: &nodev1.InPlace{}})}})
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), client.FenceHeader) {
		t.Errorf("an install with a malformed token: %v", err)
	}
}

// ctxAs is a context whose calls carry the token, sent by executor; none without one.
func ctxAs(token, executor string) context.Context {
	f, err := client.ParseFence(token)
	if err != nil {
		panic(err)
	}
	f.Executor = executor
	return client.WithFence(context.Background(), f)
}

// A token equal to the node's passes from the executor that sent it first and is refused as stale
// from another executor, or from a call that names none, so two executors that took the same
// generation do not both run.
func TestFenceRefusesAnEqualTokenOfAnotherExecutor(t *testing.T) {
	s, conn := fencedNode(t)
	if err := fence(ctxAs("lab/41", "chalkctl/alice@x1#3f9a"), conn); err != nil {
		t.Fatal(err)
	}
	if err := fence(ctxAs("lab/41", "chalkctl/alice@x1#3f9a"), conn); err != nil {
		t.Errorf("the same executor again: %v", err)
	}
	err := fence(ctxAs("lab/41", "chalkctl/bob@y2#77c1"), conn)
	r, md := client.ReasonOf(err)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || r != reason.StaleFence || md["fence"] != "lab/41" || md["accepted"] != "lab/41" || md["acceptedAt"] == "" {
		t.Errorf("another executor's equal token: %v, %v %v", err, r, md)
	}
	if err == nil || !strings.Contains(err.Error(), "fence lab/41 is held by chalkctl/alice@x1#3f9a, which ") || !strings.Contains(err.Error(), "; take a newer one") {
		t.Errorf("the message: %v", err)
	}
	if err := fence(ctxAs("lab/41", ""), conn); !client.IsReason(err, reason.StaleFence) {
		t.Errorf("an equal token without an executor: %v", err)
	}
	if f := readStoredFence(t, s); f.Executor != "chalkctl/alice@x1#3f9a" {
		t.Errorf("the refusals changed the fence to %+v", f)
	}
}

// The check of a call admitted with a token refuses it once another executor holds the same
// generation, as after the console cleared the fence and that executor raised it again.
func TestFenceStillRefusesAnEqualTokenOfAnotherExecutor(t *testing.T) {
	s, _ := fencedNode(t)
	alice, err := s.admitFence("lab/41", "chalkctl/alice@x1#3f9a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.fenceStill(alice); err != nil {
		t.Fatalf("while alice holds it: %v", err)
	}
	if err := s.clearFence(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.admitFence("lab/41", "chalkctl/bob@y2#77c1"); err != nil {
		t.Fatal(err)
	}
	if r, _ := client.ReasonOf(rpc.Codes(nil).Error(s.fenceStill(alice))); r != reason.StaleFence {
		t.Errorf("alice's call once bob holds lab/41: %v", r)
	}
}

// A dry run of ApplyConfig changes nothing, so it is not fenced: it passes without a token and with
// an older one, and a newer one leaves the node's fence as it was. A delivery still needs one.
func TestFenceSkipsADryRun(t *testing.T) {
	s, _ := configServer(t)
	c := newCreds(t)
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleAdmin])
	if err := fence(fencedCtx("lab/43"), conn); err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(baseConfig, "name: first", "name: second", 1)
	for name, ctx := range map[string]context.Context{
		"no token":            context.Background(),
		"an older token":      fencedCtx("lab/1"),
		"a newer token":       fencedCtx("lab/99"),
		"another's equal one": ctxAs("lab/43", "chalkctl/bob@y2#77c1"),
	} {
		if _, err := conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Config: next, DryRun: true}); err != nil {
			t.Errorf("a dry run with %s: %v", name, err)
		}
	}
	if f := readStoredFence(t, s); f.Generation != 43 || f.Executor != "chalkctl/test@host" {
		t.Errorf("the dry runs changed the fence to %+v", f)
	}
	if _, err := conn.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: next}); !client.IsReason(err, reason.FenceRequired) {
		t.Errorf("a delivery without a token: %v", err)
	}
}
