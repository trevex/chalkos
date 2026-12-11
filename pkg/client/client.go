// Package client connects to chalkd. It verifies a node in maintenance mode by its certificate's
// fingerprint and an installed node by the cluster CA, and presents a client certificate when it
// has one.
package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Port is where chalkd listens.
const Port = "50000"

// Options say how to verify the node and how to authenticate to it.
type Options struct {
	// Verify checks the node's certificate. Whichever it is, Conn.Fingerprint reports the
	// certificate the node presented.
	Verify Verifier
	// Certificate is presented to the node; nil presents none. GetClientCertificate, when set,
	// replaces it.
	Certificate          *tls.Certificate
	GetClientCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
	// Source says where the address came from, such as --address; an error reaching it names it.
	Source string
	// Untrusted, when set, replaces the error of a call whose TLS handshake failed for want of
	// trust in either direction; refused tells whether the node refused Certificate.
	Untrusted func(err error, refused bool) error
}

// Conn is a client of one node.
type Conn struct {
	nodev1connect.NodeServiceClient
	transport   *http.Transport
	mu          sync.Mutex
	fingerprint string
	// peer is the chain the node presented, its certificate first, once the handshake completed.
	peer []*x509.Certificate
	// conns are the open connections, which Close ends.
	conns map[*trackedConn]struct{}
	// closed is set by Close: a dial still under way then gets a connection nothing would end.
	closed bool
	// netDial connects to the node; tests replace it.
	netDial func(ctx context.Context, network, addr string) (net.Conn, error)
	// source says where the address came from.
	source string
	// rpc reaches the node's services.
	rpc *connect.Client
	// endpoint is the node's address, which a call that ran out of time names.
	endpoint string
	// callTimeout bounds a unary call whose context has no deadline; 0 leaves it unbounded.
	callTimeout time.Duration
	// fence is the fence of a call whose context carries none, as SetFence sets it; mu guards it.
	fence *Fence
	// pinned, as PinPeer sets it, is the only certificate a later handshake accepts; mu guards it.
	pinned *x509.Certificate
}

// errClosed is what calls after Close fail with.
var errClosed = errors.New("the client of the node is closed")

// Close ends every connection to the node and fails later calls. It also ends a connection that a
// timed-out call left waiting on HTTP/2's ping, and one whose dial completes later.
func (c *Conn) Close() {
	c.mu.Lock()
	conns := c.conns
	c.conns, c.closed = nil, true
	c.mu.Unlock()
	// A client of a handler in this process has no transport of its own.
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
	for conn := range conns {
		conn.Close()
	}
}

// dial connects to the node and keeps the connection for Close.
func (c *Conn) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, errClosed
	}
	conn, err := c.netDial(ctx, network, addr)
	if err != nil {
		if c.source != "" {
			err = fmt.Errorf("reach %s (from %s): %w", addr, c.source, err)
		}
		return nil, Unsent(err)
	}
	t := &trackedConn{Conn: conn, owner: c}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		conn.Close()
		return nil, errClosed
	}
	if c.conns == nil {
		c.conns = map[*trackedConn]struct{}{}
	}
	c.conns[t] = struct{}{}
	return t, nil
}

// trackedConn is a connection of a Conn, which forgets it once it is closed.
type trackedConn struct {
	net.Conn
	owner *Conn
}

func (t *trackedConn) Close() error {
	t.owner.mu.Lock()
	delete(t.owner.conns, t)
	t.owner.mu.Unlock()
	return t.Conn.Close()
}

// Fingerprint returns the fingerprint of the certificate the node presented, once connected.
func (c *Conn) Fingerprint() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fingerprint
}

// PeerCertificates returns the chain the node presented, its certificate first, once a TLS
// handshake with the node completed. It is nil after a handshake that failed, even though the node
// presented a chain: only a chain that passed verification, from a node that proved it holds the
// certificate's key, tells anything about the node.
func (c *Conn) PeerCertificates() []*x509.Certificate {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peer
}

// PinPeer has every later TLS handshake of c refuse a node that presents another certificate
// than leaf, besides what its Verifier checks, so that no request reaches it, also when a call
// connects anew. It ends the connections made before, which were not held to leaf, so it is called
// between calls. A client without TLS, as of a socket or a handler in this process, cannot pin and
// returns an error.
func (c *Conn) PinPeer(leaf *x509.Certificate) error {
	if c.transport == nil || c.transport.TLSClientConfig == nil {
		return errors.New("the client of the node has no TLS connection to pin the node's certificate on")
	}
	c.mu.Lock()
	c.pinned = leaf
	conns := c.conns
	c.conns = nil
	c.mu.Unlock()
	c.transport.CloseIdleConnections()
	for conn := range conns {
		conn.Close()
	}
	return nil
}

// Dial prepares a client of the node at endpoint, host or host:port; the port defaults to
// chalkd's. The TLS handshake happens with the first call, before any request is sent.
func Dial(endpoint string, o Options) (*Conn, error) {
	if o.Verify == nil {
		return nil, errors.New("no way to verify the node is given")
	}
	if err := o.Verify.check(); err != nil {
		return nil, err
	}
	address := endpoint
	if _, _, err := net.SplitHostPort(endpoint); err != nil {
		endpoint = net.JoinHostPort(endpoint, Port)
	}
	// The host is checked in the URL that requests use: there, an address such as user@:50000
	// names no host either.
	u, err := url.Parse("https://" + endpoint)
	if err != nil {
		return nil, fmt.Errorf("the node's address %q is not valid: %w", address, err)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("the node's address %q names no host", address)
	}
	c := &Conn{netDial: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, source: o.Source, endpoint: endpoint, callTimeout: CallTimeout}
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		// Verification is VerifyConnection's job: by fingerprint, or by the CA for the node's
		// name, which may differ from the address it is reached at.
		InsecureSkipVerify: true,
		VerifyConnection:   func(cs tls.ConnectionState) error { return c.verifyConnection(cs, o.Verify) },
	}
	if o.Certificate != nil {
		cfg.Certificates = []tls.Certificate{*o.Certificate}
	}
	cfg.GetClientCertificate = o.GetClientCertificate
	transport := &http.Transport{
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return c.dialTLS(ctx, network, addr, cfg)
		},
		TLSClientConfig:     cfg,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
	}
	c.transport = transport
	var rt http.RoundTripper = transport
	if o.Untrusted != nil {
		rt = &untrusted{RoundTripper: transport, conn: c, endpoint: endpoint, tls: cfg, replace: o.Untrusted}
	}
	c.connect(&http.Client{Transport: rt}, "https://"+endpoint)
	return c, nil
}

// DialSocket prepares a client of chalkd's console socket at path, which serves the node API
// without TLS to root alone. Calls dial the socket again after chalkd restarts.
func DialSocket(path string) *Conn {
	c := &Conn{}
	c.netDial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		conn, err := d.DialContext(ctx, "unix", path)
		if err != nil {
			return nil, fmt.Errorf("reach chalkd at %s: %w", path, err)
		}
		return conn, nil
	}
	c.transport = &http.Transport{DialContext: c.dial}
	c.connect(&http.Client{Transport: c.transport}, "http://chalkd")
	return c
}

// connect calls the node's services at baseURL through hc. A response may be as large as the node
// makes it, such as a node's diagnostics: connect would otherwise refuse one over 4 MiB. Every
// call carries the fence of its context, as WithFence sets it, else the Conn's, as SetFence sets
// it.
func (c *Conn) connect(hc *http.Client, baseURL string) {
	hc.Transport = brokenUnavailable{hc.Transport}
	c.rpc = connect.NewClient(connecthttp.NewTransport(hc, baseURL, connecthttp.WithReadMaxBytes(0)), c.bounded, c.fenced)
	c.NodeServiceClient = nodev1connect.NewNodeServiceClient(c.rpc)
}

// brokenUnavailable fails a call whose connection the node reset or closed under it as
// unavailable. connect takes a reset or broken pipe for its handler's client going away and
// codes it canceled, also on the client, where the caller canceled nothing: a node that refuses a
// client's certificate after TLS 1.3's handshake, or restarts, would then answer canceled or
// unavailable by timing.
type brokenUnavailable struct{ http.RoundTripper }

func (b brokenUnavailable) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := b.RoundTripper.RoundTrip(req)
	if err != nil {
		return nil, unavailable(req.Context(), err)
	}
	resp.Body = brokenBody{resp.Body, req.Context()}
	return resp, nil
}

// brokenBody is a response's body whose connection breaking fails the call as unavailable.
type brokenBody struct {
	io.ReadCloser
	ctx context.Context
}

func (b brokenBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	return n, unavailable(b.ctx, err)
}

// unavailable codes err unavailable when it is a broken connection and ctx, the call's, is not
// done.
func unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil || !(errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)) {
		return err
	}
	return connect.NewError(connect.CodeUnavailable, err.Error()).WithCause(err)
}

// unsent is the error of a call that never left this client.
type unsent struct{ error }

func (u unsent) Unwrap() error { return u.error }

// Unsent marks err as the error of a call that never left this client, as when its connection
// could not be made: the node cannot have run it.
func Unsent(err error) error {
	if err == nil {
		return nil
	}
	return unsent{err}
}

// NotSent reports whether err is the error of a call that never left this client, as Unsent
// marks it.
func NotSent(err error) bool {
	_, ok := errors.AsType[unsent](err)
	return ok
}

// FromNode reports whether err is an error the node answered a call with, rather than a failure to
// reach the node or to read its answer.
func FromNode(err error) bool {
	ce, ok := errors.AsType[*connect.Error](err)
	return ok && ce.IsRemote()
}

// RPC reaches the node's other services, such as a flavor's, over the connections and checks of
// this client: connect's generated New…Client takes it.
func (c *Conn) RPC() *connect.Client { return c.rpc }

// dialTLS connects to the node and runs the TLS handshake with cfg, the transport's. It keeps the
// node's chain for PeerCertificates only once the handshake completed: VerifyConnection runs
// before the node proves it holds the key of its certificate, so a chain that passed it may still
// be one anyone can replay. In TLS 1.3 the client's handshake completes before the node checks the
// client's certificate, so a node that then refuses it has still proven its own.
func (c *Conn) dialTLS(ctx context.Context, network, addr string, cfg *tls.Config) (net.Conn, error) {
	raw, err := c.dial(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	cfg = cfg.Clone()
	if cfg.ServerName == "" {
		cfg.ServerName, _, _ = net.SplitHostPort(addr)
	}
	conn := tls.Client(raw, cfg)
	hctx, cancel := context.WithTimeout(ctx, c.transport.TLSHandshakeTimeout)
	defer cancel()
	err = conn.HandshakeContext(hctx)
	var peer []*x509.Certificate
	if err == nil {
		peer = conn.ConnectionState().PeerCertificates
	}
	c.mu.Lock()
	c.peer = peer
	c.mu.Unlock()
	if err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

// verifyConnection records the fingerprint of the node's certificate and checks the certificate
// with v, and against the one PinPeer pinned.
func (c *Conn) verifyConnection(cs tls.ConnectionState, v Verifier) error {
	if len(cs.PeerCertificates) == 0 {
		return errors.New("the node presented no certificate")
	}
	fp := pki.Fingerprint(cs.PeerCertificates[0].Raw)
	c.mu.Lock()
	c.fingerprint = fp
	pinned := c.pinned
	c.mu.Unlock()
	if err := v.verify(cs.PeerCertificates, fp); err != nil {
		return err
	}
	if pinned != nil && !cs.PeerCertificates[0].Equal(pinned) {
		return fmt.Errorf("the node presents the certificate %s, not %s, which the client is pinned to", fp, pki.Fingerprint(pinned.Raw))
	}
	return nil
}

// untrusted replaces the error of a request whose TLS handshake failed for want of trust. Every
// call, unary or streaming, goes through the transport, so wrapping it covers all of them.
type untrusted struct {
	http.RoundTripper
	conn     *Conn
	endpoint string
	tls      *tls.Config
	replace  func(error, bool) error
}

func (u *untrusted) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := u.RoundTripper.RoundTrip(req)
	if err == nil {
		return resp, nil
	}
	if bad, refused := distrusted(err); bad {
		return nil, u.replace(err, refused)
	}
	// In TLS 1.3 the client's handshake ends before the node checks the client's certificate, so
	// the node's alert may reach the request only as a broken connection; a fresh connection
	// reads the alert itself.
	if req.Context().Err() != nil || !alertShaped(err) {
		return nil, err
	}
	if failed := readAlert(req.Context(), u.conn.netDial, u.endpoint, u.tls); failed != nil {
		_, refused := distrusted(failed)
		return nil, u.replace(failed, refused)
	}
	return nil, err
}

// alertShaped reports whether err may hide the node's TLS alert: an alert of any kind, a
// connection the node closed or reset, or one the client closed on reading the alert while the call
// still wrote to it. When the alert closes the connection before the first stream, http2 returns an
// unexported sentinel that wraps nothing, so only its text identifies it.
func alertShaped(err error) bool {
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "remote error" {
		return true
	}
	if strings.Contains(err.Error(), "http2: client conn could not be established") {
		return true
	}
	for _, closed := range []error{io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET, syscall.EPIPE, net.ErrClosed} {
		if errors.Is(err, closed) {
			return true
		}
	}
	return false
}

// readAlert connects to addr with cfg and reads the node's first bytes without sending any. It
// returns the error when the node and the client distrust each other, and nil otherwise, also when
// the node cannot be reached.
func readAlert(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error), addr string, cfg *tls.Config) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := dial(ctx, "tcp", addr)
	if err != nil {
		return nil
	}
	defer raw.Close()
	cfg = cfg.Clone()
	cfg.NextProtos = []string{"h2"}
	conn := tls.Client(raw, cfg)
	if err = conn.HandshakeContext(ctx); err == nil {
		deadline, _ := ctx.Deadline()
		conn.SetReadDeadline(deadline)
		_, err = conn.Read(make([]byte, 1))
	}
	if err != nil {
		if bad, _ := distrusted(err); bad {
			return err
		}
	}
	return nil
}

// RefusesCertificate reports whether the node at addr, host or host:port, refused cert for an
// unknown issuer, given err from a call to it; it reconnects unverified when err may hide the
// alert. Only the unknown certificate authority alert counts: the node sends a bad certificate
// alert for other reasons too, such as an expired certificate.
func RefusesCertificate(ctx context.Context, err error, addr string, cert *tls.Certificate) bool {
	if cert == nil || err == nil {
		return false
	}
	if unknownAuthority(err) {
		return true
	}
	if ctx.Err() != nil || !alertShaped(err) {
		return false
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, Port)
	}
	// cert goes to the node even when it names other CAs than cert's, as the call presented it.
	cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return cert, nil }}
	return unknownAuthority(readAlert(ctx, (&net.Dialer{}).DialContext, addr, cfg))
}

// unknownAuthority reports whether err is the node's alert that it does not know the issuer of
// the client's certificate.
func unknownAuthority(err error) bool {
	return err != nil && strings.Contains(err.Error(), "remote error: tls: unknown certificate authority")
}

// distrusted reports whether err is a TLS handshake's failure for want of trust, and whether the
// node refused the client's certificate. A remote alert arrives as a net.OpError of an unexported
// type, so only its text tells which alert it was.
func distrusted(err error) (bad, refused bool) {
	if err == nil {
		return false, false
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return true, false
	}
	msg := err.Error()
	refused = strings.Contains(msg, "remote error: tls: unknown certificate authority") || strings.Contains(msg, "remote error: tls: bad certificate")
	return refused, refused
}
