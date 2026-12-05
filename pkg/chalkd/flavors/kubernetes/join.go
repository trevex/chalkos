package kubernetes

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"k8s.io/client-go/kubernetes"

	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/etcd"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/pki"
)

// errBootstrapped ends the join: the node was bootstrapped, or joined, meanwhile.
var errBootstrapped = errors.New("the node is bootstrapped")

// errLeft ends the join: the node left etcd, and joins again only once reinstalled.
var errLeft = errors.New("the node left etcd; reinstall it to join the cluster again")

// errMemberRemoved stops the join: an operator removed the member the node started etcd with,
// and joining again would start etcd with that member's data.
var errMemberRemoved = errors.New("the node's etcd member was removed while joining; run chalkctl etcd leave and reinstall the node")

// errEarlierData refuses a fresh join: etcd would start with the data of another membership.
var errEarlierData = errors.New("etcd data from an earlier membership is present on VAR; run chalkctl etcd leave and reinstall the node")

// waitingError means the cluster to join is not there yet.
type waitingError struct{ err error }

func (e waitingError) Error() string { return e.err.Error() }
func (e waitingError) Unwrap() error { return e.err }

// waitingForCluster is the state of a control-plane node that is neither bootstrapped nor
// finds a cluster to join at the endpoint.
func waitingForCluster(c k8s.Cluster) string {
	return "waiting for the cluster at " + c.Endpoint + "; bootstrap only the first control plane of a new cluster"
}

// startJoin runs the join's loop unless it runs already.
func (k *side) startJoin() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.joining || k.stopped {
		return
	}
	k.joining = true
	g := k.loops()
	g.Go("the join", func(ctx context.Context) { k.superviseJoin(ctx, g) })
}

// setJoinStep records what the join does or why its last attempt failed, for the node's status.
func (k *side) setJoinStep(step string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.joinStep, k.joinWaiting = step, false
}

// setJoinWaiting records that the join finds no cluster at the endpoint, and why.
func (k *side) setJoinWaiting(err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.joinStep, k.joinWaiting = err.Error(), true
}

// joinStatus is the state of a control plane that is not bootstrapped. joining says whether the
// join's marker on STATE is set. Once the join started, the state names the join and its step or
// last error. It does so also while the cluster cannot be reached and after chalkd restarted.
func (k *side) joinStatus(c k8s.Cluster, joining bool) string {
	k.mu.Lock()
	step, waiting := k.joinStep, k.joinWaiting
	k.mu.Unlock()
	switch {
	case !joining && (waiting || step == ""):
		return waitingForCluster(c)
	case step == "":
		step = "resuming the join"
	}
	return "joining the cluster at " + c.Endpoint + ": " + step
}

// superviseJoin tries to join the cluster until the node is an etcd voter, then starts the
// control plane's loop in g, the group it runs in. It stops when the node was bootstrapped
// instead.
func (k *side) superviseJoin(ctx context.Context, g *loopGroup) {
	retry := k.timing.JoinRetry
	defer func() {
		k.mu.Lock()
		// stop forgot this loop already, and startLoops may have run another.
		if k.group == g {
			k.joining = false
		}
		k.mu.Unlock()
	}()
	// A join that keeps failing the same way logs it once.
	var logged string
	logChange := func(msg string) {
		if msg != logged {
			logged = msg
			log.Print(msg)
		}
	}
	for {
		err := k.joinOnce(ctx)
		_, waiting := errors.AsType[waitingError](err)
		_, stale := errors.AsType[*etcd.StaleMemberError](err)
		_, split := errors.AsType[*etcd.SplitError](err)
		switch {
		case err == nil:
			log.Print("kubernetes: joined the cluster; the control plane starts")
			k.setJoinStep("")
			k.mu.Lock()
			// Unless stop ended the loops meanwhile.
			if k.group == g {
				k.startLocked()
			}
			k.mu.Unlock()
			return
		case errors.Is(err, errBootstrapped), errors.Is(err, errLeft):
			k.setJoinStep("")
			return
		case waiting, errors.Is(err, knode.ErrNotPrepared):
		case stale, split, errors.Is(err, errEarlierData):
			logChange(fmt.Sprintf("kubernetes: %v", err))
		case errors.Is(err, errMemberRemoved):
			log.Printf("kubernetes: %v", err)
			k.setJoinStep(err.Error())
			return
		default:
			logChange(fmt.Sprintf("kubernetes: joining the cluster: %v; trying again every %v", err, retry))
			k.setJoinStep(fmt.Sprintf("%v; trying again", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

// joinOnce makes the node an etcd voter of the cluster at the endpoint: it adds the node as a
// learner, starts its etcd and promotes it once it caught up, then renders the rest of the
// control plane. A node that remembers adding itself, by its pin, continues where it stopped; one
// that finds a member of its name otherwise stops, as that member is stale.
func (k *side) joinOnce(ctx context.Context) error {
	if err := k.mayJoin(); err != nil {
		return err
	}
	if err := k.state.CheckPrepared(); err != nil {
		return err
	}
	share, err := k.state.ReadSecrets()
	if err != nil {
		return err
	}
	c, err := k.cluster()
	if err != nil {
		return err
	}
	n, err := k8s.ReadNode(k.state.NodeFile)
	if err != nil {
		return err
	}
	ips, err := k.state.ReadNodeIPs()
	if err != nil {
		return err
	}
	endpoints, err := k.hooks.EtcdEndpoints(ctx, c, share, ips)
	if err != nil {
		k.setJoinWaiting(err)
		return waitingError{err}
	}
	k.setJoinStep("checking etcd's members")
	cli, err := k.dialEtcd(c, share, endpoints...)
	if err != nil {
		return err
	}
	defer cli.Close()
	// The node joins only members of one cluster, and talks only to those that said so.
	rctx, cancel := k.etcdRequest(ctx)
	answered, err := cli.OneCluster(rctx, endpoints)
	cancel()
	if _, ok := errors.AsType[*etcd.SplitError](err); ok {
		k.setJoinStep(err.Error())
		return err
	}
	if err != nil {
		return err
	}
	cli.SetEndpoints(answered...)

	// Bootstrap refuses while the node joins.
	k.membership.Lock()
	defer k.membership.Unlock()
	if err := k.mayJoin(); err != nil {
		return err
	}
	pin, err := k.state.ReadPin()
	if err != nil {
		return err
	}
	peerURL := k8s.EtcdPeerURL(ips[0])
	rctx, cancel = k.etcdRequest(ctx)
	members, err := cli.Members(rctx)
	cancel()
	if err != nil {
		return err
	}
	own, ok, err := etcd.Own(members, n.Name, peerURL, pin != nil)
	if stale, ok := errors.AsType[*etcd.StaleMemberError](err); ok {
		name := stale.Member.Name
		if name == "" {
			name = fmt.Sprintf("%x", stale.Member.ID)
		}
		k.setJoinStep(fmt.Sprintf("%v; remove it with chalkctl etcd remove-member %s", err, name))
		return err
	}
	if err != nil {
		return err
	}
	if !ok {
		if err := k.checkFreshJoin(); err != nil {
			k.setJoinStep(err.Error())
			return err
		}
	}
	// The marker comes first: from here on the node may be a member, even when the reply to its
	// addition is lost, so it must never bootstrap a cluster of its own.
	if err := k.state.MarkJoining(c.Endpoint); err != nil {
		return err
	}
	var initialCluster string
	if ok {
		initialCluster = etcd.InitialCluster(members, own.ID, n.Name)
	} else {
		// The peers know the member by the addresses it is added with.
		if pin == nil {
			if err := k.state.WritePin(ips); err != nil {
				return err
			}
		}
		rctx, cancel := k.etcdRequest(ctx)
		own, initialCluster, err = cli.AddLearner(rctx, n.Name, peerURL)
		cancel()
		if err != nil {
			return err
		}
	}
	if err := k.state.WriteInitialCluster(initialCluster); err != nil {
		return err
	}
	if err := k.state.RenderEtcd(); err != nil {
		return fmt.Errorf("render etcd: %w", err)
	}
	k.setJoinStep(fmt.Sprintf("etcd member %x catches up", own.ID))
	promoteTimeout := k.timing.PromoteTimeout
	pctx, cancel := context.WithTimeout(ctx, promoteTimeout)
	defer cancel()
	switch err := cli.Promote(pctx, own.ID, k.timing.Poll, k.timing.EtcdTimeout); {
	case errors.Is(err, etcd.ErrMemberRemoved):
		return errMemberRemoved
	case err != nil && ctx.Err() == nil && pctx.Err() != nil:
		return fmt.Errorf("etcd member %x did not catch up with the leader within %v", own.ID, promoteTimeout)
	case err != nil:
		return err
	}
	if err := k.state.MarkEtcdInitialised(time.Now()); err != nil {
		return err
	}
	if err := k.state.RenderStaticPods(); err != nil {
		return fmt.Errorf("render the static pods: %w", err)
	}
	// Last: a node marked bootstrapped renders its static pods at boot and joins no more.
	return k.state.MarkJoined(time.Now())
}

// etcdEndpoints lists the client URLs of the etcd members other than the node's own, from the
// mirror pods of etcd's static pods the API server at the endpoint has.
func (k *side) etcdEndpoints(ctx context.Context, c k8s.Cluster, share kpki.Secrets, self []netip.Addr) ([]string, error) {
	// The endpoint's address, not its host: a joining node needs no DNS.
	cfg, err := newCredential(share, time.Now).restConfig(c.EndpointDialURL())
	if err != nil {
		return nil, err
	}
	cfg.Timeout = 10 * time.Second
	defer cfg.Transport.(*http.Transport).CloseIdleConnections()
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return etcd.EndpointsFromPods(ctx, client, self)
}

// clusterAnswers reports whether the API server at the endpoint presents a certificate of the
// materials' CA, as the cluster's API servers do. A refused connection, a timeout or a closed
// connection read as no cluster, which the first bootstrap behind a VIP no node holds yet needs. A
// certificate the materials' CA does not verify is an API server of another CA, as with a node
// installed from another secrets file, and returns a foreignCAError. It fails when it cannot tell:
// an endpoint or a CA bundle it cannot use would otherwise read as no cluster.
func clusterAnswers(ctx context.Context, c k8s.Cluster, share kpki.Secrets) (bool, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil {
		return false, fmt.Errorf("the cluster endpoint: %w", err)
	}
	roots, err := pki.BundlePool(share.CABundle())
	if err != nil {
		return false, fmt.Errorf("the share's CA: %w", err)
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	// The endpoint's first address, so the check needs no DNS; the certificate is verified for
	// the endpoint's host, which it holds beside the addresses.
	host := u.Hostname()
	if len(c.EndpointAddresses) > 0 {
		host = c.EndpointAddresses[0].Unmap().String()
	}
	d := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config:    &tls.Config{RootCAs: roots, ServerName: u.Hostname(), MinVersion: tls.VersionTLS12},
	}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return false, foreignCAError{endpoint: c.Endpoint, err: err}
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return false, foreignCAError{endpoint: c.Endpoint, err: err}
	}
	if err != nil {
		return false, nil
	}
	conn.Close()
	return true, nil
}

// foreignCAError means an API server answers at the endpoint with a certificate the materials' CA
// does not verify.
type foreignCAError struct {
	endpoint string
	err      error
}

func (e foreignCAError) Error() string {
	return fmt.Sprintf("an API server of another CA answers at %s (%v)", e.endpoint, e.err)
}

func (e foreignCAError) Unwrap() error { return e.err }

// mayJoin refuses joining a node that is bootstrapped or left etcd.
func (k *side) mayJoin() error {
	m, _, err := k.state.ReadMembership()
	switch {
	case err != nil:
		return err
	case m == knode.MembershipBootstrapped:
		return errBootstrapped
	case m == knode.MembershipLeft:
		return errLeft
	}
	return nil
}

// checkFreshJoin refuses adding the node to etcd when it finds no member of its own but etcd ran
// on it already: the member it started etcd with was removed, or its data is from an earlier
// membership. It deletes nothing.
func (k *side) checkFreshJoin() error {
	_, leftovers, err := k.state.ReadMembership()
	switch {
	case err != nil:
		return err
	case leftovers.InitialCluster:
		return errMemberRemoved
	case leftovers.EtcdData:
		return errEarlierData
	}
	return nil
}
