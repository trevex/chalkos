package chalkd

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"strconv"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/reason"
)

// errNoIssuer is why a node that holds no node issuer, on an image that names no node to renew
// through, renews its certificate no more than chalkctl node renew does.
var errNoIssuer = errors.New("the node holds no node issuer and its image names no node to renew through; run chalkctl node renew")

// IssueNodeCertificate signs a node certificate for a calling node with the node issuer this node
// holds, for the names of the caller's own certificate.
func (s *Server) IssueNodeCertificate(ctx context.Context, req *nodev1.IssueNodeCertificateRequest) (*nodev1.IssueNodeCertificateResponse, error) {
	peer := rpc.Peer(ctx)
	if peer == nil {
		return nil, rpc.Errorf(connect.CodePermissionDenied, "IssueNodeCertificate signs for a calling node alone")
	}
	chain, err := s.issueFor(pki.NamesOf(peer), req.CertificateRequest, time.Now())
	if err != nil {
		return nil, err
	}
	log.Printf("issued a node certificate for %s", peer.Subject.CommonName)
	return &nodev1.IssueNodeCertificateResponse{CertificateChain: chain}, nil
}

// heldNodeIssuer is the node issuer this node holds with its key among its materials, when it is
// the one its trust issues with; false without one.
func (s *Server) heldNodeIssuer() (pki.CertKey, bool, error) {
	if s.Certificate == nil {
		return pki.CertKey{}, false, nil
	}
	f, err := materials.Read(materialsDir(s.Paths.StateDir), materials.NodeIssuer)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return pki.CertKey{}, false, nil
	case err != nil:
		return pki.CertKey{}, false, err
	case len(f.Key) == 0:
		return pki.CertKey{}, false, nil
	}
	held, err := pki.ParseCertificate(f.Cert)
	if err != nil {
		return pki.CertKey{}, false, fmt.Errorf("the node issuer the node holds: %w", err)
	}
	cas := s.Certificate.NodeIssuers()
	if len(cas) == 0 || !bytes.Equal(cas[0].RawSubjectPublicKeyInfo, held.RawSubjectPublicKeyInfo) {
		return pki.CertKey{}, false, nil
	}
	return pki.CertKey{Certificate: string(f.Cert), Key: string(f.Key)}, true, nil
}

// issueFor signs a node certificate for names to the key of the PKCS #10 request, with the node
// issuer this node holds, when its trust issues for the names' common name at now.
func (s *Server) issueFor(names pki.NodeNames, request []byte, now time.Time) (string, error) {
	nodeIssuer, ok, err := s.heldNodeIssuer()
	if err != nil {
		return "", err
	}
	if !ok {
		return "", rpc.Reasonf(connect.CodeFailedPrecondition, reason.NotAnIssuer, "%s holds no node issuer its trust issues with; ask a node that does", s.NodeName())
	}
	if err := s.Certificate.Issuable(names.CommonName, now); err != nil {
		return "", rpc.Reasonf(connect.CodePermissionDenied, reason.NotIssuable, "%w", err)
	}
	csr, err := x509.ParseCertificateRequest(request)
	if err != nil {
		return "", rpc.Reasonf(connect.CodeInvalidArgument, reason.BadCertificateRequest, "parse the certificate request: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return "", rpc.Reasonf(connect.CodeInvalidArgument, reason.BadCertificateRequest, "the certificate request is not signed with its key: %w", err)
	}
	pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return "", rpc.Reasonf(connect.CodeInvalidArgument, reason.BadCertificateRequest, "the certificate request's key is not ECDSA P-256")
	}
	chain, err := pki.SignNode(nodeIssuer, names, pub, now)
	if err != nil {
		return "", fmt.Errorf("issue the node certificate: %w", err)
	}
	return chain, nil
}

// IssueOwn obtains a renewed certificate for this node's key request: from the node issuer it
// holds, or else from the node at the endpoint its image names to renew through.
func (s *Server) IssueOwn(ctx context.Context, request []byte) (string, error) {
	_, held, err := s.heldNodeIssuer()
	if err != nil {
		return "", err
	}
	leaf := s.Certificate.Current().Leaf
	if held {
		// No peer's certificate passes the authorizer's revocation check here, so the node checks
		// its own: one its trust revokes renews itself no more than another node does.
		if err := s.Certificate.CheckRevoked(leaf); err != nil {
			return "", rpc.Reasonf(connect.CodePermissionDenied, reason.NotIssuable, "%s's certificate is refused: %w", leaf.Subject.CommonName, err)
		}
		return s.issueFor(pki.NamesOf(leaf), request, time.Now())
	}
	addrs, err := s.renewalAddresses()
	if err != nil {
		return "", err
	}
	var errs []error
	for _, addr := range addrs {
		chain, err := s.issueThrough(ctx, addr, request)
		if err == nil {
			return chain, nil
		}
		errs = append(errs, err)
	}
	return "", errors.Join(errs...)
}

// renewalAddresses are where this node asks for a renewed certificate: chalkd at each address of
// the Endpoint its image's renewVia names in the running config, at the Endpoint's port of
// renewVia's port name, or chalkd's own port without one. Never a host name, so a renewal needs
// no DNS.
func (s *Server) renewalAddresses() ([]string, error) {
	via := s.Loader.Contract.NodeCertificate.RenewVia
	if via == nil {
		return nil, errNoIssuer
	}
	_, running, found, err := s.runningSlot()
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("the node runs no config, which names the Endpoint to renew through")
	}
	docs := config.Redact(running.Documents)
	name, err := via.Endpoint(docs, s.NodeName())
	if err != nil {
		return nil, err
	}
	e, err := config.Documents(running.Documents).Endpoint(name)
	if err != nil {
		return nil, fmt.Errorf("renew through the Endpoint %s: %w", name, err)
	}
	port := client.Port
	if p, ok := e.Port(via.Port); ok {
		port = strconv.Itoa(int(p))
	}
	var addrs []string
	for _, a := range e.Addresses {
		addrs = append(addrs, net.JoinHostPort(a.Unmap().String(), port))
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("the Endpoint %s has no addresses to renew through", name)
	}
	return addrs, nil
}

// issueThrough asks the chalkd at addr for a node certificate, authenticating with this node's
// current one. The peer must present a certificate of a node issuer of this node's own cluster; any
// node of it is accepted, since the endpoint may be a VIP or a name no node certificate carries.
// renewNodeCertificate checks what the peer answers as it checks any delivered certificate.
func (s *Server) issueThrough(ctx context.Context, addr string, request []byte) (string, error) {
	cert := s.Certificate
	roots, err := pki.BundlePool(cert.ClusterCA())
	if err != nil {
		return "", fmt.Errorf("the node's cluster CA: %w", err)
	}
	conn, err := client.Dial(addr, client.Options{Verify: client.NodeOfCluster(roots, cert.NodeIssuers()), GetClientCertificate: cert.GetClientCertificate})
	if err != nil {
		return "", err
	}
	// Renewals are months apart: nothing is kept open in between.
	defer conn.Close()
	resp, err := conn.IssueNodeCertificate(ctx, &nodev1.IssueNodeCertificateRequest{CertificateRequest: request})
	if err != nil {
		return "", fmt.Errorf("%s: %w", addr, err)
	}
	return resp.CertificateChain, nil
}

// Renews reports whether this node can renew its own certificate: its image shares the node issuer
// with its key to some of a cluster's nodes, or names a node to renew through.
func (s *Server) Renews() (bool, error) {
	if s.Loader.Contract.NodeCertificate.RenewVia != nil {
		return true, nil
	}
	if s.Loader.Contract.Secrets == nil {
		return false, nil
	}
	d, err := materials.Decode(s.Loader.Contract.Secrets)
	if err != nil {
		return false, err
	}
	return d.SharesKey(materials.NodeIssuer), nil
}
