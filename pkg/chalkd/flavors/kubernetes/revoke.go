package kubernetes

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	kapply "github.com/trevex/chalkos/pkg/kubernetes/apply"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/kubernetes/revoked"
	"github.com/trevex/chalkos/pkg/pki"
)

func (p *Plugin) RevokeNode(ctx context.Context, req *kubernetesv1.RevokeNodeRequest) (*kubernetesv1.RevokeNodeResponse, error) {
	name := req.Node
	if err := checkNodeName(name); err != nil {
		return nil, err
	}
	// A bootstrapped control plane's API server keeps the revoked nodes.
	cs, cp, err := p.k.apiClient(p.k.etcdMember)
	if err != nil {
		return nil, err
	}
	validity := certValidity(cp.cluster)
	var list revoked.List
	var at time.Time
	if req.Refresh {
		at, list, err = refreshRevocation(ctx, cs, name, validity)
	} else {
		at, list, err = revokeNode(ctx, cs, name, p.fleetCluster(), validity)
	}
	if err != nil {
		return nil, err
	}
	// What fails once the list is written, the same call repairs.
	done, again := name+" is revoked", "revoking it again"
	if req.Refresh {
		done, again = "the revocation of "+name+" is refreshed", "refreshing it again"
	}
	if err := kapply.EnforceRevoked(ctx, cs); err != nil {
		return nil, rpc.Errorf(connect.CodeUnavailable, "%s, but the API server's admission policy was not updated: %w; %s applies it", done, err, again)
	}
	deleted := true
	switch err := cs.CoreV1().Nodes().Delete(ctx, name, metav1.DeleteOptions{}); {
	case apierrors.IsNotFound(err):
		deleted = false
	case err != nil:
		return nil, rpc.Errorf(connect.CodeUnavailable, "%s, but deleting its Node failed: %w; %s deletes it", done, err, again)
	}
	if req.Refresh {
		log.Printf("kubernetes: refreshed the revocation of node %s", name)
	} else {
		log.Printf("kubernetes: revoked node %s", name)
	}
	return &kubernetesv1.RevokeNodeResponse{
		RevokedAt:    timestamppb.New(at),
		NodeDeleted:  deleted,
		ListLength:   uint32(revoked.LiteralLength(list)),
		ListCapacity: revoked.MaxLiteralLength,
	}, nil
}

// revokeNode lists the node as revoked, keeping the time of an earlier revocation, if the list has
// room for it. It returns the time and the revoked nodes with it.
func revokeNode(ctx context.Context, cs kubernetes.Interface, name, cluster string, validity time.Duration) (time.Time, revoked.List, error) {
	list, err := policyRoom(ctx, cs, name, cluster)
	if err != nil {
		return time.Time{}, nil, err
	}
	at, err := revoked.Revoke(ctx, cs, name, time.Now(), validity)
	if err != nil {
		return time.Time{}, nil, rpc.Errorf(connect.CodeUnavailable, "%w", err)
	}
	list[name] = at
	return at, list, nil
}

// refreshRevocation lists the node, revoked already, as revoked now, and refuses a node not
// revoked with NOT_FOUND. It returns the time and the revoked nodes as it left them.
func refreshRevocation(ctx context.Context, cs kubernetes.Interface, name string, validity time.Duration) (time.Time, revoked.List, error) {
	at, listed, err := revoked.Refresh(ctx, cs, name, time.Now(), validity)
	if err != nil {
		return time.Time{}, nil, rpc.Errorf(connect.CodeUnavailable, "%w", err)
	}
	if !listed {
		return time.Time{}, nil, rpc.Errorf(connect.CodeNotFound, "node %s is not revoked, so its revocation is not refreshed", name)
	}
	list, err := revoked.Load(ctx, cs)
	if err != nil {
		return time.Time{}, nil, rpc.Errorf(connect.CodeUnavailable, "%w", err)
	}
	return at, list, nil
}

func (p *Plugin) UnrevokeNode(ctx context.Context, req *kubernetesv1.UnrevokeNodeRequest) (*kubernetesv1.UnrevokeNodeResponse, error) {
	name := req.Node
	if err := checkNodeName(name); err != nil {
		return nil, err
	}
	cs, cp, err := p.k.apiClient(p.k.etcdMember)
	if err != nil {
		return nil, err
	}
	// The CAs are checked against the time the node is listed with when it is removed, which
	// another control plane may have changed since a first read.
	var stale []string
	at, listed, err := revoked.Unrevoke(ctx, cs, name, func(at time.Time) error {
		var err error
		if stale, err = p.staleCAs(cp.share, at); err != nil {
			return rpc.Errorf(connect.CodeInternal, "%w", err)
		}
		if len(stale) > 0 && !req.Force {
			return rpc.Errorf(connect.CodeFailedPrecondition, "%s; rotate them first, or pass --allow-old-ca to unrevoke %s anyway", staleWarning(name, at, stale), name)
		}
		return nil
	})
	if _, ok := errors.AsType[rpc.Coded](err); ok {
		return nil, err
	}
	if err != nil {
		return nil, rpc.Errorf(connect.CodeUnavailable, "%w", err)
	}
	// A node unlisted already may be unrevoked again because the policy was not updated then.
	if err := kapply.EnforceRevoked(ctx, cs); err != nil {
		if !listed {
			return nil, rpc.Errorf(connect.CodeUnavailable, "node %s is not revoked, but the API server's admission policy was not updated: %w", name, err)
		}
		return nil, rpc.Errorf(connect.CodeUnavailable, "%s is unrevoked, but the API server's admission policy was not updated and still denies its writes: %w; unrevoking it again applies it", name, err)
	}
	if !listed {
		return nil, rpc.Errorf(connect.CodeNotFound, "node %s is not revoked", name)
	}
	if len(stale) > 0 {
		log.Printf("kubernetes: unrevoked node %s, forced: %s", name, staleWarning(name, at, stale))
	} else {
		log.Printf("kubernetes: unrevoked node %s", name)
	}
	resp := &kubernetesv1.UnrevokeNodeResponse{StaleCas: stale}
	if !at.IsZero() {
		resp.RevokedAt = timestamppb.New(at)
	}
	return resp, nil
}

// policyRoom refuses, with the reason REVOKED_LIST_FULL, to revoke a node not revoked yet while
// the admission policy's map of revoked nodes would grow past revoked.MaxLiteralLength with it,
// which the API server could not compile. It returns the revoked nodes as it read them, with the
// node among them. Its advice rotates the CAs of the cluster.
func policyRoom(ctx context.Context, cs kubernetes.Interface, name, cluster string) (revoked.List, error) {
	list, err := revoked.Load(ctx, cs)
	if err != nil {
		return nil, rpc.Errorf(connect.CodeUnavailable, "%w", err)
	}
	if _, ok := list[name]; ok {
		return list, nil
	}
	list[name] = time.Now()
	if n := revoked.LiteralLength(list); n > revoked.MaxLiteralLength {
		return nil, rpc.Reasonf(connect.CodeFailedPrecondition, k8s.ReasonRevokedListFull,
			"revoking %s would make the admission policy's map of the %d revoked nodes %d characters long, "+
				"past the %d chalkos allows below the API server's limit on an expression; make room: drop the expired revocations with "+
				"chalkctl node prune-revoked, or rotate the CAs with chalkctl rotate os-ca and chalkctl rotate %s, "+
				"each to its finish, which drops the nodes revoked before both",
			name, len(list), n, revoked.MaxLiteralLength, k8s.CAsTarget(cluster))
	}
	return list, nil
}

// certValidity is how long a node's certificates are valid: chalkos's node certificates for
// pki.LeafValidity, the kubelet's client certificates for the controller-manager's
// cluster-signing-duration, a year unless the Cluster's extra flags set it longer. It reads the
// Cluster as the control plane has it now. A revocation and a refresh store the expiry it gives
// in the node's entry, which lowering the flag later does not shorten; PruneRevoked applies it only
// to an entry stored without an expiry.
func certValidity(c k8s.Cluster) time.Duration {
	v := pki.LeafValidity
	for name, value := range c.ExtraArgs["kube-controller-manager"] {
		if k8s.FlagName(name) != "cluster-signing-duration" {
			continue
		}
		if d, err := time.ParseDuration(value); err == nil && d > v {
			v = d
		}
	}
	return v
}

// PruneRevoked drops the revoked nodes whose certificates have all expired, and those revoked
// before every OS CA and Kubernetes CA the control plane trusts was made, whose certificates
// chain to no trusted CA. It applies the admission policy again even when it dropped none, so
// calling it again applies a policy an earlier call failed to.
//
// A control plane drops no revoked node by itself: only this call does, which chalkctl makes once
// it knows that no revocation it handed certificates past is left unrefreshed.
func (p *Plugin) PruneRevoked(ctx context.Context, _ *kubernetesv1.PruneRevokedRequest) (*kubernetesv1.PruneRevokedResponse, error) {
	cs, cp, err := p.k.apiClient(p.k.etcdMember)
	if err != nil {
		return nil, err
	}
	osCAs, kubernetesCAs, err := p.trustedCAs(cp.share)
	if err != nil {
		return nil, rpc.Errorf(connect.CodeInternal, "%w", err)
	}
	validity, now := certValidity(cp.cluster), time.Now()
	removed, err := revoked.Prune(ctx, cs, func(_ string, e revoked.Entry) bool {
		return e.Expired(now, validity) || len(staleAt(p.fleetCluster(), osCAs, kubernetesCAs, e.At)) == 0
	})
	if err != nil {
		return nil, rpc.Errorf(connect.CodeUnavailable, "%w", err)
	}
	if len(removed) > 0 {
		log.Printf("kubernetes: dropped the revoked nodes %s: their certificates expired, or they were revoked before every trusted OS CA and Kubernetes CA was made", strings.Join(removed, ", "))
	}
	if err := kapply.EnforceRevoked(ctx, cs); err != nil {
		dropped := "no revoked node was dropped"
		if len(removed) > 0 {
			dropped = "the revoked nodes " + strings.Join(removed, ", ") + " were dropped"
		}
		return nil, rpc.Errorf(connect.CodeUnavailable, "%s, but the API server's admission policy was not updated: %w; pruning again applies it", dropped, err)
	}
	list, err := revoked.Load(ctx, cs)
	if err != nil {
		return nil, rpc.Errorf(connect.CodeUnavailable, "%w", err)
	}
	return &kubernetesv1.PruneRevokedResponse{
		Pruned:       removed,
		ListLength:   uint32(revoked.LiteralLength(list)),
		ListCapacity: revoked.MaxLiteralLength,
	}, nil
}

// checkNodeName refuses what is no Kubernetes node name, which the revoked nodes would never
// match, such as W1 for w1.
func checkNodeName(name string) error {
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		return rpc.Errorf(connect.CodeInvalidArgument, "the node name %q is invalid: %s", name, strings.Join(errs, "; "))
	}
	return nil
}

// notRevoked refuses to renew the node certificate of a revoked node. Without the revoked nodes,
// the node may be among them: nothing is renewed until they can be read.
func (k *side) notRevoked(ctx context.Context, name string) error {
	list, err := k.hooks.RevokedNodes(ctx)
	if _, ok := errors.AsType[rpc.Coded](err); ok {
		return err
	}
	if err != nil {
		return rpc.Errorf(connect.CodeUnavailable, "%w; no node certificate is renewed until they can be read", err)
	}
	at, ok := list[name]
	if !ok {
		return nil
	}
	since := ""
	if !at.IsZero() {
		since = " since " + at.UTC().Format(time.RFC3339)
	}
	return rpc.Errorf(connect.CodePermissionDenied, "node %s is revoked%s; chalkctl node unrevoke %s lets it renew again", name, since, name)
}

// loadRevoked reads the revoked nodes through the control plane's own API server.
func (k *side) loadRevoked(ctx context.Context) (revoked.List, error) {
	cs, _, err := k.apiClient(k.controlPlane)
	if err != nil {
		return nil, err
	}
	return revoked.Load(ctx, cs)
}

// revokedStatus lists the revoked nodes in a bootstrapped control plane's status, with how full
// their list is, or why they could not be read.
func (k *side) revokedStatus(ctx context.Context, st *kubernetesv1.StatusResponse) {
	st.RevokedListCapacity = revoked.MaxLiteralLength
	list, err := k.loadRevoked(ctx)
	if err != nil {
		st.RevokedNodesError = err.Error()
		return
	}
	for _, name := range slices.Sorted(maps.Keys(list)) {
		n := &kubernetesv1.RevokedNode{Name: name}
		if at := list[name]; !at.IsZero() {
			n.RevokedAt = timestamppb.New(at)
		}
		st.RevokedNodes = append(st.RevokedNodes, n)
	}
	st.RevokedListLength = uint32(revoked.LiteralLength(list))
}

// trustedCAs are the OS CAs the node trusts and the Kubernetes CAs of the materials: the one that
// issues and those accepted during a rotation.
func (p *Plugin) trustedCAs(share kpki.Secrets) (osCAs, kubernetesCAs []*x509.Certificate, err error) {
	cert := p.node.NodeCertificate()
	if cert == nil {
		return nil, nil, errors.New("the node trusts no OS CA")
	}
	if osCAs, err = pki.ParseBundle(cert.OSCA()); err != nil {
		return nil, nil, fmt.Errorf("the OS CA: %w", err)
	}
	trusted := []string{share.CA.Certificate}
	if share.Accepted != nil {
		trusted = append(trusted, share.Accepted.CA...)
	}
	if kubernetesCAs, err = pki.ParseBundle(pki.Bundle(trusted...)); err != nil {
		return nil, nil, fmt.Errorf("the Kubernetes CA: %w", err)
	}
	return osCAs, kubernetesCAs, nil
}

// staleAt names, as chalkctl rotate does, the CAs made before a node was revoked at that its
// certificates may chain to. chalkd verifies a node against the OS CAs alone, so a node CA any
// of them signed, rotated or not, still vouches for it; the kubelet's certificates chain to the
// Kubernetes CAs. At the zero time, an unknown one, every CA is stale.
func staleAt(cluster string, osCAs, kubernetesCAs []*x509.Certificate, at time.Time) []string {
	var stale []string
	if madeBefore(osCAs, at) {
		stale = append(stale, clustersecrets.TargetOSCA)
	}
	if madeBefore(kubernetesCAs, at) {
		stale = append(stale, k8s.CAsTarget(cluster))
	}
	return stale
}

// staleCAs is staleAt for the CAs the node trusts.
func (p *Plugin) staleCAs(share kpki.Secrets, at time.Time) ([]string, error) {
	osCAs, kubernetesCAs, err := p.trustedCAs(share)
	if err != nil {
		return nil, err
	}
	return staleAt(p.fleetCluster(), osCAs, kubernetesCAs, at), nil
}

// madeBefore reports whether any of the CAs was made no later than at; every CA was when at is
// unknown, the zero time.
func madeBefore(cas []*x509.Certificate, at time.Time) bool {
	if at.IsZero() {
		return len(cas) > 0
	}
	for _, ca := range cas {
		if !pki.IssuedAt(ca).After(at) {
			return true
		}
	}
	return false
}

// staleWarning says what unrevoking a node revoked at means while the stale CAs are trusted.
func staleWarning(name string, at time.Time, stale []string) string {
	var cas []string
	for _, ca := range stale {
		described := "the Kubernetes CA"
		if ca == clustersecrets.TargetOSCA {
			described = "the OS CA"
		}
		cas = append(cas, fmt.Sprintf("%s (chalkctl rotate %s)", described, ca))
	}
	when := "at an unknown time"
	if !at.IsZero() {
		when = "at " + at.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("%s was revoked %s, but %s may predate the revocation: the old node's certificates would work again until they expire",
		name, when, strings.Join(cas, " and "))
}

// fleetCluster is the node's cluster of the fleet, as the node CAs it trusts name it; empty while
// it trusts none.
func (p *Plugin) fleetCluster() string {
	if cert := p.node.NodeCertificate(); cert != nil {
		for _, ca := range cert.NodeCAs() {
			if c := pki.NodeCACluster(ca); c != "" {
				return c
			}
		}
	}
	return ""
}
