package kubernetes

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/client"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	"github.com/trevex/chalkos/pkg/pki"
)

var _ flavor.Issuer = (*Plugin)(nil)

// issueFor issues a node certificate of the node's node CA for names, the names of the asking
// node's current certificate, to the key of a PKCS #10 request: on a control plane alone, and
// only for a name the node's trust lets it issue at now.
func (p *Plugin) issueFor(names pki.NodeNames, request []byte, now time.Time) (string, error) {
	nodeCA, err := p.k.nodeCA()
	if err != nil {
		return "", err
	}
	cert := p.node.NodeCertificate()
	if cert == nil {
		return "", rpc.Errorf(connect.CodeFailedPrecondition, "the node holds no node certificate, whose trust says which names are issued")
	}
	if err := cert.Issuable(names.CommonName, now); err != nil {
		return "", rpc.Reasonf(connect.CodePermissionDenied, k8s.ReasonNotIssuable, "%w", err)
	}
	return signRequest(nodeCA, names, request, now)
}

// nodeCA returns the node CA of a control-plane node's materials; only control planes hold it.
func (k *side) nodeCA() (pki.CertKey, error) {
	notControlPlane := rpc.Reasonf(connect.CodeFailedPrecondition, k8s.ReasonNotAControlPlane, "the node is not a control plane; control-plane nodes renew node certificates")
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
		return pki.CertKey{}, rpc.Reasonf(connect.CodeFailedPrecondition, k8s.ReasonNotAControlPlane, "the node left etcd and signs no node certificates; reinstall it to join the cluster again")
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
		return "", rpc.Reasonf(connect.CodeInvalidArgument, k8s.ReasonBadCertificateRequest, "parse the certificate request: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return "", rpc.Reasonf(connect.CodeInvalidArgument, k8s.ReasonBadCertificateRequest, "the certificate request is not signed with its key: %w", err)
	}
	pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return "", rpc.Reasonf(connect.CodeInvalidArgument, k8s.ReasonBadCertificateRequest, "the certificate request's key is not ECDSA P-256")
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
		// No peer's certificate passes chalkd's revocation check here, so the control plane checks
		// its own: one its trust revokes or retires renews itself no more than another node does.
		cert := p.node.NodeCertificate()
		if cert == nil {
			return "", rpc.Errorf(connect.CodeFailedPrecondition, "the node holds no node certificate to renew")
		}
		leaf := cert.Current().Leaf
		if err := cert.CheckRevoked(leaf); err != nil {
			return "", rpc.Reasonf(connect.CodePermissionDenied, k8s.ReasonNotIssuable, "%s's certificate is revoked: %w", leaf.Subject.CommonName, err)
		}
		return p.issueFor(pki.NamesOf(leaf), request, time.Now())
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
// the node's own cluster, for a node certificate through its hook issue-node-certificate,
// authenticating with the current one. Any node of the cluster is accepted: the endpoint may be a
// VIP or a name no node certificate carries. Whatever the peer returns is checked like a
// delivered certificate before it is used.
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
	args, err := structpb.NewStruct(map[string]any{"certificateRequest": base64.StdEncoding.EncodeToString(request)})
	if err != nil {
		return "", err
	}
	resp, err := hookv1connect.NewHookServiceClient(conn.RPC()).Run(ctx, &hookv1.RunRequest{Hook: IssueNodeCertificateHook, Args: args})
	if err != nil {
		return "", fmt.Errorf("the control plane at %s: %w", addr, err)
	}
	if resp.Result != hookv1.RunResponse_RESULT_OK {
		why := resp.Message
		if r := resp.Reason; r != nil {
			why = r.Domain + "/" + r.Reason + ": " + why
		}
		return "", fmt.Errorf("the control plane at %s did not issue a node certificate: %s", addr, why)
	}
	chain, _ := resp.Facts.GetFields()["certificateChain"].GetKind().(*structpb.Value_StringValue)
	if chain == nil {
		return "", fmt.Errorf("the control plane at %s answered without a certificate chain", addr)
	}
	return chain.StringValue, nil
}
