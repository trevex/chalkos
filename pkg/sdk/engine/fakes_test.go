package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/types/known/timestamppb"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// fakeNode answers the node API as chalkd does for the engine, keeping its fence, boot and config
// in memory, and counts each call by its procedure's name.
type fakeNode struct {
	fenceNode
	name, flavor string

	mu sync.Mutex
	// running is the root hash it runs, staged the one in its inactive slot, active whether that
	// boots next, failed the one it fell back from, previous and rollback what its status names.
	running, staged, failed []byte
	previous, rollback      []byte
	active                  bool
	boot                    int
	// unhealthy makes its boots settle unhealthy, blessed by an earlier check all the same;
	// fallBack makes a reboot into the staged image fall back.
	unhealthy, fallBack bool
	config              string
	trial               *nodev1.ConfigTrial
	calls               map[string]int
	// stale refuses the next call that changes the node with STALE_FENCE; block makes Upgrade wait
	// until its caller gives up; noBoot makes Reboot answer without rebooting.
	stale, block, noBoot bool
	// unfenced are the calls that changed the node without a fencing token.
	unfenced []string
	// noBootID makes its status give no boot ID, and lateBootID makes it so from its next reboot
	// on; bootError makes its status's boot section unknown, and loseBoot makes it so once an
	// activation failed; activateFails fails each activation; unconfirmed
	// fails as many confirmations as UNAVAILABLE.
	noBootID, lateBootID, loseBoot, activateFails bool
	bootError                                     string
	unconfirmed                                   int
	// bootsOnFailure makes a failed activation boot the staged image all the same, as a node that
	// restarted before it answered; blockRollback makes RollbackConfig wait until its caller gives
	// up.
	bootsOnFailure, blockRollback bool
	// activation is the live activation its status reports; a delivery completes it.
	activation *nodev1.ConfigActivation
	// onStatus, when set, hears each status call, whether it checks the boot's health, with the
	// node locked; its error fails the call.
	onStatus func(health bool) error
	// onChange, when set, hears each call that changes the node, before the node answers it.
	onChange func(procedure string)
	// cert is the node certificate its status reports; a delivered one replaces it.
	cert *nodev1.CertificateStatus
	// installed makes Upgrade answer that the node runs the image already, which it then does,
	// without taking the config it is sent, as a node that booted it meanwhile.
	installed bool
}

func (f *fakeNode) count(procedure string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[procedure]++
}

// changes refuses a change while stale is set, and notes one that carries no fencing token.
func (f *fakeNode) changes(ctx context.Context, procedure string) error {
	f.count(procedure)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onChange != nil {
		f.onChange(procedure)
	}
	if info, ok := connect.CallInfoForServerContext(ctx); !ok || info.RequestHeader().Get(client.FenceHeader) == "" {
		f.unfenced = append(f.unfenced, procedure)
	}
	if f.stale {
		f.stale = false
		detail, _ := client.NewReasonDetail(reason.StaleFence, map[string]string{"fence": "lab/2", "accepted": "lab/9"})
		return connect.NewError(connect.CodeFailedPrecondition, "fence lab/2 is older than lab/9").WithDetail(detail)
	}
	return nil
}

// called is how often the node got procedure.
func (f *fakeNode) called(procedure string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[procedure]
}

// changed are the procedures that change the node it got, other than Fence.
func (f *fakeNode) changed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []string
	for p := range f.calls {
		switch p {
		case "Info", "Status", "GetConfig", "Contract", "Fence":
		default:
			all = append(all, p)
		}
	}
	return all
}

func (f *fakeNode) Info(context.Context, *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	f.count("Info")
	return &nodev1.InfoResponse{Flavor: f.flavor, NodeName: f.name, Platform: "metal"}, nil
}

func bootImage(root []byte) *nodev1.BootImage {
	if root == nil {
		return nil
	}
	return &nodev1.BootImage{RootHash: root}
}

func (f *fakeNode) Status(ctx context.Context, req *nodev1.StatusRequest) (*nodev1.StatusResponse, error) {
	fenced, err := f.fenceNode.Status(ctx, req)
	if err != nil {
		return nil, err
	}
	f.count("Status")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onStatus != nil {
		if err := f.onStatus(req.GetCheckHealth()); err != nil {
			return nil, err
		}
	}
	b := &nodev1.BootStatus{
		Running: bootImage(f.running), BootId: map[bool]string{false: fmt.Sprint(f.boot)}[f.noBootID], Blessed: true, Error: f.bootError,
		Previous: bootImage(f.previous), Rollback: bootImage(f.rollback),
	}
	// As chalkd, the node checks its boot's health only when asked to.
	if req.GetCheckHealth() {
		b.Health = &nodev1.BootHealth{Healthy: !f.unhealthy, Settled: true, Error: map[bool]string{true: "kubelet not running"}[f.unhealthy]}
	}
	if f.staged != nil {
		b.Staged, b.StagedState = bootImage(f.staged), nodev1.SlotState_SLOT_STATE_STAGED
		if f.active {
			b.StagedState = nodev1.SlotState_SLOT_STATE_ACTIVE
		}
	}
	if f.failed != nil {
		b.Failed = bootImage(f.failed)
	}
	st := &nodev1.StatusResponse{Boot: b, ConfigVersion: f.config, Trial: f.trial, ConfigActivation: f.activation, Fence: fenced.Fence}
	if f.cert != nil {
		st.Certificates = []*nodev1.CertificateStatus{f.cert}
	}
	return st, nil
}

// Contract answers for an image that carries no orchestration.
func (f *fakeNode) Contract(context.Context, *nodev1.ContractRequest) (*nodev1.ContractResponse, error) {
	f.count("Contract")
	return &nodev1.ContractResponse{}, nil
}

func (f *fakeNode) GetConfig(context.Context, *nodev1.GetConfigRequest) (*nodev1.GetConfigResponse, error) {
	f.count("GetConfig")
	return nil, connect.NewError(connect.CodeNotFound, "no config")
}

func (f *fakeNode) Fence(ctx context.Context, req *nodev1.FenceRequest) (*nodev1.FenceResponse, error) {
	if err := f.changes(ctx, "Fence"); err != nil {
		return nil, err
	}
	return f.fenceNode.Fence(ctx, req)
}

func (f *fakeNode) Upgrade(ctx context.Context, stream nodev1connect.NodeServiceUpgradeServerStream) (*nodev1.UpgradeResponse, error) {
	if err := f.changes(ctx, "Upgrade"); err != nil {
		return nil, err
	}
	var root []byte
	for {
		req, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if h := req.GetHeader(); h != nil {
			root = h.GetImage().GetRootHash()
		}
	}
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.installed {
		f.running = root
		return &nodev1.UpgradeResponse{AlreadyInstalled: true}, nil
	}
	f.staged, f.active = root, false
	return &nodev1.UpgradeResponse{Entry: ".staged-chalkos_2.efi"}, nil
}

func (f *fakeNode) ActivateImage(ctx context.Context, req *nodev1.ActivateImageRequest) (*nodev1.ActivateImageResponse, error) {
	if err := f.changes(ctx, "ActivateImage"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if bytes.Equal(req.GetRootHash(), f.running) {
		return &nodev1.ActivateImageResponse{AlreadyInstalled: true}, nil
	}
	if !bytes.Equal(req.GetRootHash(), f.staged) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the image %x is not staged", req.GetRootHash()))
	}
	if f.activateFails {
		if f.loseBoot {
			f.bootError = "the boot loader's entries cannot be read"
		}
		if f.bootsOnFailure {
			f.running, f.staged = f.staged, f.running
			f.boot++
		}
		return nil, connect.NewError(connect.CodeInternal, "renaming the entry failed")
	}
	f.active = true
	return &nodev1.ActivateImageResponse{Entry: "chalkos_2+3.efi"}, nil
}

// DeactivateImage has the running image boot next again.
func (f *fakeNode) DeactivateImage(ctx context.Context, req *nodev1.DeactivateImageRequest) (*nodev1.DeactivateImageResponse, error) {
	if err := f.changes(ctx, "DeactivateImage"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !bytes.Equal(req.GetRootHash(), f.staged) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the image %x is not staged", req.GetRootHash()))
	}
	inactive := !f.active
	f.active = false
	return &nodev1.DeactivateImageResponse{AlreadyInactive: inactive}, nil
}

// RollbackImage makes the image it names, its previous one, boot next.
func (f *fakeNode) RollbackImage(ctx context.Context, req *nodev1.RollbackImageRequest) (*nodev1.RollbackImageResponse, error) {
	if err := f.changes(ctx, "RollbackImage"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.staged, f.active, f.rollback = req.RootHash, true, req.RootHash
	return &nodev1.RollbackImageResponse{Entry: "chalkos_1+3.efi"}, nil
}

func (f *fakeNode) Reboot(ctx context.Context, _ *nodev1.RebootRequest) (*nodev1.RebootResponse, error) {
	if err := f.changes(ctx, "Reboot"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noBoot {
		return &nodev1.RebootResponse{}, nil
	}
	f.rebootLocked()
	return &nodev1.RebootResponse{}, nil
}

// rebootLocked boots the node again, into its staged image when that boots next, with the node
// locked.
func (f *fakeNode) rebootLocked() {
	f.boot++
	f.noBootID = f.noBootID || f.lateBootID
	if f.active {
		if f.fallBack {
			f.failed = f.staged
		} else {
			f.running, f.staged = f.staged, f.running
		}
		f.active = false
	}
}

// interrupt reboots the node as its infrastructure would: a new boot of the image it runs,
// without a Reboot call.
func (f *fakeNode) interrupt() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rebootLocked()
}

func (f *fakeNode) ApplyConfig(ctx context.Context, req *nodev1.ApplyConfigRequest) (*nodev1.ApplyConfigResponse, error) {
	if err := f.changes(ctx, "ApplyConfig"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(req.NodeCertificate) > 0 {
		// As chalkd, a node keeps its own config for a delivery without config, and one that runs
		// none has none to keep.
		if f.config == "" {
			return nil, connect.NewError(connect.CodeFailedPrecondition, "STATE holds no config for the running image, so the node has no identity to keep; deliver config with chalkctl config apply")
		}
		leaf, err := pki.ParseCertificate(req.NodeCertificate)
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
		}
		f.cert = &nodev1.CertificateStatus{Name: client.NameNode, Fingerprint: pki.Fingerprint(leaf.Raw), NotBefore: timestamppb.New(leaf.NotBefore), NotAfter: timestamppb.New(leaf.NotAfter)}
		return &nodev1.ApplyConfigResponse{}, nil
	}
	if req.GetTry() != nil && req.Config == f.config {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the node runs config %s already; a trial needs a config that changes it", f.config))
	}
	f.activation = nil
	if req.GetTry() != nil {
		f.trial = &nodev1.ConfigTrial{Version: req.Config, PreviousVersion: f.config, Deadline: timestamppb.New(time.Now().Add(req.GetTry().AsDuration()))}
	}
	f.config = req.Config
	return &nodev1.ApplyConfigResponse{}, nil
}

func (f *fakeNode) ConfirmConfig(ctx context.Context, req *nodev1.ConfirmConfigRequest) (*nodev1.ConfirmConfigResponse, error) {
	if err := f.changes(ctx, "ConfirmConfig"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trial == nil || req.GetVersion() != f.trial.Version {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("no trial of config %q is open", req.GetVersion()))
	}
	if f.unconfirmed > 0 {
		f.unconfirmed--
		return nil, connect.NewError(connect.CodeUnavailable, "the node is not healthy yet")
	}
	f.trial = nil
	return &nodev1.ConfirmConfigResponse{}, nil
}

func (f *fakeNode) RollbackConfig(ctx context.Context, req *nodev1.RollbackConfigRequest) (*nodev1.RollbackConfigResponse, error) {
	if err := f.changes(ctx, "RollbackConfig"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	if f.blockRollback {
		f.mu.Unlock()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	defer f.mu.Unlock()
	if f.trial == nil || req.GetVersion() != f.trial.PreviousVersion {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("no trial rolls back to config %q", req.GetVersion()))
	}
	f.config, f.trial = f.trial.PreviousVersion, nil
	return &nodev1.RollbackConfigResponse{}, nil
}

// lab is a cluster of fake nodes served on Unix sockets.
type lab struct {
	t     *testing.T
	nodes map[string]*fakeNode
	paths map[string]string
	// partial makes the lab's cluster a partial one, without cluster files.
	partial bool
	// constraints are the test policy's; undelivered fails its delivered gate, and servesWhen
	// selects the nodes it runs for.
	constraints []Constraint
	undelivered bool
	servesWhen  func(flavor.Role) bool
	// onDelivered runs in the delivered gate for the node; hold2 is a second beforeReboot action,
	// after the drain, and unpause adds an ordinary afterReboot action before the uncordon.
	onDelivered func(node string)
	hold2       func(ctx context.Context, node string) error
	unpause     bool
	// noDrain leaves the drain out of the beforeReboot actions; onUnpause runs as the unpause
	// action starts.
	noDrain   bool
	onUnpause func()
	// onUncordon runs after each uncordon action, which fails with its error.
	onUncordon func() error
	// gate is the test policy's beforeReboot gate and ready its ready gate, for every node; none
	// while nil.
	gate, ready func(ctx context.Context, x Exec, node string) error
	// onHoldDelivery runs in the beforeDelivery action for the node; deliveryGate makes that
	// phase a gate alone, and refuseDelivery is the front end's error for every delivery.
	onHoldDelivery func(node string)
	deliveryGate   bool
	refuseDelivery error
	// events are the policy's hooks as they ran, as "drain w1".
	mu     sync.Mutex
	events []string
}

// newLab serves a fake node of the flavor "test" running the root hash 1… for each name; a name
// starting with "cp" is a coordinator, the others members.
func newLab(t *testing.T, names ...string) *lab {
	t.Helper()
	l := &lab{t: t, nodes: map[string]*fakeNode{}, paths: map[string]string{}}
	dir := t.TempDir()
	for _, name := range names {
		f := &fakeNode{name: name, flavor: "test", running: root(1), calls: map[string]int{}, config: "v1"}
		path := filepath.Join(dir, name+".sock")
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		server := connect.NewServer()
		nodev1connect.RegisterNodeServiceHandler(server, f)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		srv := &http.Server{Handler: mux}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
		l.nodes[name], l.paths[name] = f, path
	}
	// Every call that changes a node carries the run's fencing token.
	t.Cleanup(func() {
		for name, f := range l.nodes {
			f.mu.Lock()
			if len(f.unfenced) > 0 {
				t.Errorf("%s was changed without a fencing token by %q", name, f.unfenced)
			}
			f.mu.Unlock()
		}
	})
	return l
}

func root(b byte) []byte { return slices.Repeat([]byte{b}, 32) }

func (l *lab) names() []string { return slices.Sorted(maps.Keys(l.nodes)) }

func (l *lab) record(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, fmt.Sprintf(format, args...))
}

func (l *lab) taken() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

// lab is a flavor.Nodes.
func (l *lab) Cluster() flavor.Cluster { return testCluster{names: l.names(), partial: l.partial} }

func (l *lab) Call(ctx context.Context, name string, fn func(conn *client.Conn) error) error {
	conn, err := l.dial(name)
	if err != nil {
		return flavor.Named(name, err)
	}
	defer conn.Close()
	return flavor.Named(name, fn(conn))
}

func (l *lab) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return flavor.ViaFirst(ctx, l.Call, names, next, fn)
}

func (l *lab) dial(name string) (*client.Conn, error) {
	path, ok := l.paths[name]
	if !ok {
		return nil, fmt.Errorf("no node %s", name)
	}
	return client.DialSocket(path), nil
}

// testFlavor is the flavor "test": its nodes whose names start with "cp" coordinate, the others
// are members, held "drained". A partial cluster declares no roles, as it has no documents.
type testFlavor struct{ l *lab }

func (testFlavor) Name() string { return "test" }

func (testFlavor) DeclaredRole(c flavor.Cluster, node string) (flavor.Role, error) {
	return flavor.Role{Coordinator: !c.Partial() && strings.HasPrefix(node, "cp")}, nil
}

func (testFlavor) ObservedRole(ctx context.Context, conn *client.Conn) (flavor.Role, error) {
	info, err := conn.Info(ctx, &nodev1.InfoRequest{})
	if err != nil {
		return flavor.Role{}, err
	}
	if strings.HasPrefix(info.NodeName, "cp") {
		return flavor.Role{Coordinator: true}, nil
	}
	return flavor.Role{Member: true, Held: "drained"}, nil
}

func (f testFlavor) Policy(PolicyParams) Policy { return testPolicy(f) }

// testPolicy drains members through a coordinator before their reboot and uncordons them after.
type testPolicy struct{ l *lab }

func (testPolicy) Flavor() string { return "test" }

func member(r flavor.Role) bool { return r.Member }

func (p testPolicy) Phase(ph Phase) PhaseSpec {
	hook := func(name string) Hook {
		return Hook{Name: name, When: member, Run: func(ctx context.Context, x Exec, node string) error {
			via, err := x.Via(ctx, node, func(error) bool { return true }, func(*client.Conn) error { return nil })
			p.l.record("%s %s via %s", name, node, via)
			if err == nil && name == "uncordon" && p.l.onUncordon != nil {
				err = p.l.onUncordon()
			}
			return err
		}}
	}
	gates := func(run func(ctx context.Context, x Exec, node string) error) []Hook {
		if run == nil {
			return nil
		}
		return []Hook{{Name: "gate", Run: run}}
	}
	switch ph {
	case BeforeReboot:
		var actions []Hook
		if !p.l.noDrain {
			actions = append(actions, hook("drain"))
		}
		if p.l.hold2 != nil {
			actions = append(actions, Hook{Name: "hold2", Run: func(ctx context.Context, _ Exec, node string) error {
				p.l.record("hold2 %s", node)
				return p.l.hold2(ctx, node)
			}})
		}
		return PhaseSpec{Gates: gates(p.l.gate), Actions: actions}
	case Ready:
		return PhaseSpec{Gates: gates(p.l.ready)}
	case AfterReboot:
		h := hook("uncordon")
		h.Completion = true
		if p.l.unpause {
			u := hook("unpause")
			if stop := p.l.onUnpause; stop != nil {
				run := u.Run
				u.Run = func(ctx context.Context, x Exec, node string) error {
					stop()
					return run(ctx, x, node)
				}
			}
			return PhaseSpec{Actions: []Hook{u, h}}
		}
		return PhaseSpec{Actions: []Hook{h}}
	case BeforeDelivery:
		h := Hook{Name: "hold-delivery", Run: func(_ context.Context, _ Exec, node string) error {
			p.l.record("hold-delivery %s", node)
			if p.l.onHoldDelivery != nil {
				p.l.onHoldDelivery(node)
			}
			return nil
		}}
		if p.l.deliveryGate {
			return PhaseSpec{Gates: []Hook{h}}
		}
		return PhaseSpec{Actions: []Hook{h}}
	case Delivered:
		return PhaseSpec{Gates: []Hook{{Name: "serves", When: p.l.servesWhen, Run: func(_ context.Context, _ Exec, node string) error {
			p.l.record("delivered %s", node)
			if p.l.onDelivered != nil {
				p.l.onDelivered(node)
			}
			if p.l.undelivered {
				return errors.New("it does not serve with the config")
			}
			return nil
		}}}}
	}
	return PhaseSpec{}
}

func (p testPolicy) Constraints() []Constraint { return p.l.constraints }

func (testPolicy) NoCoordinator(node string) error {
	return fmt.Errorf("%s is drained through a coordinator, but the cluster has none", node)
}

// testImage is an image the nodes pull, so nothing is streamed.
type testImage struct {
	name string
	root []byte
}

func (i testImage) Name() string                { return i.name }
func (i testImage) Header() *nodev1.ImageHeader { return &nodev1.ImageHeader{RootHash: i.root} }
func (i testImage) Source() *nodev1.ImageSource {
	return &nodev1.ImageSource{Source: &nodev1.ImageSource_Oci{Oci: &nodev1.RegistryImage{Reference: "registry.lan/test@sha256:ab"}}}
}
func (testImage) Size() uint64                           { return 0 }
func (testImage) Stream() (io.Reader, func(), error)     { return nil, nil, errors.New("pulled") }
func (testImage) Facts() []byte                          { return nil }
func (testImage) Origin() string                         { return "registry.lan/test@sha256:ab" }
func (testImage) Bundle() (*orchestration.Bundle, error) { return nil, nil }

// engineOf is an engine of the lab's nodes, with its lines in out.
func (l *lab) engineOf(out *lines) *Engine {
	return &Engine{
		Nodes: l, Flavors: flavor.Set{testFlavor{l}}, Executor: "test", Say: out.say, Warn: out.say,
		Dial:     func(_ context.Context, name string) (*client.Conn, error) { return l.dial(name) },
		FrontEnd: testFrontEnd{refuse: l.refuseDelivery},
		Poll:     5 * time.Millisecond, Grace: 200 * time.Millisecond, GateWait: time.Second, TrialEnd: time.Second,
	}
}

// testFrontEnd gives every node config v2, unless it refuses the delivery.
type testFrontEnd struct{ refuse error }

func (testFrontEnd) BeforeStage(context.Context, *client.Conn, string) error { return nil }
func (testFrontEnd) Progress(string, uint64) func(uint64)                    { return nil }
func (testFrontEnd) Version(context.Context, *client.Conn, string) (string, error) {
	return "v2", nil
}
func (f testFrontEnd) Delivery(_ context.Context, _ *client.Conn, _ string, try time.Duration) (*nodev1.ApplyConfigRequest, DeliveredConfig, error) {
	if f.refuse != nil {
		return nil, DeliveredConfig{}, f.refuse
	}
	return &nodev1.ApplyConfigRequest{Config: "v2"}, DeliveredConfig{Version: "v2", Running: "v1"}, nil
}
func (testFrontEnd) Applied(string, *nodev1.ApplyConfigResponse)         {}
func (testFrontEnd) Finish(_ context.Context, _ string, err error) error { return err }

// lines collects what an engine says.
type lines struct {
	mu  sync.Mutex
	all []string
}

func (o *lines) say(format string, args ...any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.all = append(o.all, fmt.Sprintf(format, args...))
}

func (o *lines) has(line string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Contains(o.all, line)
}

func (o *lines) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.all, "\n")
}
