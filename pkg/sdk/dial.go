package sdk

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"sync"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// ErrInstalled is the error of DialMaintenance at a node that runs in normal mode: it is
// installed already.
var ErrInstalled = errors.New("the node is installed already")

// ErrBootstrapRefused is the error of a node in maintenance mode whose image carries a Bootstrap
// CA that issued none of the client certificates. The error names the CAs the node asks for.
var ErrBootstrapRefused = errors.New("the node accepts installers of another Bootstrap CA")

// Trust says how a connection verifies the node. It must name exactly one of Fingerprint,
// Insecure and ClusterCAs; IgnoreValidity and Name apply only together with ClusterCAs.
type Trust struct {
	// Fingerprint pins the node's certificate, as a node in maintenance mode presents it.
	Fingerprint string
	// Insecure accepts any certificate; Conn.Fingerprint reports the one the node presented.
	Insecure bool
	// ClusterCAs verify an installed node's certificate.
	ClusterCAs *x509.CertPool
	// Name is the node name the certificate must be valid for when ClusterCAs verify it.
	Name string
	// IgnoreValidity accepts an expired node certificate, as a renewal needs.
	IgnoreValidity bool
	// NodeIssuers, with ClusterCAs, are the node issuers of Cluster, the cluster the node belongs
	// to: one of them must issue its certificate, as the cluster CA of each cluster signs its own.
	// Empty accepts a node of any cluster.
	NodeIssuers []*x509.Certificate
	Cluster     string
	// Source says where the address came from, for errors that name it; it serves a client that
	// names its own inputs in errors, such as chalkctl and its flags. Empty names none.
	Source string
	// Untrusted, when set, replaces the error of a call whose TLS handshake failed for want of
	// trust in either direction, as client.Options.Untrusted does. It serves a client that
	// rewrites such errors into its own advice, such as chalkctl; nil keeps the client's errors.
	Untrusted func(err error, refused bool) error
	// ClientCertificates are what the client presents, in its order of preference: to a node that
	// names the CAs it accepts, as one in maintenance mode on an image with a Bootstrap CA does,
	// the first that one of them issued; to any other node, or when none was, the last. A caller
	// puts its bootstrap clients first and the cluster's admin certificate last.
	ClientCertificates []tls.Certificate
	// Presented, when set, is called with the index in ClientCertificates of the certificate
	// presented to a node that names the CAs it accepts, when one of them issued it, as a caller
	// that says which bootstrap client it used needs. It is called during each TLS handshake, from
	// the connection's goroutine.
	Presented func(i int)
}

// verifier builds the Verifier t names, after refusing an ambiguous trust: exactly one of
// Fingerprint, Insecure and ClusterCAs, and IgnoreValidity or Name only together with ClusterCAs.
func (t Trust) verifier() (client.Verifier, error) {
	named := 0
	for _, is := range [...]bool{t.Fingerprint != "", t.Insecure, t.ClusterCAs != nil} {
		if is {
			named++
		}
	}
	switch {
	case named == 0:
		return nil, errors.New("the trust names no fingerprint, cluster CAs or insecure")
	case named > 1:
		return nil, errors.New("the trust names more than one of a fingerprint, cluster CAs and insecure")
	case t.ClusterCAs == nil && (t.IgnoreValidity || t.Name != "" || len(t.NodeIssuers) > 0):
		return nil, errors.New("the trust names IgnoreValidity, a name or node issuers without cluster CAs")
	}
	switch {
	case len(t.NodeIssuers) > 0:
		return client.ByCAOfCluster(t.ClusterCAs, t.Name, t.Cluster, t.NodeIssuers, t.IgnoreValidity), nil
	case t.Fingerprint != "":
		return client.ByFingerprint(t.Fingerprint), nil
	case t.Insecure:
		return client.AnyCertificate(), nil
	case t.IgnoreValidity:
		return client.ByCAIgnoringValidity(t.ClusterCAs, t.Name), nil
	default:
		return client.ByCA(t.ClusterCAs, t.Name), nil
	}
}

// Dial connects to the node at addr, verified as t says, presenting cert or one of
// t.ClientCertificates, not both; neither presents none.
func Dial(addr string, t Trust, cert *tls.Certificate) (*client.Conn, error) {
	return dial(addr, t, cert, newPicker(t))
}

// dial is Dial with p picking among t.ClientCertificates.
func dial(addr string, t Trust, cert *tls.Certificate, p *picker) (*client.Conn, error) {
	v, err := t.verifier()
	if err != nil {
		return nil, err
	}
	o := client.Options{Verify: v, Certificate: cert, Source: t.Source, Untrusted: t.Untrusted}
	if len(t.ClientCertificates) > 0 {
		if cert != nil {
			return nil, errors.New("pass a client certificate or the trust's ClientCertificates, not both")
		}
		o.GetClientCertificate = p.get
	}
	return client.Dial(addr, o)
}

// picker picks the client certificate to present among those offered, reports it to presented,
// and records what it presented last and the CAs the node asked for then.
type picker struct {
	offered   []tls.Certificate
	presented func(int)
	mu        sync.Mutex
	sent      *tls.Certificate
	asked     [][]byte
}

func newPicker(t Trust) *picker {
	return &picker{offered: t.ClientCertificates, presented: t.Presented}
}

// get presents the first certificate offered that a CA the node names issued, else the last.
func (p *picker) get(cri *tls.CertificateRequestInfo) (*tls.Certificate, error) {
	pick := &p.offered[len(p.offered)-1]
	if len(cri.AcceptableCAs) > 0 {
		for i := range p.offered {
			if cri.SupportsCertificate(&p.offered[i]) == nil {
				pick = &p.offered[i]
				if p.presented != nil {
					p.presented(i)
				}
				break
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent, p.asked = pick, cri.AcceptableCAs
	return pick, nil
}

// last is the certificate presented last and the CAs the node asked for then; nil when none was.
func (p *picker) last() (*tls.Certificate, [][]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent, p.asked
}

// DialMaintenance connects to a node in maintenance mode at addr, presenting one of
// t.ClientCertificates, verified by t.Fingerprint or t.Insecure (exactly one; t must name no
// cluster CA or Untrusted, since ErrBootstrapRefused already explains a refusal there) and, for
// errors, t.Source. With t.Insecure it trusts the node on first use: it reads the fingerprint over
// an unverified connection and dials again pinned to it, so what follows goes to that certificate
// alone. It returns the connection, the node's Info and its certificate's fingerprint, which a
// caller such as a Cluster API provider records. A node in normal mode that answers fails with
// ErrInstalled, with the connection closed but its Info and fingerprint still returned, so a caller
// can act on what the node answered, such as a warning of its release, before saying it is
// installed. A node pinned by t.Fingerprint, the fingerprint of its certificate in maintenance
// mode, presents its node certificate once it is installed and fails with the client's fingerprint
// error instead, not ErrInstalled; DialInstalled reaches it then. A node whose image refuses the
// certificate presented fails with ErrBootstrapRefused and no Info. Info's MaintenanceGate says
// whom the node accepts.
func DialMaintenance(ctx context.Context, addr string, t Trust) (*client.Conn, *nodev1.InfoResponse, string, error) {
	switch {
	case t.ClusterCAs != nil || t.Name != "" || t.IgnoreValidity:
		return nil, nil, "", errors.New("a node in maintenance mode is verified by its certificate's fingerprint or insecurely, never by a cluster CA")
	case t.Untrusted != nil:
		return nil, nil, "", errors.New("a node in maintenance mode names no Untrusted; ErrBootstrapRefused explains refusals there")
	case t.Fingerprint != "" && t.Insecure:
		return nil, nil, "", errors.New("the trust names both a fingerprint and insecure")
	case t.Fingerprint == "" && !t.Insecure:
		return nil, nil, "", errors.New("the trust names neither a fingerprint nor insecure")
	}
	fingerprint := t.Fingerprint
	p := newPicker(t)
	if t.Insecure {
		probe, err := dial(addr, Trust{Insecure: true, Source: t.Source, ClientCertificates: t.ClientCertificates}, nil, p)
		if err != nil {
			return nil, nil, "", err
		}
		_, err = probe.Info(ctx, &nodev1.InfoRequest{})
		fingerprint = probe.Fingerprint()
		probe.Close()
		if err != nil {
			return nil, nil, "", maintenanceError(ctx, addr, p, err)
		}
	}
	conn, err := dial(addr, Trust{Fingerprint: fingerprint, Source: t.Source, ClientCertificates: t.ClientCertificates}, nil, p)
	if err != nil {
		return nil, nil, fingerprint, err
	}
	info, err := conn.Info(ctx, &nodev1.InfoRequest{})
	if err != nil {
		conn.Close()
		return nil, nil, fingerprint, maintenanceError(ctx, addr, p, err)
	}
	if info.Mode != nodev1.Mode_MODE_MAINTENANCE {
		conn.Close()
		return nil, info, fingerprint, ErrInstalled
	}
	return conn, info, fingerprint, nil
}

// maintenanceError maps the error of a call to a node in maintenance mode to ErrBootstrapRefused,
// naming the CAs the node asked for, when the node's image refused the certificate p presented
// for an unknown issuer, and returns it as is otherwise: in particular, it never maps to
// ErrBootstrapRefused without a certificate to have been refused.
func maintenanceError(ctx context.Context, addr string, p *picker, err error) error {
	sent, asked := p.last()
	if sent == nil || !client.RefusesCertificate(ctx, err, addr, sent) {
		return err
	}
	if len(asked) == 0 {
		return fmt.Errorf("%w: %w", ErrBootstrapRefused, err)
	}
	return fmt.Errorf("%w: it accepts installers of %s alone, and none of the client certificates comes from it: %w", ErrBootstrapRefused, describeAcceptableCAs(asked), err)
}

// ErrNotInstalled is the error of DialInstalled at a node that runs in maintenance mode: it is
// not installed yet, or the image it installed boots in maintenance mode until the install ends.
var ErrNotInstalled = errors.New("the node is not installed: it runs in maintenance mode")

// ErrOtherNode is the error of DialInstalled at a node installed under another name than the one
// dialled.
var ErrOtherNode = errors.New("the node is installed under another name")

// DialInstalled connects to the installed node called name of the cluster of s at addr, verified
// by the cluster CAs s trusts, those that issue and those accepted during a rotation, and by the
// cluster's node issuers, and presenting cert. It returns
// the connection and the node's Info, whose RootHash names the image the node runs. A node whose
// certificate the cluster CAs issued for another node, or whose Info names another node, fails with
// ErrOtherNode. A node whose certificate the cluster CAs did not issue fails with the client's
// verification error, unless it says over an unverified connection that it runs in maintenance
// mode: then the error wraps ErrNotInstalled and the verification error. That answer is not
// authenticated; a caller that acts on it continues with DialMaintenance, which pins the node's
// fingerprint. No error returns a connection or Info. A node that fell back to the image it
// booted from, because the first boot of an image it installed was never found healthy, answers
// in normal mode with the RootHash of that other image.
func DialInstalled(ctx context.Context, addr string, s clustersecrets.Secrets, name string, cert *tls.Certificate) (*client.Conn, *nodev1.InfoResponse, error) {
	t, err := TrustOf(s)
	if err != nil {
		return nil, nil, err
	}
	t.Name = name
	conn, err := Dial(addr, t, cert)
	if err != nil {
		return nil, nil, err
	}
	info, err := conn.Info(ctx, &nodev1.InfoRequest{})
	if err != nil {
		conn.Close()
		return nil, nil, installedError(ctx, addr, name, cert, err)
	}
	switch {
	case info.Mode != nodev1.Mode_MODE_NORMAL:
		conn.Close()
		return nil, nil, fmt.Errorf("%s: %w", addr, ErrNotInstalled)
	case info.NodeName != name:
		conn.Close()
		return nil, nil, fmt.Errorf("%w: the node at %s is %s, not %s", ErrOtherNode, addr, info.NodeName, name)
	}
	return conn, info, nil
}

// TrustOf is the trust of the secrets in the installed nodes of their cluster: the cluster CAs and
// the node issuers, the one that issues and the one accepted while it rotates.
func TrustOf(s clustersecrets.Secrets) (Trust, error) {
	pool, err := pki.BundlePool(s.CABundle())
	if err != nil {
		return Trust{}, fmt.Errorf("the secrets' cluster CAs: %w", err)
	}
	bundle, err := s.NodeIssuerBundle()
	if err != nil {
		return Trust{}, err
	}
	nodeIssuers, err := pki.ParseBundle(bundle)
	if err != nil {
		return Trust{}, fmt.Errorf("the node issuer of cluster %s: %w", s.Cluster, err)
	}
	return Trust{ClusterCAs: pool, NodeIssuers: nodeIssuers, Cluster: s.Cluster}, nil
}

// TrustBundleOf is the trust bundle the secrets give a node of their cluster: the cluster CAs, the
// cluster and its node issuers, the trust generation, the cluster's signed lists and, during a
// rotation of the cluster CA, the new one's cross certificate.
func TrustBundleOf(s clustersecrets.Secrets) (*nodev1.TrustBundle, error) {
	bundle, err := s.NodeIssuerBundle()
	if err != nil {
		return nil, err
	}
	return &nodev1.TrustBundle{
		ClusterCa:   []byte(s.CABundle()),
		Cluster:     s.Cluster,
		NodeIssuer:  []byte(bundle),
		Generation:  s.TrustGeneration,
		Revocations: signedList(s.Revocations),
		Retired:     signedList(s.Retired),
		CrossSigned: []byte(s.CrossSigned()),
	}, nil
}

func signedList(l clustersecrets.SignedList) *nodev1.SignedList {
	return &nodev1.SignedList{Version: l.Version, List: l.List, Signature: l.Signature}
}

// installedError maps the error of an Info call to a node DialInstalled verified by the cluster
// CAs. A certificate not valid for name chained to the cluster CAs, as the client checks the chain
// first, so the node is another node of the cluster: ErrOtherNode. When the cluster CAs did not
// issue the certificate, it asks the node without verifying it, and a node that says it runs in
// maintenance mode is ErrNotInstalled. It returns err as is otherwise.
func installedError(ctx context.Context, addr, name string, cert *tls.Certificate, err error) error {
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return fmt.Errorf("%w: the node at %s has no certificate for %s: %w", ErrOtherNode, addr, name, err)
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); !ok {
		return err
	}
	probe, perr := Dial(addr, Trust{Insecure: true}, cert)
	if perr != nil {
		return err
	}
	defer probe.Close()
	if info, perr := probe.Info(ctx, &nodev1.InfoRequest{}); perr == nil && info.Mode == nodev1.Mode_MODE_MAINTENANCE {
		return fmt.Errorf("%s: %w: %w", addr, ErrNotInstalled, err)
	}
	return err
}
