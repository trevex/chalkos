// Package simnode simulates a cluster of chalkd nodes for the orchestration engine and for tests
// and simulators built on it. Each node answers the node API and HookService over the real connect
// client and server, served in this process, so a run works inside a testing/synctest bubble and
// its waits cost no wall time.
//
// A node runs a root hash, keeps an image staged and activated, holds config, trials and a fence as
// chalkd does, and answers each hook from its Script, else OK. A write hook's final result is
// replayed to a call of the same run and step. A reboot takes the node down for a boot time drawn
// from Cluster.Seed, at once by default, then boots what boots next. Each request takes a latency
// drawn the same way. Fields of Node inject faults: a node that is down, calls that do not reach
// it or lose their answers, slow pulls, and boots that are unhealthy, fall back or hang.
//
// Every request a node takes and every change it makes is an Event, stamped with the bubble's
// virtual time; History gives them in order, and OnEvent hears each one as it happens.
//
// Each executor, an engine standing for one chalkctl process, reaches the cluster through its
// own View, whose requests and changes carry its name. View.Crash cuts an executor off at an
// instant, as a process that died: its view then reaches no node.
//
//	c := simnode.New("lab", orchestration, hooks,
//		&simnode.Node{Name: "db-1", Running: root1, Facts: map[string]any{"leader": true}},
//		&simnode.Node{Name: "db-2", Running: root1, Script: map[string][]string{"drain": {"RETRY 5s", "OK"}}})
//	e := &engine.Engine{Nodes: c, Dial: c.Dial, ...}
//	// run e inside synctest.Test, then read c.History()
//
// The package imports no part of the engine, so the engine's own tests use it too.
package simnode

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/types/known/timestamppb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simrand"
)

// Cluster is a simulated cluster of Nodes. It is a flavor.Nodes, which an engine reaches its
// nodes through, and its Dial is an engine's Dial. Make one with New.
type Cluster struct {
	Name string
	// Orchestration and Hooks are what every node's image carries unless the node gives its own:
	// Contract serves them.
	Orchestration, Hooks []byte
	Nodes                map[string]*Node
	// OnCall, when set, hears each hook a node answered, after the answer is made and with the
	// cluster's lock held; the answer reaches the caller after it returns.
	OnCall func(hook, node string)
	// OnEvent, when set, hears each event as History records it, with the cluster's lock held.
	OnEvent func(Event)
	// Answer, when set, answers each hook call a node runs before the node's Script does: the
	// answer, in Script's words, when ok. It runs with the cluster's lock held; a call the node
	// answers again from a write hook's recorded result does not reach it.
	Answer func(Call) (answer string, ok bool)
	// Operator makes the nodes answer the run as to a client of the operator role, which may not
	// read their config, as chalkd does. Partial makes the cluster one known without its
	// documents, as without cluster files.
	Operator, Partial bool
	// Images are the images a node may be sent: a node that stages one serves its bundle as its
	// staged contract and runs its hooks for a staged call.
	Images []Image
	// Seed keys the random draws, which simrand makes per decision point: each request's latency
	// and each reboot's boot time.
	Seed uint64
	// Latency is how long a request takes to reach its node, drawn per request; none when zero.
	Latency simrand.Range
	// Boot is how long a reboot takes until the node is up again, drawn per reboot, a node's own
	// Boot when it has one; a reboot is over at once when it is zero.
	Boot simrand.Range

	mu      sync.Mutex
	history []Event
	// self is the view the cluster's own Call and Dial go through, of no executor.
	self *View
	// table is the cluster's hook table; tables are the hook tables of the images the nodes run
	// or stage, each parsed once, by its hooks.json.
	table  *hook.Table
	tables map[string]*hook.Table
}

// Node is a simulated node. A test sets its fields before the run; once a run goes on, they are
// read and written under the cluster's Lock.
type Node struct {
	Name, Flavor string
	// Platform is the platform its Info reports; metal when empty.
	Platform string
	// Running is the root hash it runs, Staged the one in its inactive slot, Active whether that
	// boots next.
	Running, Staged []byte
	Active          bool
	// Config is its documents as YAML, Version their version; Desired the documents the cluster
	// gives it, its Config when empty. Activation is the activation of its config its status
	// reports.
	Config, Version, Desired string
	Activation               *nodev1.ConfigActivation
	// Facts is what a hook that gives facts answers on it, as the facts hook; HookFacts replace
	// them for the hooks they name, as a cluster health hook's.
	Facts     map[string]any
	HookFacts map[string]map[string]any
	// Previous is the image its status names as the one it ran before; StagedOrchestration and
	// StagedHooks the bundle of its staged image, whose contract it serves only while an image is
	// staged.
	Previous                         []byte
	StagedOrchestration, StagedHooks []byte
	// Orchestration and Hooks replace the cluster's for this node's running image when set; a
	// node of another flavor than the cluster's hooks carries none of them.
	Orchestration, Hooks []byte
	// FlavorFacts are the flavor facts of the image it runs, StagedFlavorFacts those of its staged
	// image, as its contract gives them.
	FlavorFacts, StagedFlavorFacts []byte
	// Script scripts each hook's answers on this node, in order, as "OK", "OK message", "RETRY",
	// "RETRY 2s", "DENIED REASON message", "FAILED message", which fails the call with
	// HOOK_FAILED, or "HANG", which never answers; the last one repeats. A hook without a script
	// answers OK.
	Script map[string][]string
	// Unhealthy makes its boots unhealthy; Down makes it unreachable.
	Unhealthy, Down bool
	// LoseAnswers loses the answers of that many of its next calls after it took them, as a
	// connection that broke before the answer came does; Unreached makes that many of its next
	// calls not reach it, as Down does.
	LoseAnswers, Unreached int
	// Pull is how long an upgrade takes to pull its image, after the event "pull <node>".
	Pull time.Duration
	// DeactivateFails makes DeactivateImage fail.
	DeactivateFails bool
	// Fence is the fence the node holds when New serves it, as a run that took it left it; none
	// when nil.
	Fence *nodev1.Fence
	// Boot replaces the cluster's Boot for this node when set.
	Boot simrand.Range
	// DownFrom makes the node unreachable from the executors it names, as a network cut between
	// them and it, while the others reach it.
	DownFrom map[string]bool
	// Materials are the materials its status reports, as node.materials reads them; a delivery
	// of materials replaces them with what it delivers. None when nil.
	Materials *nodev1.MaterialsStatus
	// FallsBack makes a boot into an activated image come up on the image it ran instead, the
	// staged image staged again; BootHangs makes a boot never come up. Each holds for every
	// reboot while it is set; Unhealthy makes the boots that do come up unhealthy.
	FallsBack, BootHangs bool

	c *Cluster
	// bootID is its boot's ID, reboots how many reboots it took; down is set from a reboot until
	// it is up again, while which it is not reached.
	bootID, reboots int
	down            bool
	// booting is set while a boot is due, from a reboot until its boot time ran out.
	booting bool
	// requests counts its requests by method, which key their latency.
	requests map[string]int
	// deactivated is set while the staged image waits under its staged name after DeactivateImage.
	deactivated bool
	fence       *nodev1.Fence
	trial       *nodev1.ConfigTrial
	// answered counts each hook's answers, which pick the script's next one.
	answered map[string]int
	// results are its write hooks' final results, by run and step.
	results map[[2]string]*hookv1.RunResponse
	mux     http.Handler
}

// executorKey is the context key of the executor whose view sent a request.
type executorKey struct{}

// executorOf is the executor whose view sent the request of ctx, empty for the cluster's own.
func executorOf(ctx context.Context) string {
	e, _ := ctx.Value(executorKey{}).(string)
	return e
}

// New is the cluster name of the nodes, each served in process. orchestration and hooks are the
// orchestration.json and hooks.json of the image the nodes run unless a node gives its own; Table
// makes a hooks.json. A node without a flavor gets the flavor of hooks. New panics when hooks does
// not parse.
func New(name string, orchestration, hooks []byte, nodes ...*Node) *Cluster {
	c := &Cluster{Name: name, Orchestration: orchestration, Hooks: hooks, Nodes: map[string]*Node{}, tables: map[string]*hook.Table{}}
	c.self = &View{c: c}
	if len(hooks) > 0 {
		t, err := c.parse(hooks)
		if err != nil {
			panic(err)
		}
		c.table = t
	}
	for _, n := range nodes {
		if n.Flavor == "" && c.table != nil {
			n.Flavor = c.table.Flavor
		}
		n.c, n.answered, n.results, n.requests = c, map[string]int{}, map[[2]string]*hookv1.RunResponse{}, map[string]int{}
		n.fence = n.Fence
		server := connect.NewServer()
		nodev1connect.RegisterNodeServiceHandler(server, nodeService{n: n})
		hookv1connect.RegisterHookServiceHandler(server, hookService{n})
		// As chalkd, the node answers uncompressed.
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server, connecthttp.WithCompressors())
		n.mux = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			c.mu.Lock()
			if c.Latency != (simrand.Range{}) {
				// The key is the node, the method and its count there, so the latency of a call
				// does not depend on the order of the calls to other nodes or methods.
				n.requests[method]++
				d := c.Latency.Draw(c.Seed, fmt.Sprintf("call/%s/%s#%d", n.Name, method, n.requests[method]))
				c.mu.Unlock()
				time.Sleep(d)
				c.mu.Lock()
			}
			c.record(Event{Kind: KindRequest, Node: n.Name, Executor: executorOf(r.Context()), Procedure: method})
			c.mu.Unlock()
			mux.ServeHTTP(w, r)
		})
		c.Nodes[n.Name] = n
	}
	return c
}

// Cluster is the cluster the nodes are of: its documents are the nodes' Desired, else their
// Config.
func (c *Cluster) Cluster() flavor.Cluster { return cluster{c} }

// Call runs fn on a connection to node, as the cluster's own view does: see View.Call.
func (c *Cluster) Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
	return c.self.Call(ctx, node, fn)
}

// Dial connects to node anew, as the cluster's own view does: see View.Dial.
func (c *Cluster) Dial(ctx context.Context, node string) (*client.Conn, error) {
	return c.self.Dial(ctx, node)
}

// ViaFirst calls fn on the first of names that answers, as flavor.Nodes does.
func (c *Cluster) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return c.self.ViaFirst(ctx, names, next, fn)
}

// View is the cluster as one executor reaches it, as the chalkctl process of one operator does: a
// flavor.Nodes for an engine's Nodes, and a Dial for its Dial. Its requests and the changes and
// hook calls they make are events of its executor. Once Crash cuts the executor off, the view
// reaches no node any more, on connections it made before as well.
type View struct {
	c        *Cluster
	executor string
	// crashed is set by Crash, under the cluster's lock.
	crashed bool
}

// View is the view of the executor named executor. Each call makes a new view, which has not
// crashed.
func (c *Cluster) View(executor string) *View { return &View{c: c, executor: executor} }

// Executor is the name of the view's executor.
func (v *View) Executor() string { return v.executor }

// Cluster is the cluster the nodes are of, as Cluster.Cluster gives it.
func (v *View) Cluster() flavor.Cluster { return cluster{v.c} }

// Crash cuts the view's executor off, as a process that died: from now on every request of the
// view fails unsent, and the history records a crash of the executor. A request a node took
// before still runs there. Crash of a view that crashed does nothing. The caller must not hold the
// cluster's lock; OnEvent, which runs under it, calls CrashLocked.
func (v *View) Crash() {
	v.c.mu.Lock()
	defer v.c.mu.Unlock()
	v.CrashLocked()
}

// CrashLocked is Crash with the cluster's lock held, as in OnEvent: the crash happens at the
// instant of the event it hears, before any other request.
func (v *View) CrashLocked() {
	if !v.crashed {
		v.crashed = true
		v.c.record(Event{Kind: KindCrash, Executor: v.executor})
	}
}

// Crashed reports whether Crash cut the view's executor off.
func (v *View) Crashed() bool {
	v.c.mu.Lock()
	defer v.c.mu.Unlock()
	return v.crashed
}

// refused is why a request of the view does not reach n, nil when it does: the view's executor
// crashed, or n is Down or down for a reboot. The lock is held.
func (v *View) refused(n *Node) error {
	switch {
	case v.crashed:
		return connect.NewError(connect.CodeUnavailable, "reach "+n.Name+": executor "+v.executor+" crashed")
	case n.Down || n.down || n.DownFrom[v.executor]:
		return connect.NewError(connect.CodeUnavailable, "reach "+n.Name+": connection refused")
	}
	return nil
}

// conn is a connection of the view to n, which asks before each request whether it reaches n.
func (v *View) conn(n *Node) *client.Conn {
	h := n.mux
	if v.executor != "" {
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), executorKey{}, v.executor)))
		})
	}
	return client.InProcessReaching(h, func() error {
		v.c.mu.Lock()
		defer v.c.mu.Unlock()
		return v.refused(n)
	})
}

// Call runs fn on a connection to node; fn's error names the node. A request does not reach a
// node that is Down or down for a reboot, nor any node once the view crashed: it fails unsent, as
// a refused connection does. Unreached and LoseAnswers count calls of Call, not requests.
func (v *View) Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error {
	n, ok := v.c.Nodes[node]
	if !ok {
		return flavor.Named(node, fmt.Errorf("no node %s", node))
	}
	v.c.mu.Lock()
	err := v.refused(n)
	if err == nil && n.Unreached > 0 {
		n.Unreached--
		err = connect.NewError(connect.CodeUnavailable, "reach "+node+": connection refused")
	}
	v.c.mu.Unlock()
	if err != nil {
		return flavor.Named(node, client.Unsent(err))
	}
	err = fn(v.conn(n))
	v.c.mu.Lock()
	lost := n.LoseAnswers > 0
	if lost {
		n.LoseAnswers--
	}
	v.c.mu.Unlock()
	if lost {
		err = connect.NewError(connect.CodeUnavailable, "read "+node+": connection reset by peer")
	}
	return flavor.Named(node, err)
}

// Dial connects to node anew, as an engine's Dial does. A node that is Down or down for a reboot,
// or any node once the view crashed, is not reached, by Dial nor later by a request of the
// connection.
func (v *View) Dial(_ context.Context, node string) (*client.Conn, error) {
	n, ok := v.c.Nodes[node]
	if !ok {
		return nil, fmt.Errorf("no node %s", node)
	}
	v.c.mu.Lock()
	err := v.refused(n)
	v.c.mu.Unlock()
	if err != nil {
		return nil, client.Unsent(err)
	}
	return v.conn(n), nil
}

// ViaFirst calls fn on the first of names that answers, as flavor.Nodes does.
func (v *View) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return flavor.ViaFirst(ctx, v.Call, names, next, fn)
}

// History is every event so far, in order.
func (c *Cluster) History() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.history)
}

// Events are what changed the nodes and which hooks ran, in order, as Event.String gives them:
// "reboot cp1", "hook drain on cp1 for w1: OK". Requests and replayed hooks are left out.
func (c *Cluster) Events() []string {
	var out []string
	for _, e := range c.History() {
		if e.Kind != KindRequest && !e.Replayed {
			out = append(out, e.String())
		}
	}
	return out
}

// Calls are the hook calls the nodes got, as "quorum on cp2 for cp1 (attempt 1): OK", or "drain
// on cp1 (replayed): OK".
func (c *Cluster) Calls() []string {
	var out []string
	for _, e := range c.History() {
		switch {
		case e.Kind != KindHook:
		case e.Replayed:
			out = append(out, fmt.Sprintf("%s on %s (replayed): %s", e.Hook, e.Node, e.Result))
		default:
			out = append(out, fmt.Sprintf("%s (attempt %d): %s", e.call(), e.Attempt, e.Result))
		}
	}
	return out
}

// Lock takes the cluster's lock and returns its unlock. A test holds it to change its nodes while
// a run goes on.
func (c *Cluster) Lock() func() {
	c.mu.Lock()
	return c.mu.Unlock
}

// record stamps e with the virtual time and adds it to the history. The lock is held.
func (c *Cluster) record(e Event) {
	e.At = time.Now()
	c.history = append(c.history, e)
	if c.OnEvent != nil {
		c.OnEvent(e)
	}
}

// Call is a hook call a node runs, as Cluster.Answer sees it: the node, the hook, the node the
// call is for, the executor whose view sent it, whether it runs the staged image's hook, the
// caller's attempt and the call's arguments.
type Call struct {
	Node, Hook, Target, Executor string
	Staged                       bool
	Attempt                      uint32
	Args                         map[string]any
}

// Rebooting reports whether the node is down for a reboot: from the reboot until its boot came
// up, or for good when it hangs. The cluster's lock is held.
func (n *Node) Rebooting() bool { return n.down }

// Trial reports whether a config trial is open on the node. The cluster's lock is held.
func (n *Node) Trial() bool { return n.trial != nil }

// answer is Answer's answer to call, if any. The lock is held.
func (c *Cluster) answer(call Call) (string, bool) {
	if c.Answer == nil {
		return "", false
	}
	return c.Answer(call)
}

// Record adds e to the history at the current virtual time, for what a simulator records beside
// the nodes' own events, such as a run's changes or a fault it injects; OnEvent hears it. The
// caller must not hold the cluster's lock: OnEvent, which runs under it, calls RecordLocked.
func (c *Cluster) Record(e Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record(e)
}

// RecordLocked is Record with the cluster's lock held, as in OnEvent.
func (c *Cluster) RecordLocked(e Event) { c.record(e) }

// Booting reports whether a node's boot is still due, which its boot time brings: a boot that
// hangs is not due any more once its boot time ran out.
func (c *Cluster) Booting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range c.Nodes {
		if n.booting {
			return true
		}
	}
	return false
}

// event records a change of kind to node n, which a request of executor made, or with no
// executor the node itself. The lock is held.
func (n *Node) event(executor string, kind Kind, detail string) {
	e := Event{Kind: kind, Node: n.Name, Executor: executor, Detail: detail}
	if executor != "" && kind != KindPull && n.fence != nil {
		// The change is a side effect the node accepted under its fence.
		e.Fence = n.fence.Generation
	}
	n.c.record(e)
}

// parse is the hook table of hooks, parsed once. The lock is held, or the cluster is new.
func (c *Cluster) parse(hooks []byte) (*hook.Table, error) {
	if t, ok := c.tables[string(hooks)]; ok {
		return t, nil
	}
	t, err := hook.ParseTable(hooks)
	if err != nil {
		return nil, err
	}
	c.tables[string(hooks)] = t
	return t, nil
}

type cluster struct{ c *Cluster }

func (c cluster) Name() string        { return c.c.Name }
func (c cluster) Partial() bool       { return c.c.Partial }
func (c cluster) NodeNames() []string { return slices.Sorted(maps.Keys(c.c.Nodes)) }
func (c cluster) Documents(node string) ([]config.Document, error) {
	n, ok := c.c.Nodes[node]
	if !ok {
		return nil, fmt.Errorf("no node %s", node)
	}
	c.c.mu.Lock()
	text := n.Desired
	if text == "" {
		text = n.Config
	}
	c.c.mu.Unlock()
	return config.Parse(strings.NewReader(text))
}

// Image is an image an upgrade stages, which the nodes pull from a registry rather than take as a
// stream: it is an engine.Image. List it in Cluster.Images so a node that stages it serves its
// bundle.
type Image struct {
	// ImageName is its name, Root its root hash.
	ImageName string
	Root      []byte
	// Orchestration and Hooks are its orchestration.json and hooks.json.
	Orchestration, Hooks []byte
	// FlavorFacts are the image's flavor facts.
	FlavorFacts []byte
}

// Name is the image's name.
func (i Image) Name() string { return i.ImageName }

// Header names the image by its root hash.
func (i Image) Header() *nodev1.ImageHeader { return &nodev1.ImageHeader{RootHash: i.Root} }

// Source is the image's reference in the registry the nodes pull from, registry.test.
func (i Image) Source() *nodev1.ImageSource {
	return &nodev1.ImageSource{Source: &nodev1.ImageSource_Oci{Oci: &nodev1.RegistryImage{Reference: i.Origin()}}}
}

// Size is 0: the image is pulled, not streamed.
func (Image) Size() uint64 { return 0 }

// Stream fails: the image is pulled, not streamed.
func (Image) Stream() (io.Reader, func(), error) { return nil, nil, errors.New("pulled") }

// Facts are the image's FlavorFacts.
func (i Image) Facts() []byte { return i.FlavorFacts }

// Origin is where the image comes from, its reference in registry.test.
func (i Image) Origin() string { return "registry.test/" + i.ImageName }

// Bundle is the image's orchestration bundle.
func (i Image) Bundle() (*orchestration.Bundle, error) {
	return orchestration.Load(i.Orchestration, i.Hooks)
}

// nodeService is a node's NodeService; the calls the engine does not make are not simulated.
type nodeService struct {
	nodev1connect.UnimplementedNodeServiceHandler
	n *Node
}

func (s nodeService) lock() (*Node, func()) { return s.n, s.n.c.Lock() }

func (s nodeService) Info(context.Context, *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	return &nodev1.InfoResponse{NodeName: s.n.Name, Flavor: s.n.Flavor, Platform: cmp.Or(s.n.Platform, "metal")}, nil
}

// Status reports the node; a trial past its deadline is rolled back first, as chalkd does at the
// deadline.
func (s nodeService) Status(_ context.Context, req *nodev1.StatusRequest) (*nodev1.StatusResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	n.expire()
	b := &nodev1.BootStatus{Running: &nodev1.BootImage{RootHash: n.Running}, BootId: fmt.Sprint(n.bootID), Blessed: true}
	if n.Previous != nil {
		b.Previous = &nodev1.BootImage{RootHash: n.Previous}
	}
	if req.GetCheckHealth() {
		b.Health = &nodev1.BootHealth{Healthy: !n.Unhealthy, Settled: true}
		if n.Unhealthy {
			b.Health.Error = "it is scripted unhealthy"
		}
	}
	if n.Staged != nil {
		b.Staged, b.StagedState = &nodev1.BootImage{RootHash: n.Staged}, nodev1.SlotState_SLOT_STATE_STAGED
		if n.Active {
			b.StagedState = nodev1.SlotState_SLOT_STATE_ACTIVE
		}
	}
	return &nodev1.StatusResponse{Boot: b, ConfigVersion: n.Version, ConfigActivation: n.Activation, Trial: n.trial, Fence: n.fence, Materials: n.Materials}, nil
}

func (s nodeService) Contract(_ context.Context, req *nodev1.ContractRequest) (*nodev1.ContractResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if req.GetStaged() {
		if n.Staged == nil {
			return nil, connect.NewError(connect.CodeNotFound, "no image is staged in the inactive slot")
		}
		return &nodev1.ContractResponse{Orchestration: n.StagedOrchestration, Hooks: n.StagedHooks, DescriptorDigest: orchestration.Digest(n.StagedOrchestration, n.StagedHooks), FlavorFacts: n.StagedFlavorFacts}, nil
	}
	orch, hooks := n.running()
	return &nodev1.ContractResponse{Orchestration: orch, Hooks: hooks, DescriptorDigest: orchestration.Digest(orch, hooks), FlavorFacts: n.FlavorFacts}, nil
}

// expire rolls back a trial past its deadline, as chalkd does at the deadline. The lock is held.
func (n *Node) expire() {
	if n.trial != nil && !time.Now().Before(n.trial.Deadline.AsTime()) {
		n.Version, n.trial = n.trial.PreviousVersion, nil
		n.event("", KindRollbackConfig, "at the trial's deadline")
	}
}

// running is the orchestration and the hook table of the image the node runs: its own, else the
// cluster's; an image of another flavor carries none of the cluster's. The lock is held.
func (n *Node) running() (orch, hooks []byte) {
	if n.Orchestration != nil || n.Hooks != nil {
		return n.Orchestration, n.Hooks
	}
	if n.c.table != nil && n.Flavor == n.c.table.Flavor {
		return n.c.Orchestration, n.c.Hooks
	}
	return nil, nil
}

func (s nodeService) GetConfig(context.Context, *nodev1.GetConfigRequest) (*nodev1.GetConfigResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if n.c.Operator {
		return nil, connect.NewError(connect.CodePermissionDenied, "GetConfig needs the admin role")
	}
	if n.Config == "" {
		return nil, connect.NewError(connect.CodeNotFound, "no config")
	}
	return &nodev1.GetConfigResponse{Documents: n.Config, Version: n.Version}, nil
}

// fenced checks the call's token as chalkd does: an older one, or an equal one of another
// executor, is refused with STALE_FENCE, a newer one raises the node. The lock is held.
func (n *Node) fenced(ctx context.Context) error {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return connect.NewError(connect.CodeInvalidArgument, "no call info")
	}
	header := info.RequestHeader().Get(client.FenceHeader)
	if header == "" && n.fence != nil {
		// A change without a token while the node holds one, as chalkd refuses it.
		accepted := client.Fence{Cluster: n.fence.Cluster, Generation: n.fence.Generation}.String()
		detail, _ := client.NewReasonDetail(reason.FenceRequired, map[string]string{"accepted": accepted})
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the node accepted fence %s; a change needs a fence of %s or newer", accepted, accepted)).WithDetail(detail)
	}
	f, err := client.ParseFence(header)
	if err != nil {
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	f.Executor = info.RequestHeader().Get(client.ExecutorHeader)
	if n.fence != nil && (f.Generation < n.fence.Generation || f.Generation == n.fence.Generation && f.Executor != n.fence.Executor) {
		accepted := client.Fence{Cluster: n.fence.Cluster, Generation: n.fence.Generation}.String()
		detail, _ := client.NewReasonDetail(reason.StaleFence, map[string]string{"fence": f.String(), "accepted": accepted})
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("fence %s is older than %s", f, accepted)).WithDetail(detail)
	}
	if n.fence == nil || f.Generation > n.fence.Generation {
		n.fence = &nodev1.Fence{Cluster: f.Cluster, Generation: f.Generation, Executor: f.Executor}
	}
	return nil
}

func (s nodeService) Fence(ctx context.Context, _ *nodev1.FenceRequest) (*nodev1.FenceResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	return &nodev1.FenceResponse{Fence: n.fence}, nil
}

func (s nodeService) Upgrade(ctx context.Context, stream nodev1connect.NodeServiceUpgradeServerStream) (*nodev1.UpgradeResponse, error) {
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
	n, unlock := s.lock()
	pull := n.Pull
	if pull > 0 {
		n.event(executorOf(ctx), KindPull, "")
	}
	unlock()
	time.Sleep(pull)
	n, unlock = s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	if bytes.Equal(root, n.Running) {
		return &nodev1.UpgradeResponse{AlreadyInstalled: true}, nil
	}
	n.Staged, n.Active = root, false
	for _, img := range n.c.Images {
		if bytes.Equal(img.Root, root) {
			n.StagedOrchestration, n.StagedHooks, n.StagedFlavorFacts = img.Orchestration, img.Hooks, img.FlavorFacts
		}
	}
	n.event(executorOf(ctx), KindStage, "")
	return &nodev1.UpgradeResponse{Entry: "chalkos_2.efi"}, nil
}

func (s nodeService) ActivateImage(ctx context.Context, req *nodev1.ActivateImageRequest) (*nodev1.ActivateImageResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	switch {
	case bytes.Equal(req.GetRootHash(), n.Running):
		return &nodev1.ActivateImageResponse{AlreadyInstalled: true}, nil
	case !bytes.Equal(req.GetRootHash(), n.Staged):
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the image %x is not staged", req.GetRootHash()))
	}
	n.Active, n.deactivated = true, false
	n.event(executorOf(ctx), KindActivate, "")
	return &nodev1.ActivateImageResponse{Entry: "chalkos_2+3.efi"}, nil
}

// DeactivateImage has the running image boot next again, its staged image staged.
func (s nodeService) DeactivateImage(ctx context.Context, req *nodev1.DeactivateImageRequest) (*nodev1.DeactivateImageResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	switch {
	case n.DeactivateFails:
		return nil, connect.NewError(connect.CodeInternal, "rename the UKI: input/output error")
	case n.Staged == nil || !bytes.Equal(req.GetRootHash(), n.Staged):
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the image %x is not staged", req.GetRootHash()))
	case !n.Active:
		return &nodev1.DeactivateImageResponse{AlreadyInactive: true}, nil
	}
	n.Active, n.deactivated = false, true
	n.event(executorOf(ctx), KindDeactivate, "")
	return &nodev1.DeactivateImageResponse{}, nil
}

func (s nodeService) RollbackImage(ctx context.Context, req *nodev1.RollbackImageRequest) (*nodev1.RollbackImageResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	// As chalkd, a rollback is refused while a deactivated image waits under its staged name.
	if n.deactivated {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the image %x is staged in the inactive slot", n.Staged))
	}
	n.Staged, n.Active = req.RootHash, true
	return &nodev1.RollbackImageResponse{Entry: "chalkos_1+3.efi"}, nil
}

// Reboot takes the node down and boots what boots next after its boot time, at once when that
// is zero: a new boot ID, blessed, and healthy unless Unhealthy. The node is not reached until
// it is up.
func (s nodeService) Reboot(ctx context.Context, _ *nodev1.RebootRequest) (*nodev1.RebootResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	n.reboot(executorOf(ctx), "")
	return &nodev1.RebootResponse{}, nil
}

// Interrupt reboots the node in place as its infrastructure would, without a request or a fence:
// it goes down, recorded as a reboot "interrupted", and boots what boots next after its boot time,
// as after Reboot.
func (c *Cluster) Interrupt(node string) error {
	unlock := c.Lock()
	defer unlock()
	n := c.Nodes[node]
	if n == nil {
		return fmt.Errorf("no node %s", node)
	}
	n.reboot("", "interrupted")
	return nil
}

// reboot takes the node down, recording a reboot of executor with detail, and boots it after its
// boot time, at once when that is zero. The lock is held.
func (n *Node) reboot(executor, detail string) {
	n.reboots++
	n.down = true
	n.event(executor, KindReboot, detail)
	boot := n.c.Boot
	if n.Boot != (simrand.Range{}) {
		boot = n.Boot
	}
	d := boot.Draw(n.c.Seed, fmt.Sprintf("reboot/%s#%d/boot", n.Name, n.reboots))
	if d == 0 {
		n.up()
		return
	}
	n.booting = true
	go func() {
		time.Sleep(d)
		unlock := n.c.Lock()
		defer unlock()
		n.booting = false
		n.up()
	}()
}

// up ends a reboot: the node boots what boots next, its staged image when activated, unless it
// falls back or hangs. The lock is held.
func (n *Node) up() {
	if n.BootHangs {
		n.event("", KindHang, "")
		return
	}
	n.down = false
	n.bootID++
	switch {
	case n.Active && n.FallsBack:
		n.Active = false
		n.event("", KindFallback, "")
		return
	case n.Active:
		// The staged image's bundle runs with it, the cluster's when it has none of its own; as
		// chalkd, the node serves no bundle of the image that ran, which its inactive slot keeps.
		// The image it ran waits in the inactive slot, with its bundle.
		orch, hooks := n.running()
		n.Running, n.Staged, n.Active = n.Staged, n.Running, false
		n.Orchestration, n.Hooks, n.StagedOrchestration, n.StagedHooks = n.StagedOrchestration, n.StagedHooks, orch, hooks
		n.FlavorFacts, n.StagedFlavorFacts = n.StagedFlavorFacts, n.FlavorFacts
	}
	n.event("", KindBoot, "")
}

// ApplyConfig takes the request's config as its version, as a test's front end sends a version
// alone; its documents stay. A trial is recorded, and delivered materials replace those its
// status reports.
func (s nodeService) ApplyConfig(ctx context.Context, req *nodev1.ApplyConfigRequest) (*nodev1.ApplyConfigResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	if req.GetMaterials() != nil {
		index, err := materials.IndexOf(req.GetMaterials())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
		}
		n.Materials = index.Status()
	}
	switch {
	case req.GetTry() != nil:
		n.trial = &nodev1.ConfigTrial{Version: req.Config, PreviousVersion: n.Version, Deadline: timestamppb.New(time.Now().Add(req.GetTry().AsDuration()))}
		n.event(executorOf(ctx), KindApply, "on trial")
	case req.Config == "" && len(req.NodeCertificate) > 0:
		// A node certificate alone, as a renewal delivers it, leaves the config the node runs.
		n.event(executorOf(ctx), KindApply, "node certificate")
		return &nodev1.ApplyConfigResponse{}, nil
	default:
		n.event(executorOf(ctx), KindApply, "")
	}
	n.Version, n.Activation = req.Config, nil
	return &nodev1.ApplyConfigResponse{}, nil
}

func (s nodeService) ConfirmConfig(ctx context.Context, req *nodev1.ConfirmConfigRequest) (*nodev1.ConfirmConfigResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	n.expire()
	if n.trial == nil || req.GetVersion() != n.trial.Version {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("no trial of config %q is open", req.GetVersion()))
	}
	n.trial = nil
	n.event(executorOf(ctx), KindConfirm, "")
	return &nodev1.ConfirmConfigResponse{}, nil
}

func (s nodeService) RollbackConfig(ctx context.Context, req *nodev1.RollbackConfigRequest) (*nodev1.RollbackConfigResponse, error) {
	n, unlock := s.lock()
	defer unlock()
	if err := n.fenced(ctx); err != nil {
		return nil, err
	}
	if n.trial == nil || req.GetVersion() != n.trial.PreviousVersion {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("no trial rolls back to config %q", req.GetVersion()))
	}
	n.Version, n.trial = n.trial.PreviousVersion, nil
	n.event(executorOf(ctx), KindRollbackConfig, "")
	return &nodev1.RollbackConfigResponse{}, nil
}
