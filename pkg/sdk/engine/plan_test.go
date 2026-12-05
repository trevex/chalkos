package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/anypb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// upgradeRequest upgrades the names to the image with the root hash 2…, until.
func (l *lab) upgradeRequest(until Until, names ...string) Request {
	images := map[string]Image{}
	for _, name := range names {
		images[name] = testImage{name: "next", root: root(2)}
	}
	return Request{Kind: KindUpgrade, Nodes: names, All: l.names(), Images: images, Until: until, MaxUnavailable: 2, Timeout: 5 * time.Second, Command: "chalkctl upgrade"}
}

func equalWaves(a, b [][]string) bool { return slices.EqualFunc(a, b, slices.Equal) }

// An upgrade's plan takes each coordinator alone, then the members in batches of MaxUnavailable,
// records each node's role and the images by name, and changes nothing.
func TestPlanUpgrade(t *testing.T) {
	l := newLab(t, "cp1", "cp2", "w1", "w2", "w3")
	var out lines
	e := l.engineOf(&out)
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, l.names()...))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rec.Plan[0].Waves, [][]string{{"cp1"}, {"cp2"}, {"w1", "w2"}, {"w3"}}; !equalWaves(got, want) {
		t.Errorf("waves %q, want %q", got, want)
	}
	if got := e.Order(); !slices.Equal(got, []string{"cp1", "cp2", "w1", "w2", "w3"}) {
		t.Errorf("order %q", got)
	}
	if got := e.Coordinators(); !slices.Equal(got, []string{"cp1", "cp2"}) {
		t.Errorf("coordinators %q", got)
	}
	for name, want := range map[string]string{"cp1": "coordinator", "w1": "member"} {
		if n := rec.Plan[0].Nodes[name]; n.Role != want || n.State != Pending {
			t.Errorf("%s: %+v, want a pending %s", name, n, want)
		}
	}
	img := rec.Inputs.Images["next"]
	if !slices.Equal(img.Nodes, l.names()) || img.To != strings.Repeat("02", 32) || img.Source != "registry.lan/test@sha256:ab" {
		t.Errorf("images %+v", rec.Inputs.Images)
	}
	if rec.Kind != KindUpgrade || rec.Cluster != "lab" || rec.Inputs.Until != UntilReboot || rec.Inputs.Timeout != "5s" || rec.Inputs.Command != "chalkctl upgrade" {
		t.Errorf("record %+v", rec)
	}
	for name, n := range l.nodes {
		if got := n.changed(); len(got) > 0 || n.called("Fence") > 0 {
			t.Errorf("planning sent %s %q", name, got)
		}
	}
}

// A run that reboots members through a coordinator stops before it starts when the cluster has
// none; one that only stages needs none.
func TestPlanNeedsACoordinatorToHold(t *testing.T) {
	l := newLab(t, "w1", "w2")
	var out lines
	_, err := l.engineOf(&out).Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err == nil || err.Error() != "w1 is drained through a coordinator, but the cluster has none" {
		t.Errorf("planned a reboot without a coordinator: %v", err)
	}
	if _, err := l.engineOf(&out).Plan(context.Background(), l.upgradeRequest(UntilStage, "w1")); err != nil {
		t.Errorf("staging: %v", err)
	}
}

// The plan counts the coordinators among the nodes the front end read but leaves alone, as those
// an image of another name runs, without reading them again.
func TestPlanCountsObservedCoordinators(t *testing.T) {
	l := newLab(t, "x1", "w1")
	var out lines
	e := l.engineOf(&out)
	req := l.upgradeRequest(UntilReboot, "w1")
	req.Observed = map[string]Observation{"x1": {Info: &nodev1.InfoResponse{Flavor: "test"}, Status: &nodev1.StatusResponse{}, Role: flavor.Role{Coordinator: true}, Roled: true}}
	if _, err := e.Plan(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := e.Coordinators(); !slices.Equal(got, []string{"x1"}) {
		t.Errorf("coordinators %q", got)
	}
	if n := l.nodes["x1"].called("Info"); n > 0 {
		t.Errorf("x1 was read again: %d Info calls", n)
	}
}

// On a partial cluster, the plan probes the role of a node the front end observed without its role,
// rather than count it as no coordinator.
func TestPlanProbesTheRoleOfANodeObservedWithoutIt(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.partial = true
	var out lines
	e := l.engineOf(&out)
	req := l.upgradeRequest(UntilReboot, "w1")
	req.Observed = map[string]Observation{"cp1": {Info: &nodev1.InfoResponse{Flavor: "test"}, Status: &nodev1.StatusResponse{}}}
	if _, err := e.Plan(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := e.Coordinators(); !slices.Equal(got, []string{"cp1"}) {
		t.Errorf("coordinators %q", got)
	}
}

// A node of a flavor without a policy has no role: it is no coordinator and goes in a batch.
func TestPlanWithoutAPolicy(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	var out lines
	e := l.engineOf(&out)
	e.Flavors = nil
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "cp1", "w1"))
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Plan[0].Waves; !equalWaves(got, [][]string{{"cp1", "w1"}}) {
		t.Errorf("waves %q", got)
	}
	if rec.Plan[0].Nodes["cp1"].Role != "" {
		t.Errorf("cp1 has the role %q", rec.Plan[0].Nodes["cp1"].Role)
	}
}

// Start takes the run's token over every node of the cluster, names the run after the cluster,
// the day and the token's generation, and saves the record; the context carries the token.
func TestStart(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2")
	var out lines
	e := l.engineOf(&out)
	store := &MemoryStore{}
	if _, err := store.Save(context.Background(), &Record{APIVersion: APIVersion, Cluster: "lab", Fence: RecordFence{Cluster: "lab", Generation: 6}}, ""); err != nil {
		t.Fatal(err)
	}
	e.Store = store
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, taken, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if f, ok := client.FenceOf(ctx); !ok || f.String() != "lab/7" || taken.Fence.Executor != "test" {
		t.Errorf("the run's context carries %v, %v", f, ok)
	}
	day := time.Now().UTC().Format("20060102")
	if rec.ID != "lab-"+day+"-7" || rec.State != Running || rec.Fence != (RecordFence{Cluster: "lab", Generation: 7, Executor: "test"}) || rec.Started.IsZero() {
		t.Errorf("record %+v", rec)
	}
	saved, _, err := store.Load(context.Background())
	if err != nil || saved.ID != rec.ID || len(saved.Plan) != 1 {
		t.Errorf("saved %+v, %v", saved, err)
	}
	for name, n := range l.nodes {
		if n.called("Fence") != 1 {
			t.Errorf("%s was raised %d times", name, n.called("Fence"))
		}
	}
}

// A hook's Via asks the coordinator the run pinned for it first, else the node it prefers, and
// pins the one it asks in the record.
func TestViaPinsItsChoice(t *testing.T) {
	l := newLab(t, "cp1", "cp2", "w1")
	var out lines
	e := l.engineOf(&out)
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	x := e.execFor(e.nodes["w1"], BeforeReboot, Hook{Name: "drain"})
	refused := errors.New("refused")
	var asked []string
	via, err := x.Via(ctx, "cp2", func(error) bool { return true }, func(conn *client.Conn) error {
		info, err := conn.Info(ctx, &nodev1.InfoRequest{})
		if err != nil {
			return err
		}
		asked = append(asked, info.NodeName)
		if info.NodeName == "cp2" {
			return refused
		}
		return nil
	})
	if err != nil || via != "cp1" || !slices.Equal(asked, []string{"cp2", "cp1"}) {
		t.Errorf("via %q, %v, asked %q", via, err, asked)
	}
	want := []Choice{{Step: "upgrade/w1/beforeReboot/drain", Node: "cp1"}}
	if !slices.Equal(rec.Choices, want) {
		t.Errorf("choices %+v, want %+v", rec.Choices, want)
	}
	asked = nil
	if via, err := x.Via(ctx, "cp2", func(error) bool { return true }, func(conn *client.Conn) error {
		info, err := conn.Info(ctx, &nodev1.InfoRequest{})
		asked = append(asked, info.GetNodeName())
		return err
	}); err != nil || via != "cp1" || !slices.Equal(asked, []string{"cp1"}) {
		t.Errorf("the second call went via %q, %v, asked %q", via, err, asked)
	}
	if _, err := (exec{e: &Engine{}}).Via(ctx, "", nil, nil); !errors.Is(err, ErrNoCoordinator) {
		t.Errorf("without coordinators: %v", err)
	}
}

// brokenStore fails every save once broken is set.
type brokenStore struct {
	MemoryStore
	broken bool
}

func (b *brokenStore) Save(ctx context.Context, rec *Record, version string) (string, error) {
	if b.broken {
		return "", errors.New("the disk is full")
	}
	return b.MemoryStore.Save(ctx, rec, version)
}

// A Via whose choice cannot be pinned calls no coordinator, nor asks the next.
func TestViaWithoutItsPin(t *testing.T) {
	l := newLab(t, "cp1", "cp2", "w1")
	e := l.engineOf(&lines{})
	store := &brokenStore{}
	e.Store = store
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	store.broken = true
	called := false
	x := e.execFor(e.nodes["w1"], BeforeReboot, Hook{Name: "drain"})
	if _, err := x.Via(ctx, "", func(error) bool { return true }, func(*client.Conn) error {
		called = true
		return nil
	}); err == nil || !strings.Contains(err.Error(), "save the run record: the disk is full") || strings.Contains(err.Error(), "none of") {
		t.Errorf("err = %v", err)
	}
	if called {
		t.Error("called a coordinator without its pin")
	}
}

// Plan refuses a request the engine cannot run: an upgrade without a node's image, a reboot of
// other than one node, a delivery without a front end; SetDelivery refuses a node the run does not
// change.
func TestPlanChecksTheRequest(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	e := l.engineOf(&lines{})
	upgrade := l.upgradeRequest(UntilReboot, "w1")
	delete(upgrade.Images, "w1")
	for _, tc := range []struct {
		req  Request
		want string
	}{
		{upgrade, "an upgrade needs an image for w1"},
		{Request{Kind: KindReboot, All: l.names()}, "a reboot takes one node, not 0"},
	} {
		if _, err := e.Plan(context.Background(), tc.req); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", tc.req.Kind, err, tc.want)
		}
	}
	e.FrontEnd = nil
	if _, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"w1"}, All: l.names()}); err == nil || err.Error() != "a delivery needs the engine's FrontEnd and Dial" {
		t.Errorf("a delivery without a front end: %v", err)
	}
	if _, err := e.Plan(context.Background(), l.upgradeRequest(UntilStage, "w1")); err != nil {
		t.Fatal(err)
	}
	if err := e.SetDelivery("cp1", nil, ""); err == nil || err.Error() != "the run does not change cp1" {
		t.Errorf("SetDelivery of another node: %v", err)
	}
	if err := e.SetDelivery("w1", nil, ""); err != nil {
		t.Errorf("SetDelivery: %v", err)
	}
}

// Each reads only the nodes of the policy's flavor, and gives a node it cannot reach with its
// error.
func TestEach(t *testing.T) {
	l := newLab(t, "cp1", "w1", "x1")
	l.nodes["x1"].flavor = "other"
	var out lines
	e := l.engineOf(&out)
	if _, err := e.Plan(context.Background(), l.upgradeRequest(UntilStage, "w1")); err != nil {
		t.Fatal(err)
	}
	e.req.All = append(e.req.All, "gone")
	got := e.constraintExec(testPolicy{l}).Each(context.Background(), nil, func(_ context.Context, conn *client.Conn) (any, error) {
		return "read", nil
	})
	var names []string
	for _, r := range got {
		names = append(names, r.Node)
		if r.Node == "gone" && r.Err == nil || r.Node != "gone" && r.Value != "read" {
			t.Errorf("%+v", r)
		}
	}
	if !slices.Equal(names, []string{"cp1", "w1", "gone"}) {
		t.Errorf("read %q", names)
	}
}

// A rollback boots the one image the nodes vote for; a node that keeps no previous image must run
// it already, and nodes that vote for different images are refused.
func TestPlanRollback(t *testing.T) {
	l := newLab(t, "cp1", "w1", "w2")
	for _, n := range l.nodes {
		n.running, n.previous = root(2), root(1)
	}
	l.nodes["w2"].previous = nil
	l.nodes["w2"].running = root(1)
	var out lines
	e := l.engineOf(&out)
	rec, err := e.Plan(context.Background(), Request{Kind: KindRollback, All: l.names(), Until: UntilReboot, MaxUnavailable: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(e.RollbackTo().GetRootHash(), root(1)) || rec.Inputs.RollbackTo != strings.Repeat("01", 32) {
		t.Errorf("rolls back to %x, records %q", e.RollbackTo().GetRootHash(), rec.Inputs.RollbackTo)
	}
	if got := rec.Plan[0].Waves; !equalWaves(got, [][]string{{"cp1"}, {"w1"}, {"w2"}}) {
		t.Errorf("waves %q", got)
	}

	l.nodes["w2"].running = root(3)
	_, err = l.engineOf(&out).Plan(context.Background(), Request{Kind: KindRollback, All: l.names(), Until: UntilReboot})
	if err == nil || !strings.HasPrefix(err.Error(), "w2 does not run ") {
		t.Errorf("a node without a vote that runs another image: %v", err)
	}

	l.nodes["w2"].previous = root(3)
	_, err = l.engineOf(&out).Plan(context.Background(), Request{Kind: KindRollback, All: l.names(), Until: UntilReboot})
	if err == nil || !strings.HasPrefix(err.Error(), "the nodes roll back to different images: ") {
		t.Errorf("different votes: %v", err)
	}
}

// A node with a config on trial is refused before anything is sent.
func TestPlanRefusesAnOpenTrial(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].trial = &nodev1.ConfigTrial{Version: "v2", PreviousVersion: "v1"}
	l.nodes["w1"].config = "v2"
	var out lines
	_, err := l.engineOf(&out).Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"cp1", "w1"}, All: l.names(), Until: UntilConfirm})
	if err == nil || !strings.HasPrefix(err.Error(), "w1 runs config v2 on trial until ") {
		t.Errorf("planned a delivery to a node on trial: %v", err)
	}
}

// changeConstraint reports a change for the coordinators' config and refuses config with refuse.
type changeConstraint struct {
	refuse error
	named  *[]string
}

func (changeConstraint) Name() string { return "test-skew" }
func (changeConstraint) CheckImages(context.Context, Exec, map[string]*anypb.Any) error {
	return nil
}
func (changeConstraint) Changes(_ Exec, node string, _ config.Redacted) (string, error) {
	if strings.HasPrefix(node, "cp") {
		return "the API server from 1 to 2", nil
	}
	return "", nil
}
func (c changeConstraint) CheckConfig(_ context.Context, _ Exec, named []string) error {
	*c.named = named
	return c.refuse
}
func (changeConstraint) Summary(context.Context, Exec) []string { return nil }

// A delivery goes to the nodes in the order named, one at a time, unless a constraint reports a
// change: then the coordinators go first, after the constraints checked the config.
func TestPlanDeliver(t *testing.T) {
	l := newLab(t, "cp1", "cp2", "w1")
	var out lines
	e := l.engineOf(&out)
	rec, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"w1", "cp2", "cp1"}, All: l.names(), Until: UntilConfirm})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Plan[0].Waves; e.Ordered() || !equalWaves(got, [][]string{{"w1"}, {"cp2"}, {"cp1"}}) || rec.Plan[0].Delivery != DeliveryLive {
		t.Errorf("unordered waves %q", got)
	}

	var named []string
	l.constraints = []Constraint{changeConstraint{named: &named}}
	e = l.engineOf(&out)
	rec, err = e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"w1", "cp2", "cp1"}, All: l.names(), Until: UntilConfirm})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Plan[0].Waves; !e.Ordered() || !equalWaves(got, [][]string{{"cp1"}, {"cp2"}, {"w1"}}) {
		t.Errorf("ordered waves %q", got)
	}
	if !slices.Equal(named, []string{"w1", "cp2", "cp1"}) || !out.has("cp1: the config changes the API server from 1 to 2") {
		t.Errorf("checked %q, said:\n%s", named, out.String())
	}
	if rec.Plan[0].Nodes["cp1"].Role != "coordinator" || rec.Plan[0].Nodes["w1"].Role != "member" {
		t.Errorf("roles %+v %+v", rec.Plan[0].Nodes["cp1"], rec.Plan[0].Nodes["w1"])
	}

	refused := errors.New("the payloads need a delivery for good")
	e = l.engineOf(&out)
	if _, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"cp1"}, All: l.names(), RefuseOrdered: refused}); err != refused {
		t.Errorf("an ordered delivery refused: %v", err)
	}
}

// SendChunks sends a reader in chunks of ChunkSize, reports what it sent, and stops without an
// error once the stream is closed.
func TestSendChunks(t *testing.T) {
	data := bytes.Repeat([]byte{7}, 2*ChunkSize+5)
	var sizes []int
	var progress []uint64
	err := SendChunks(bytes.NewReader(data), func(c *nodev1.ImageChunk) error {
		sizes = append(sizes, len(c.Data))
		return nil
	}, func(sent uint64) { progress = append(progress, sent) })
	if err != nil || !slices.Equal(sizes, []int{ChunkSize, ChunkSize, 5}) || progress[2] != uint64(len(data)) {
		t.Errorf("sent %v, progress %v, %v", sizes, progress, err)
	}
	sends := 0
	err = SendChunks(bytes.NewReader(data), func(*nodev1.ImageChunk) error {
		sends++
		return io.EOF
	}, nil)
	if err != nil || sends != 1 {
		t.Errorf("a closed stream: %d sends, %v", sends, err)
	}
}

// lapsedLease has lapsed.
type lapsedLease struct{}

func (lapsedLease) Check(time.Time) error { return errors.New("it lapsed at 10:52:02") }

// dispatch records the side effect about to be sent and saves the record; a lapsed lease or an
// ended run stops it before it records anything.
func TestDispatch(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	var out lines
	e := l.engineOf(&out)
	store := &MemoryStore{}
	e.Store = store
	rec, err := e.Plan(context.Background(), l.upgradeRequest(UntilReboot, "w1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, _, err := e.Start(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	n := e.nodes["w1"]
	n.held = true
	if err := e.dispatch(ctx, n, Rebooting, "ensure-booted", &Expect{NotBootID: "0"}); err != nil {
		t.Fatal(err)
	}
	saved, _, _ := store.Load(ctx)
	if r := saved.Plan[0].Nodes["w1"]; r.State != Rebooting || r.Step != "ensure-booted" || !r.Held || r.Dispatched.IsZero() || r.Expect.NotBootID != "0" {
		t.Errorf("w1's record %+v", r)
	}

	e.Lease = lapsedLease{}
	if err := e.dispatch(ctx, n, Releasing, "release", nil); err == nil || err.Error() != "the run's lease: it lapsed at 10:52:02" {
		t.Errorf("a lapsed lease: %v", err)
	}
	e.Lease = nil
	ended, cancel := context.WithCancelCause(ctx)
	cancel(ErrFenced)
	if err := e.dispatch(ended, n, Releasing, "release", nil); err != ErrFenced {
		t.Errorf("an ended run: %v", err)
	}
	if saved, _, _ := store.Load(ctx); saved.Plan[0].Nodes["w1"].State != Rebooting {
		t.Errorf("w1's record after refused dispatches %+v", saved.Plan[0].Nodes["w1"])
	}
}

// A member its policy held says so after an error, in its flavor's words.
func TestStillHeld(t *testing.T) {
	failed := errors.New("w1: not healthy")
	n := &node{name: "w1", policy: testPolicy{}, role: flavor.Role{Member: true, Held: "drained"}}
	if err := n.stillHeld(failed); err != failed {
		t.Errorf("a node not held yet: %v", err)
	}
	n.held = true
	if err := n.stillHeld(failed); err.Error() != "w1: not healthy; it stays drained; run the command again to wait for it and release it" || !errors.Is(err, failed) {
		t.Errorf("a held node: %v", err)
	}
	n.role.Held = ""
	if got := n.heldNote(); got != "it stays held by its flavor" {
		t.Errorf("without its flavor's words: %q", got)
	}
}

// refreshingFrontEnd is testFrontEnd that has a node that runs the config get a delivery when
// refresh is set.
type refreshingFrontEnd struct {
	testFrontEnd
	refresh bool
}

func (f refreshingFrontEnd) Refresh(context.Context, *client.Conn, string) (bool, error) {
	return f.refresh, nil
}

// A delivery to one named node reads its status for the refresh, as one to several does: a node
// that runs the config but lacks what the delivery carries gets it.
func TestPlanDeliverRefreshesOneNode(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].config = "v2"
	var out lines
	e := l.engineOf(&out)
	e.FrontEnd = refreshingFrontEnd{refresh: true}
	if _, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"w1"}, All: l.names(), Until: UntilConfirm}); err != nil {
		t.Fatal(err)
	}
	if n := e.nodes["w1"]; n == nil || !n.refresh || n.runs != "v2" {
		t.Errorf("w1 planned as %+v, want a refresh of the config it runs", n)
	}
}

// A delivery to one named node that runs the config and needs no refresh is checked by the
// delivery as before: the node is planned without what it runs, so it gets the delivery.
func TestPlanDeliverOneNodeWithoutARefresh(t *testing.T) {
	l := newLab(t, "cp1", "w1")
	l.nodes["w1"].config = "v2"
	var out lines
	e := l.engineOf(&out)
	e.FrontEnd = refreshingFrontEnd{}
	if _, err := e.Plan(context.Background(), Request{Kind: KindDeliver, Nodes: []string{"w1"}, All: l.names(), Until: UntilConfirm}); err != nil {
		t.Fatal(err)
	}
	if n := e.nodes["w1"]; n == nil || n.refresh || n.runs != "" || n.version != "" {
		t.Errorf("w1 planned as %+v, want it checked by its delivery", n)
	}
}
