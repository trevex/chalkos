package engine

import (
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
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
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
	// until its caller gives up.
	stale, block bool
}

func (f *fakeNode) count(procedure string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[procedure]++
}

// changes refuses a change while stale is set.
func (f *fakeNode) changes(procedure string) error {
	f.count(procedure)
	f.mu.Lock()
	defer f.mu.Unlock()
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
		case "Info", "Status", "GetConfig", "Fence":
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
	b := &nodev1.BootStatus{
		Running: bootImage(f.running), BootId: fmt.Sprint(f.boot), Blessed: true,
		Previous: bootImage(f.previous), Rollback: bootImage(f.rollback),
		Health: &nodev1.BootHealth{Healthy: !f.unhealthy, Settled: true, Error: map[bool]string{true: "kubelet not running"}[f.unhealthy]},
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
	return &nodev1.StatusResponse{Boot: b, ConfigVersion: f.config, Trial: f.trial, Fence: fenced.Fence}, nil
}

func (f *fakeNode) GetConfig(context.Context, *nodev1.GetConfigRequest) (*nodev1.GetConfigResponse, error) {
	f.count("GetConfig")
	return nil, connect.NewError(connect.CodeNotFound, "no config")
}

func (f *fakeNode) Fence(ctx context.Context, req *nodev1.FenceRequest) (*nodev1.FenceResponse, error) {
	if err := f.changes("Fence"); err != nil {
		return nil, err
	}
	return f.fenceNode.Fence(ctx, req)
}

func (f *fakeNode) Upgrade(ctx context.Context, stream nodev1connect.NodeServiceUpgradeServerStream) (*nodev1.UpgradeResponse, error) {
	if err := f.changes("Upgrade"); err != nil {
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
	f.staged, f.active = root, false
	return &nodev1.UpgradeResponse{Entry: ".staged-chalkos_2.efi"}, nil
}

func (f *fakeNode) ActivateImage(context.Context, *nodev1.ActivateImageRequest) (*nodev1.ActivateImageResponse, error) {
	if err := f.changes("ActivateImage"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.active = true
	return &nodev1.ActivateImageResponse{Entry: "chalkos_2+3.efi"}, nil
}

func (f *fakeNode) Reboot(context.Context, *nodev1.RebootRequest) (*nodev1.RebootResponse, error) {
	if err := f.changes("Reboot"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.boot++
	if f.active {
		if f.fallBack {
			f.failed = f.staged
		} else {
			f.running, f.staged = f.staged, f.running
		}
		f.active = false
	}
	return &nodev1.RebootResponse{}, nil
}

func (f *fakeNode) ApplyConfig(_ context.Context, req *nodev1.ApplyConfigRequest) (*nodev1.ApplyConfigResponse, error) {
	if err := f.changes("ApplyConfig"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.GetTry() != nil {
		f.trial = &nodev1.ConfigTrial{Version: req.Config, PreviousVersion: f.config, Deadline: timestamppb.New(time.Now().Add(req.GetTry().AsDuration()))}
	}
	f.config = req.Config
	return &nodev1.ApplyConfigResponse{}, nil
}

func (f *fakeNode) ConfirmConfig(context.Context, *nodev1.ConfirmConfigRequest) (*nodev1.ConfirmConfigResponse, error) {
	if err := f.changes("ConfirmConfig"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trial = nil
	return &nodev1.ConfirmConfigResponse{}, nil
}

func (f *fakeNode) RollbackConfig(context.Context, *nodev1.RollbackConfigRequest) (*nodev1.RollbackConfigResponse, error) {
	if err := f.changes("RollbackConfig"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trial != nil {
		f.config, f.trial = f.trial.PreviousVersion, nil
	}
	return &nodev1.RollbackConfigResponse{}, nil
}

// lab is a cluster of fake nodes served on Unix sockets.
type lab struct {
	t     *testing.T
	nodes map[string]*fakeNode
	paths map[string]string
	// constraints are the test policy's.
	constraints []Constraint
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
func (l *lab) Cluster() flavor.Cluster { return testCluster{names: l.names()} }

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
// are members, held "drained".
type testFlavor struct{ l *lab }

func (testFlavor) Name() string { return "test" }

func (testFlavor) DeclaredRole(_ flavor.Cluster, node string) (flavor.Role, error) {
	return flavor.Role{Coordinator: strings.HasPrefix(node, "cp")}, nil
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
			return err
		}}
	}
	switch ph {
	case BeforeReboot:
		return PhaseSpec{Actions: []Hook{hook("drain")}}
	case AfterReboot:
		h := hook("uncordon")
		h.Completion = true
		return PhaseSpec{Actions: []Hook{h}}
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
func (testImage) Size() uint64                       { return 0 }
func (testImage) Stream() (io.Reader, func(), error) { return nil, nil, errors.New("pulled") }
func (testImage) Facts() *anypb.Any                  { return nil }
func (testImage) Origin() string                     { return "registry.lan/test@sha256:ab" }

// engineOf is an engine of the lab's nodes, with its lines in out.
func (l *lab) engineOf(out *lines) *Engine {
	return &Engine{
		Nodes: l, Flavors: flavor.Set{testFlavor{l}}, Executor: "test", Say: out.say, Warn: out.say,
		Dial:     func(_ context.Context, name string) (*client.Conn, error) { return l.dial(name) },
		FrontEnd: testFrontEnd{},
		Poll:     5 * time.Millisecond, Grace: 200 * time.Millisecond, GateWait: time.Second, TrialEnd: time.Second,
	}
}

// testFrontEnd gives every node config v2.
type testFrontEnd struct{}

func (testFrontEnd) BeforeStage(context.Context, *client.Conn, string) error { return nil }
func (testFrontEnd) Progress(string, uint64) func(uint64)                    { return nil }
func (testFrontEnd) Version(context.Context, *client.Conn, string) (string, error) {
	return "v2", nil
}
func (testFrontEnd) Delivery(_ context.Context, _ *client.Conn, _ string, try time.Duration) (*nodev1.ApplyConfigRequest, DeliveredConfig, error) {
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
