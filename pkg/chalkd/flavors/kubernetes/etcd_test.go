package kubernetes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/etcd"
	"github.com/trevex/chalkos/pkg/kubernetes/etcd/etcdtest"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/poll"
	"github.com/trevex/chalkos/pkg/testwait"
)

// etcdRetry is how long the tests wait before they ask etcd again to remove a member it refuses
// to remove for now.
const etcdRetry = 50 * time.Millisecond

// addMember starts a member of the name and makes it a voter of the cluster cli reaches.
func addMember(t *testing.T, cli *etcd.Client, ca pki.CertKey, name string) *etcdtest.Member {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	peerURL := etcdtest.PeerURL(t)
	var added etcd.Member
	var initial string
	// etcd adds no member while one it just promoted is not yet in touch with the others.
	err := poll.UntilDone(ctx, "the learner", 100*time.Millisecond, func(ctx context.Context) (err error) {
		added, initial, err = cli.AddLearner(ctx, name, peerURL)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	m := etcdtest.StartExisting(t, ca, name, peerURL, initial)
	if err := cli.Promote(ctx, added.ID, 100*time.Millisecond, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	return m
}

// memberNode is the bootstrapped control-plane node n1, whose etcd member runs with the
// members named in others. The members listen on free ports, so the tests that use it run in
// parallel; their health checks wait as long as the members on a busy machine take.
func memberNode(t *testing.T, others ...string) (*Plugin, *etcd.Client, map[string]*etcdtest.Member) {
	t.Helper()
	s, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	k := s.k
	p := k.state
	share, err := p.ReadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	n1 := etcdtest.StartNew(t, *share.EtcdCA, "n1")
	members := map[string]*etcdtest.Member{"n1": n1}
	cli, err := etcd.Dial([]string{n1.ClientURL}, etcdtest.ClientTLS(t, *share.EtcdCA))
	if err != nil {
		t.Fatal(err)
	}
	cli.RetryInterval = etcdRetry
	t.Cleanup(func() { cli.Close() })
	for _, name := range others {
		members[name] = addMember(t, cli, *share.EtcdCA, name)
	}
	k.o.LocalEtcd = n1.ClientURL
	k.timing.EtcdRetry = etcdRetry
	k.timing.EtcdStatusTimeout = liveEtcdTimeout
	k.hooks.EtcdStopped = func(context.Context, k8s.Cluster) error { return nil }
	ips, err := p.ReadNodeIPs()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.WritePin(ips); err != nil {
		t.Fatal(err)
	}
	write(t, p.BootstrappedMarker(), "")
	write(t, p.EtcdInitialisedMarker(), "")
	write(t, filepath.Join(p.EtcdData, "member", "snap", "db"), "")
	if err := p.RenderStaticPods(); err != nil {
		t.Fatal(err)
	}
	return s, cli, members
}

// etcdMembers are etcd's members as the etcd-members hook answers them.
func etcdMembers(t *testing.T, s *Plugin) []korch.Member {
	t.Helper()
	var m korch.EtcdMembers
	answerFacts(t, runHook(t, s, "etcd-members", `{}`), &m)
	return m.Members
}

// removeMember removes the member as the etcd-remove-member hook does, through the plugin's Go.
func removeMember(s *Plugin, member string, force bool) error {
	_, err := s.removeMember(context.Background(), member, force, "")
	return err
}

// leave takes the node out of etcd as the etcd-leave hook does, through the plugin's Go.
func leave(s *Plugin, force bool) error {
	return s.leave(context.Background(), force, "")
}

// checkLeft checks that the node keeps nothing of its membership and stays out of etcd.
func checkLeft(t *testing.T, s *Plugin) {
	t.Helper()
	k := s.k
	p := k.state
	if pods, err := os.ReadDir(p.Manifests()); err != nil || len(pods) != 0 {
		t.Errorf("static pods %v, %v after leaving", pods, err)
	}
	for _, f := range []string{p.Pin(), p.BootstrappedMarker(), p.EtcdInitialisedMarker(), p.EtcdInitialCluster(), p.JoiningMarker()} {
		if exists(f) {
			t.Errorf("%s outlived leaving", f)
		}
	}
	if hasData, _ := p.EtcdHasData(); hasData {
		t.Error("etcd's data outlived leaving")
	}
	if m, _, err := p.ReadMembership(); err != nil || m != knode.MembershipLeft {
		t.Errorf("membership = %v, %v after leaving", m, err)
	}
	if got := kubernetestest.Status(t, s).State; got != "left etcd; reinstall the node to join the cluster again" {
		t.Errorf("state %q", got)
	}
	// It neither joins nor bootstraps again.
	k.startLoops()
	k.mu.Lock()
	joining := k.joining
	k.mu.Unlock()
	if joining {
		t.Error("a node that left joins again")
	}
	if _, err := kubernetestest.Bootstrap(context.Background(), s); rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "left etcd") {
		t.Errorf("bootstrap after leaving: %v", err)
	}
	if err := leave(s, false); rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "left etcd") {
		t.Errorf("leaving again: %v", err)
	}
}

func TestEtcdMembers(t *testing.T) {
	t.Parallel()
	s, _, _ := memberNode(t, "cp2")
	list := etcdMembers(t, s)
	if len(list) != 2 || list[0].Name != "cp2" || list[1].Name != "n1" {
		t.Fatalf("members %v", list)
	}
	for _, m := range list {
		if m.Learner || m.Unhealthy != "" || len(m.PeerURLs) != 1 || m.ID == "" {
			t.Errorf("member %v, want a healthy voter", m)
		}
	}
}

// etcdState reads the members with their health, the leader and the cluster's ID; with statuses
// that fail it still lists the members, every one unhealthy, without a leader or cluster ID.
func TestEtcdState(t *testing.T) {
	t.Parallel()
	s, cli, _ := memberNode(t, "cp2")
	ctx := context.Background()
	st, err := s.k.etcdState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Members) != 2 || len(st.Unhealthy) != 0 {
		t.Errorf("members %v, unhealthy %v", st.Members, st.Unhealthy)
	}
	leader, err := cli.Leader(ctx, st.Members, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Leader.ID != leader.ID || st.Leader.Name == "" || len(st.ClusterID) != 16 {
		t.Errorf("leader %v, cluster %q; want %v and 16 hex digits", st.Leader, st.ClusterID, leader)
	}
	s.k.timing.EtcdStatusTimeout = time.Nanosecond
	st, err = s.k.etcdState(ctx)
	if err != nil || len(st.Members) != 2 || len(st.Unhealthy) != 2 || st.Leader.ID != 0 || st.ClusterID != "" {
		t.Errorf("etcdState without statuses = %+v, %v", st, err)
	}
}

func TestEtcdRemoveMember(t *testing.T) {
	t.Parallel()
	s, cli, members := memberNode(t, "cp2", "cp3")
	if err := removeMember(s, "n1", false); rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "chalkctl etcd leave n1") {
		t.Errorf("removing the node's own member: %v", err)
	}
	if err := removeMember(s, "cp9", false); rpc.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("removing an unknown member: %v", err)
	}
	stoppedMember(s)
	members["cp3"].Stop()
	// Without cp2, n1 and the stopped cp3 would be left.
	if err := removeMember(s, "cp2", false); rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "pass --ignore-quorum") {
		t.Errorf("removing cp2 while cp3 is down: %v", err)
	}
	list, err := cli.Members(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cp3, _ := etcd.Find(list, "cp3")
	// By its ID, as a member that never started has no name.
	if err := removeMember(s, fmt.Sprintf("%X", cp3.ID), false); err != nil {
		t.Fatalf("removing the stopped cp3: %v", err)
	}
	if list := etcdMembers(t, s); len(list) != 2 {
		t.Errorf("members %v, want cp2 and n1", list)
	}
}

func TestEtcdLeave(t *testing.T) {
	t.Parallel()
	s, _, members := memberNode(t, "cp2")
	share, err := s.k.state.ReadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	if err := leave(s, false); err != nil {
		t.Fatal(err)
	}
	cp2, err := etcd.Dial([]string{members["cp2"].ClientURL}, etcdtest.ClientTLS(t, *share.EtcdCA))
	if err != nil {
		t.Fatal(err)
	}
	defer cp2.Close()
	if list, err := cp2.Members(context.Background()); err != nil || len(list) != 1 || list[0].Name != "cp2" {
		t.Errorf("members %v, %v after n1 left", list, err)
	}
	checkLeft(t, s)
}

// leavingNode is a bootstrapped node n1 with the member cp2 beside it, whose etcd stops once
// its static pod is gone and which reaches the cluster through cp2 once its own member is removed.
func leavingNode(t *testing.T) *Plugin {
	t.Helper()
	s, _, members := memberNode(t, "cp2")
	k := s.k
	k.hooks.EtcdStopped = func(context.Context, k8s.Cluster) error { members["n1"].Stop(); return nil }
	k.hooks.EtcdEndpoints = func(context.Context, k8s.Cluster, kpki.Secrets, []netip.Addr) ([]string, error) {
		return []string{members["cp2"].ClientURL}, nil
	}
	// The node's own etcd does not answer once stopped; asking it ends after the timeout.
	k.timing.EtcdTimeout = silentEtcdTimeout
	return s
}

// A leave whose etcd did not stop is retried: the node's member is gone and its markers say it
// left, and the retry deletes what the first leave kept.
func TestEtcdLeaveRetriedAfterEtcdKeptRunning(t *testing.T) {
	t.Parallel()
	s := leavingNode(t)
	k := s.k
	stopped := k.hooks.EtcdStopped
	k.hooks.EtcdStopped = func(ctx context.Context, c k8s.Cluster) error {
		_ = stopped(ctx, c)
		return errors.New("etcd still listens")
	}
	if err := leave(s, false); rpc.CodeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "its etcd did not stop") {
		t.Fatalf("first leave: %v, want its etcd named", err)
	}
	if m, l, err := k.state.ReadMembership(); err != nil || m != knode.MembershipLeft || !l.Pinned || !l.EtcdData {
		t.Fatalf("after the first leave: %v %+v, %v; want left with the pin and etcd's data", m, l, err)
	}
	k.hooks.EtcdStopped = stopped
	if err := leave(s, false); err != nil {
		t.Fatalf("retried leave: %v", err)
	}
	checkLeft(t, s)
}

// A node marked left whose etcd data outlived the leave finishes it on its own: no member needs
// to answer.
func TestEtcdLeaveFinishesLocallyOnceLeft(t *testing.T) {
	t.Parallel()
	s, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	k := s.k
	p := k.state
	k.o.LocalEtcd = "https://127.0.0.1:1"
	k.hooks.EtcdEndpoints = func(context.Context, k8s.Cluster, kpki.Secrets, []netip.Addr) ([]string, error) {
		return nil, errors.New("no control plane answers")
	}
	k.hooks.EtcdStopped = func(context.Context, k8s.Cluster) error { return nil }
	write(t, p.BootstrappedMarker(), "")
	write(t, p.EtcdInitialisedMarker(), "")
	write(t, filepath.Join(p.EtcdData, "member", "snap", "db"), "")
	if err := p.RenderStaticPods(); err != nil {
		t.Fatal(err)
	}
	if err := p.MarkLeft(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := leave(s, false); err != nil {
		t.Fatalf("leave of a node marked left: %v", err)
	}
	checkLeft(t, s)
}

// A leave interrupted while it cleared the membership is retried: the bootstrapped marker and
// the pin it had not removed yet go too.
func TestEtcdLeaveRetriedAfterPartialClear(t *testing.T) {
	t.Parallel()
	s := leavingNode(t)
	p := s.k.state
	if err := leave(s, false); err != nil {
		t.Fatal(err)
	}
	write(t, p.BootstrappedMarker(), "")
	write(t, p.Pin(), "192.168.100.11\n")
	if err := leave(s, false); err != nil {
		t.Fatalf("retried leave: %v", err)
	}
	checkLeft(t, s)
}

// A node that left and holds nothing of its membership but the joining marker left already: a
// leave again is refused as such.
func TestEtcdLeaveAfterLeftWithJoiningMarker(t *testing.T) {
	t.Parallel()
	s := leavingNode(t)
	p := s.k.state
	if err := leave(s, false); err != nil {
		t.Fatal(err)
	}
	write(t, p.JoiningMarker(), "https://192.168.100.11:6443\n")
	err := leave(s, false)
	if rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "the node left etcd already") {
		t.Fatalf("leave again: %v, want a refusal saying it left already", err)
	}
	if !hasNotEtcdMember(err) {
		t.Errorf("leave again: %v, want the NotEtcdMember detail", err)
	}
}

// A node whose member an operator removed while it joined still leaves: etcd has nothing left to
// remove, and the node deletes what the join left behind.
func TestEtcdLeaveAfterMemberRemoved(t *testing.T) {
	t.Parallel()
	s, _, cli := joiningNode(t)
	k := s.k
	k.hooks.EtcdStopped = func(context.Context, k8s.Cluster) error { return nil }
	// The node's own etcd does not answer; asking it ends after the timeout.
	k.timing.EtcdTimeout = silentEtcdTimeout
	k.startLoops()
	testwait.Eventually(t, "the learner's state", func() bool { return strings.Contains(kubernetestest.Status(t, s).State, "catches up") })
	learner := slices.IndexFunc(members(t, cli), func(m etcd.Member) bool { return m.Learner })
	if learner < 0 {
		t.Fatal("no learner")
	}
	if err := cli.Remove(context.Background(), members(t, cli)[learner].ID, false, ""); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "the join to stop", func() bool {
		return strings.Contains(kubernetestest.Status(t, s).State, "run chalkctl etcd leave and reinstall the node")
	})
	// The learner's etcd wrote its data.
	write(t, filepath.Join(k.state.EtcdData, "member", "snap", "db"), "")

	if err := leave(s, false); err != nil {
		t.Fatal(err)
	}
	if list := members(t, cli); len(list) != 1 || list[0].Name != "cp0" {
		t.Errorf("members %+v, want cp0 alone", list)
	}
	checkLeft(t, s)
}

// liveEtcdTimeout is how long a health check waits for each etcd member; a check of a stopped
// member waits it out. The members run in the test's process, beside the other tests, and on a
// busy machine one may take more than the three seconds of a node to answer the check's new
// connection.
const liveEtcdTimeout = 10 * time.Second

// stoppedMember shortens the health checks of a test that stops a member, as each check waits
// the timeout out for it; five seconds still leave the members that are up room on a busy machine.
func stoppedMember(s *Plugin) {
	s.k.timing.EtcdStatusTimeout = 5 * time.Second
}

// silentEtcdTimeout bounds the requests to etcd where the node's own member does not answer.
// Every leave waits it out for that member, but it bounds the requests to the other members too,
// which on a busy machine take seconds to answer or to commit a member's removal.
const silentEtcdTimeout = 10 * time.Second

// otherMembersOnly makes the node's own etcd member stop answering, while the API server lists
// the other members.
func otherMembersOnly(t *testing.T, s *Plugin, others ...*etcdtest.Member) {
	t.Helper()
	k := s.k
	k.o.LocalEtcd = etcdtest.Silent(t)
	k.timing.EtcdTimeout = silentEtcdTimeout
	k.hooks.EtcdEndpoints = func(context.Context, k8s.Cluster, kpki.Secrets, []netip.Addr) ([]string, error) {
		var urls []string
		for _, m := range others {
			urls = append(urls, m.ClientURL)
		}
		return urls, nil
	}
}

// A bootstrapped node whose own etcd member does not answer leaves through the other members only
// when forced, as when it lost its pinned address and its etcd cannot run.
func TestEtcdLeaveNeedsLocalMemberOrForce(t *testing.T) {
	t.Parallel()
	s, cli, others := memberNode(t, "cp2", "cp3")
	otherMembersOnly(t, s, others["cp2"], others["cp3"])
	err := leave(s, false)
	if rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "does not answer") || !strings.Contains(err.Error(), "--through-others") {
		t.Errorf("leaving while the node's member does not answer: %v", err)
	}
	p := s.k.state
	if !exists(p.Pin()) || !exists(p.BootstrappedMarker()) || exists(p.LeftMarker()) || len(members(t, cli)) != 3 {
		t.Error("a refused leave changed the node")
	}
	if pods, _ := os.ReadDir(p.Manifests()); len(pods) != 4 {
		t.Errorf("static pods %v after a refused leave", pods)
	}
	if err := leave(s, true); err != nil {
		t.Fatalf("forced leave: %v", err)
	}
	// n1's member stopped once removed.
	cli.SetEndpoints(others["cp2"].ClientURL)
	if list := members(t, cli); len(list) != 2 || slices.ContainsFunc(list, func(m etcd.Member) bool { return m.Name == "n1" }) {
		t.Errorf("members %+v after n1 left", list)
	}
	checkLeft(t, s)
}

// A bootstrapped node whose member an operator removed leaves without --through-others, although its etcd
// stopped answering.
func TestEtcdLeaveAfterOwnMemberRemoved(t *testing.T) {
	t.Parallel()
	s, _, members := memberNode(t, "cp2", "cp3")
	share, err := s.k.state.ReadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	cp2, err := etcd.Dial([]string{members["cp2"].ClientURL}, etcdtest.ClientTLS(t, *share.EtcdCA))
	if err != nil {
		t.Fatal(err)
	}
	cp2.RetryInterval = etcdRetry
	defer cp2.Close()
	list, err := cp2.Members(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n1, err := etcd.Find(list, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if err := cp2.Remove(context.Background(), n1.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	otherMembersOnly(t, s, members["cp2"], members["cp3"])
	if err := leave(s, false); err != nil {
		t.Fatal(err)
	}
	checkLeft(t, s)
}

// A node leaves only while the voters left keep a healthy quorum, and changes nothing otherwise.
func TestEtcdLeaveRefusedWithoutQuorum(t *testing.T) {
	t.Parallel()
	s, _, members := memberNode(t, "cp2", "cp3")
	stoppedMember(s)
	members["cp3"].Stop()
	err := leave(s, false)
	if rpc.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "quorum") {
		t.Errorf("leaving while cp3 is down: %v", err)
	}
	p := s.k.state
	if !exists(p.Pin()) || !exists(p.BootstrappedMarker()) || exists(p.LeftMarker()) || len(etcdMembers(t, s)) != 3 {
		t.Error("a refused leave changed the node")
	}
	if pods, _ := os.ReadDir(p.Manifests()); len(pods) != 4 {
		t.Errorf("static pods %v after a refused leave", pods)
	}
}

// hasNotEtcdMember reports whether err, as the interceptor answers it, carries the NotEtcdMember
// detail.
func hasNotEtcdMember(err error) bool {
	for _, d := range rpc.Codes(nil).Error(err).Details() {
		if v, err := connectproto.UnmarshalErrorDetail(d); err == nil {
			if _, ok := v.(*kubernetesv1.NotEtcdMember); ok {
				return true
			}
		}
	}
	return false
}

// A node that is no etcd member refuses to list or leave etcd. A control plane says so, with the
// hook's NOT_ETCD_MEMBER or the error detail, which tells chalkctl to ask the next one and a client that removes the node that its
// leave is done; a worker's refusal has no such detail.
func TestEtcdNeedsMember(t *testing.T) {
	worker, _ := kubernetesNode(t, k8s.KindWorker, true)
	waiting, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	for name, tc := range map[string]struct {
		s    *Plugin
		want bool
	}{"worker": {worker, false}, "not bootstrapped": {waiting, true}} {
		resp := runHook(t, tc.s, "etcd-members", `{}`)
		if got := resp.GetReason().GetDomain() + "/" + resp.GetReason().GetReason(); resp.Result != hookv1.RunResponse_RESULT_DENIED || (got == korch.NotEtcdMember) != tc.want {
			t.Errorf("members on %s: %s %s %q, NOT_ETCD_MEMBER wanted: %v", name, resp.Result, got, resp.Message, tc.want)
		}
		err := leave(tc.s, false)
		if rpc.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("leaving on %s: %v", name, err)
		}
		if got := hasNotEtcdMember(err); got != tc.want {
			t.Errorf("leaving on %s: %v has the NotEtcdMember detail: %v, want %v", name, err, got, tc.want)
		}
	}
	// leave gives its own text, not the default that sends the client to another node.
	if err := leave(waiting, false); err == nil || err.Error() != "the node is not an etcd member" {
		t.Errorf("leaving on a node that is not bootstrapped: %v, want %q", err, "the node is not an etcd member")
	}
}

// Leaving waits for the lock on the control plane's certificates, which a renewal holds while it
// renders the static pods, so no renewal renders them once the node removed them.
func TestEtcdLeaveWaitsForTheCertificateLock(t *testing.T) {
	t.Parallel()
	s, _, _ := memberNode(t, "cp2")
	p := s.k.state
	unlock, err := p.LockPKI(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The leave tries the lock once etcd removed the member.
	tried := closedAfterWriting(t, filepath.Join(p.RunDir, ".pki.lock"))
	left := make(chan error, 1)
	go func() { left <- leave(s, false) }()
	select {
	case err := <-tried:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-left:
		t.Fatalf("the leave ended (%v) before it tried the certificates' lock", err)
	case <-time.After(time.Minute):
		t.Fatal("the leave did not try the certificates' lock")
	}
	if exists(p.LeftMarker()) {
		t.Error("the node left while a renewal held the certificates' lock")
	}
	if pods, _ := os.ReadDir(p.Manifests()); len(pods) != 4 {
		t.Errorf("static pods %v while a renewal held the certificates' lock", pods)
	}
	unlock()
	select {
	case err := <-left:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the leave did not end once the lock was released")
	}
	checkLeft(t, s)
}

// closedAfterWriting returns a channel that receives once a file opened for writing at path is
// closed, or the error that ends the wait. A try for the lock on the control plane's certificates
// opens the lock file for writing and closes it again while another holds the lock.
func closedAfterWriting(t *testing.T, path string) <-chan error {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), "inotify")
	t.Cleanup(func() { f.Close() })
	if _, err := unix.InotifyAddWatch(fd, path, unix.IN_CLOSE_WRITE); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() {
		_, err := f.Read(make([]byte, unix.SizeofInotifyEvent+unix.NAME_MAX+1))
		closed <- err
	}()
	return closed
}

// TestRemoveErrorCodes: etcd that does not answer in time makes chalkctl ask another member,
// and one that refuses does not.
func TestRemoveErrorCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		want connect.Code
	}{
		{fmt.Errorf("remove the member 1: %w", context.DeadlineExceeded), connect.CodeUnavailable},
		{context.Canceled, connect.CodeUnavailable},
		{status.Error(codes.Unavailable, "no connection"), connect.CodeUnavailable},
		{fmt.Errorf("remove the member 1: %w", status.Error(codes.DeadlineExceeded, "too slow")), connect.CodeUnavailable},
		{rpctypes.ErrUnhealthy, connect.CodeUnavailable},
		{rpctypes.ErrMemberNotFound, connect.CodeFailedPrecondition},
		{&etcd.QuorumError{Voters: 2, Healthy: 1, Quorum: 2}, connect.CodeFailedPrecondition},
	} {
		if got := rpc.CodeOf(removeError(c.err)); got != c.want {
			t.Errorf("removeError(%v) has code %v, want %v", c.err, got, c.want)
		}
	}
}

// A leaving leader hands etcd's leadership to the member its request names.
func TestEtcdLeaveHandsOffToTheNamedMember(t *testing.T) {
	t.Parallel()
	s, cli, members := memberNode(t, "cp2", "cp3")
	k := s.k
	k.hooks.EtcdStopped = func(context.Context, k8s.Cluster) error { members["n1"].Stop(); return nil }
	k.hooks.EtcdEndpoints = func(context.Context, k8s.Cluster, kpki.Secrets, []netip.Addr) ([]string, error) {
		return []string{members["cp2"].ClientURL, members["cp3"].ClientURL}, nil
	}
	k.timing.EtcdTimeout = silentEtcdTimeout
	var mu sync.Mutex
	var logged []string
	k.hooks.EtcdLogf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// n1 leads first, so that its leave hands the leadership off.
	err := poll.UntilDone(ctx, "n1 to lead", 100*time.Millisecond, func(ctx context.Context) error {
		list, err := cli.Members(ctx)
		if err != nil {
			return err
		}
		leader, err := cli.Leader(ctx, list, nil)
		if err != nil || leader.Name == "n1" {
			return err
		}
		_, err = cli.HandOff(ctx, list, nil, leader.ID, "n1")
		return cmp.Or(err, errors.New("n1 does not lead yet"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.leave(context.Background(), false, "cp3"); err != nil {
		t.Fatal(err)
	}
	// The hand-off itself must have moved the leadership, not an election that cp3 happened to
	// win.
	mu.Lock()
	want := "moved etcd's leadership from the member n1 to cp3 before its removal"
	if !slices.Contains(logged, want) {
		t.Errorf("logged %q, want %q", logged, want)
	}
	mu.Unlock()
	share, err := s.k.state.ReadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	cp3, err := etcd.Dial([]string{members["cp3"].ClientURL}, etcdtest.ClientTLS(t, *share.EtcdCA))
	if err != nil {
		t.Fatal(err)
	}
	defer cp3.Close()
	list, err := cp3.Members(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if leader, err := cp3.Leader(ctx, list, nil); err != nil || leader.Name != "cp3" {
		t.Errorf("the leader after n1 left is %v, %v; want cp3", leader, err)
	}
}
