package kubernetes

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	"connectrpc.com/connect/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/api/kubernetes/v1/kubernetesv1connect"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/client"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	"github.com/trevex/chalkos/pkg/pki"
)

var _ flavor.Issuer = (*Plugin)(nil)

func (p *Plugin) RenewNodeCertificate(ctx context.Context, req *kubernetesv1.RenewNodeCertificateRequest) (*kubernetesv1.RenewNodeCertificateResponse, error) {
	peer := rpc.Peer(ctx)
	if peer == nil {
		return nil, rpc.Errorf(connect.CodeUnauthenticated, "renewing a node certificate needs the node's current one")
	}
	nodeCA, err := p.k.nodeCA()
	if err != nil {
		return nil, err
	}
	names := pki.NamesOf(peer)
	if err := p.k.notRevoked(ctx, names.CommonName); err != nil {
		return nil, err
	}
	chain, err := signRequest(nodeCA, names, req.CertificateRequest, time.Now())
	if err != nil {
		return nil, err
	}
	log.Printf("issued node %s a new node certificate", peer.Subject.CommonName)
	return &kubernetesv1.RenewNodeCertificateResponse{CertificateChain: []byte(chain)}, nil
}

// nodeCA returns the node CA of a control-plane node's materials; only control planes hold it.
func (k *side) nodeCA() (pki.CertKey, error) {
	notControlPlane := rpc.Errorf(connect.CodeFailedPrecondition, "the node is not a control plane; control-plane nodes renew node certificates")
	c, err := k.cluster()
	if err != nil {
		return pki.CertKey{}, err
	}
	if c.Kind != k8s.KindControlPlane {
		return pki.CertKey{}, notControlPlane
	}
	// A node that left etcd is no control plane of the cluster any more, though its materials still
	// holds the node CA until it is reinstalled.
	if m, _, err := k.state.ReadMembership(); err != nil {
		return pki.CertKey{}, err
	} else if m == knode.MembershipLeft {
		return pki.CertKey{}, rpc.Errorf(connect.CodeFailedPrecondition, "the node left etcd and signs no node certificates; reinstall it to join the cluster again")
	}
	share, err := k.state.ReadSecrets()
	if err != nil {
		return pki.CertKey{}, rpc.Errorf(connect.CodeFailedPrecondition, "%w", err)
	}
	if share.NodeCA == nil {
		return pki.CertKey{}, rpc.Errorf(connect.CodeFailedPrecondition, "the node's share holds no node CA")
	}
	return *share.NodeCA, nil
}

// signRequest issues a node certificate for the key of a PKCS #10 request, for the names given:
// the request's own names are ignored, so a node renews exactly the names it was issued.
func signRequest(nodeCA pki.CertKey, names pki.NodeNames, request []byte, now time.Time) (string, error) {
	csr, err := x509.ParseCertificateRequest(request)
	if err != nil {
		return "", rpc.Errorf(connect.CodeInvalidArgument, "parse the certificate request: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return "", rpc.Errorf(connect.CodeInvalidArgument, "the certificate request is not signed with its key: %w", err)
	}
	pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return "", rpc.Errorf(connect.CodeInvalidArgument, "the certificate request's key is not ECDSA P-256")
	}
	chain, err := pki.SignNode(nodeCA, names, pub, now)
	if err != nil {
		return "", fmt.Errorf("issue the node certificate: %w", err)
	}
	return chain, nil
}

// IssueNodeCertificate obtains a node certificate for the certificate request: from the node's own
// node CA on a control plane, from the control plane at the cluster's endpoint on a worker.
func (p *Plugin) IssueNodeCertificate(ctx context.Context, request []byte) (string, error) {
	c, err := p.k.cluster()
	if err != nil {
		return "", err
	}
	if c.Kind == k8s.KindControlPlane {
		nodeCA, err := p.k.nodeCA()
		if err != nil {
			return "", err
		}
		// A control plane removed from etcd without leaving it still holds the node CA; once it
		// is revoked, it renews its own certificate no more than another node's.
		names := pki.NamesOf(p.node.NodeCertificate().Current().Leaf)
		if err := p.k.notRevoked(ctx, names.CommonName); err != nil {
			return "", err
		}
		return signRequest(nodeCA, names, request, time.Now())
	}
	return RenewThrough(ctx, p.node.NodeCertificate(), renewalAddress(c), request)
}

// renewalAddress is where a worker renews its node certificate: chalkd at the first address of
// the cluster's endpoint, never its host name, so renewal does not depend on DNS, on the
// endpoint's chalkd port, or chalkd's own when the endpoint declares none.
func renewalAddress(c k8s.Cluster) string {
	port := client.Port
	if c.EndpointChalkdPort != 0 {
		port = strconv.Itoa(int(c.EndpointChalkdPort))
	}
	return net.JoinHostPort(c.EndpointAddresses[0].Unmap().String(), port)
}

// RenewThrough asks the chalkd at addr, which must present a node certificate from a node CA of
// the node's own cluster, for a node certificate, authenticating with the current one. Any node
// of the cluster is accepted: the endpoint may be a VIP or a name no node certificate carries.
// Whatever the peer returns is checked like a delivered certificate before it is used.
func RenewThrough(ctx context.Context, cert flavor.Certificate, addr string, request []byte) (string, error) {
	roots, err := pki.BundlePool(cert.OSCA())
	if err != nil {
		return "", fmt.Errorf("the node's OS CA: %w", err)
	}
	conn, err := client.Dial(addr, client.Options{Verify: client.NodeOfCluster(roots, cert.NodeCAs()), GetClientCertificate: cert.GetClientCertificate})
	if err != nil {
		return "", err
	}
	// Renewals are hours apart: nothing is kept open in between.
	defer conn.Close()
	k := kubernetesv1connect.NewKubernetesServiceClient(conn.RPC())
	resp, err := k.RenewNodeCertificate(ctx, &kubernetesv1.RenewNodeCertificateRequest{CertificateRequest: request})
	if err != nil {
		return "", fmt.Errorf("the control plane at %s: %w", addr, err)
	}
	return string(resp.CertificateChain), nil
}
