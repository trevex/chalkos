package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

type infoHandler struct {
	nodev1connect.UnimplementedNodeServiceHandler
	calls      atomic.Int32
	client     atomic.Value
	handshakes atomic.Int32
}

func (h *infoHandler) Info(ctx context.Context, _ *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	h.calls.Add(1)
	return &nodev1.InfoResponse{Hostname: "n1"}, nil
}

// serve runs a TLS server with the node certificate that records the client's certificate.
func serve(t *testing.T, cert pki.CertKey) (*infoHandler, string) {
	t.Helper()
	return serveCerts(t, cert)
}

// serveCerts is serve that presents the certificates in turn, one a handshake, the last again
// once they run out.
func serveCerts(t *testing.T, certs ...pki.CertKey) (*infoHandler, string) {
	t.Helper()
	h := &infoHandler{}
	server := connect.NewServer()
	nodev1connect.RegisterNodeServiceHandler(server, h)
	handler := http.NewServeMux()
	connecthttp.Mount(handler, server)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) > 0 {
			h.client.Store(r.TLS.PeerCertificates[0].Subject.CommonName)
		}
		handler.ServeHTTP(w, r)
	}))
	var pairs []tls.Certificate
	for _, cert := range certs {
		pair, err := tls.X509KeyPair([]byte(cert.Certificate), []byte(cert.Key))
		if err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, pair)
	}
	srv.EnableHTTP2 = true
	// httptest fills in a certificate of its own where none is set, which a client that names no
	// server would get before GetCertificate; each handshake's config sets one.
	srv.TLS = &tls.Config{Certificates: pairs[:1], GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		n := int(h.handshakes.Add(1))
		return &tls.Config{Certificates: pairs[min(n, len(pairs))-1:][:1], ClientAuth: tls.RequestClientCert, NextProtos: []string{"h2", "http/1.1"}}, nil
	}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return h, srv.Listener.Addr().String()
}

func info(c *Conn) error {
	_, err := c.Info(context.Background(), &nodev1.InfoRequest{})
	return err
}

func TestPinnedFingerprint(t *testing.T) {
	self, err := pki.SelfSigned("chalkd", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h, addr := serve(t, self)
	cert, _ := pki.ParseCertificate([]byte(self.Certificate))
	fp := pki.Fingerprint(cert.Raw)

	c, err := Dial(addr, Options{Verify: ByFingerprint(strings.ToUpper(fp))})
	if err != nil {
		t.Fatal(err)
	}
	if err := info(c); err != nil {
		t.Fatalf("pinned fingerprint refused: %v", err)
	}

	other, err := Dial(addr, Options{Verify: ByFingerprint(strings.Repeat("ab", 32))})
	if err != nil {
		t.Fatal(err)
	}
	before := h.calls.Load()
	if err := info(other); err == nil || !strings.Contains(err.Error(), "fingerprint "+fp) {
		t.Fatalf("err = %v, want a fingerprint mismatch naming %s", err, fp)
	}
	if h.calls.Load() != before {
		t.Error("a request reached a node with the wrong fingerprint")
	}
}

func TestInsecureReportsFingerprint(t *testing.T) {
	self, _ := pki.SelfSigned("chalkd", time.Now())
	_, addr := serve(t, self)
	c, err := Dial(addr, Options{Verify: AnyCertificate()})
	if err != nil {
		t.Fatal(err)
	}
	if err := info(c); err != nil {
		t.Fatal(err)
	}
	cert, _ := pki.ParseCertificate([]byte(self.Certificate))
	if c.Fingerprint() != pki.Fingerprint(cert.Raw) {
		t.Errorf("fingerprint = %q", c.Fingerprint())
	}
}

func TestCAVerifiesNodeName(t *testing.T) {
	now := time.Now()
	ca, _ := pki.NewClusterCA("lab", now)
	nodeIssuer, _ := pki.NewNodeIssuer(ca, "lab", now)
	node, _ := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	admin, _ := pki.IssueClient(ca, "admin", pki.RoleAdmin, time.Hour, now)
	h, addr := serve(t, node)
	caCert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	pair, _ := tls.X509KeyPair([]byte(admin.Certificate), []byte(admin.Key))

	c, err := Dial(addr, Options{Verify: ByCA(pool, "n1"), Certificate: &pair})
	if err != nil {
		t.Fatal(err)
	}
	if err := info(c); err != nil {
		t.Fatalf("node certificate refused: %v", err)
	}
	if got := h.client.Load(); got != "admin" {
		t.Errorf("client certificate seen by the node = %v", got)
	}
	nodeCert, _ := pki.ParseCertificate([]byte(node.Certificate))
	if c.Fingerprint() != pki.Fingerprint(nodeCert.Raw) {
		t.Errorf("fingerprint = %q, want the node certificate's", c.Fingerprint())
	}

	wrong, _ := Dial(addr, Options{Verify: ByCA(pool, "n2")})
	if err := info(wrong); err == nil {
		t.Error("accepted a node certificate issued for another node")
	}
	otherCA, _ := pki.NewClusterCA("lab", now)
	otherCert, _ := pki.ParseCertificate([]byte(otherCA.Certificate))
	otherPool := x509.NewCertPool()
	otherPool.AddCert(otherCert)
	// A node of the CA under another name fails for its name, and a node of another CA for its
	// issuer, whichever name it has.
	if _, ok := errors.AsType[x509.HostnameError](info(wrong)); !ok {
		t.Errorf("another node's certificate: %v, want a hostname error", info(wrong))
	}
	for _, name := range []string{"n1", "n2"} {
		foreign, _ := Dial(addr, Options{Verify: ByCA(otherPool, name)})
		err := info(foreign)
		if _, ok := errors.AsType[x509.HostnameError](err); ok || err == nil {
			t.Errorf("a node of another CA as %s: %v, want its issuer refused", name, err)
		}
	}
}

// A pinned client sends nothing to a node whose handshake presents another certificate, though
// the CA verifies it for the node's name, as when a call connects anew and reaches another
// instance; the node that presents the pinned certificate gets the call.
func TestPinPeer(t *testing.T) {
	now := time.Now()
	ca, _ := pki.NewClusterCA("lab", now)
	nodeIssuer, _ := pki.NewNodeIssuer(ca, "lab", now)
	first, _ := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	second, _ := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	caCert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	for _, tc := range []struct {
		name   string
		certs  []pki.CertKey
		refuse bool
	}{
		{"same certificate", []pki.CertKey{first}, false},
		{"another certificate", []pki.CertKey{first, second}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, addr := serveCerts(t, tc.certs...)
			c, err := Dial(addr, Options{Verify: ByCA(pool, "n1")})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := info(c); err != nil {
				t.Fatal(err)
			}
			if err := c.PinPeer(c.PeerCertificates()[0]); err != nil {
				t.Fatal(err)
			}
			err = info(c)
			if h.handshakes.Load() != 2 {
				t.Errorf("%d handshakes, want the pinned call's own", h.handshakes.Load())
			}
			if !tc.refuse {
				if err != nil || h.calls.Load() != 2 {
					t.Errorf("the pinned node: err %v, %d calls", err, h.calls.Load())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "which the client is pinned to") {
				t.Errorf("err = %v, want the other certificate refused", err)
			}
			if h.calls.Load() != 1 {
				t.Error("a request reached a node that presents another certificate than the pinned one")
			}
		})
	}
	if err := DialSocket("/nonexistent").PinPeer(nil); err == nil {
		t.Error("a client without TLS pinned a certificate")
	}
}

// A node that presents a chain the CA verifies but cannot sign with its key, as anyone who replays
// a node's public chain, fails the handshake, and PeerCertificates forgets the chain it kept from
// the handshake before.
func TestPeerCertificatesNeedTheKey(t *testing.T) {
	now := time.Now()
	ca, _ := pki.NewClusterCA("lab", now)
	nodeIssuer, _ := pki.NewNodeIssuer(ca, "lab", now)
	node, _ := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	other, _ := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now)
	caCert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	genuine, err := tls.X509KeyPair([]byte(node.Certificate), []byte(node.Key))
	if err != nil {
		t.Fatal(err)
	}
	otherPair, err := tls.X509KeyPair([]byte(other.Certificate), []byte(other.Key))
	if err != nil {
		t.Fatal(err)
	}
	replayed := genuine
	replayed.PrivateKey = otherPair.PrivateKey
	var handshakes atomic.Int32
	server := connect.NewServer()
	nodev1connect.RegisterNodeServiceHandler(server, &infoHandler{})
	handler := http.NewServeMux()
	connecthttp.Mount(handler, server)
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		cert := genuine
		if handshakes.Add(1) > 1 {
			cert = replayed
		}
		return &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2", "http/1.1"}}, nil
	}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	c, err := Dial(srv.Listener.Addr().String(), Options{Verify: ByCA(pool, "n1")})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := info(c); err != nil {
		t.Fatalf("the genuine node: %v", err)
	}
	if len(c.PeerCertificates()) == 0 {
		t.Fatal("no chain kept from the genuine node")
	}
	c.transport.CloseIdleConnections()
	if err := info(c); err == nil || !strings.Contains(err.Error(), "invalid signature") {
		t.Fatalf("the node without the key: %v, want its signature refused", err)
	}
	if handshakes.Load() != 2 {
		t.Fatalf("%d handshakes, want 2", handshakes.Load())
	}
	if peer := c.PeerCertificates(); len(peer) != 0 {
		t.Error("PeerCertificates keeps a chain whose node did not prove it holds the key")
	}
}

func TestDialOptions(t *testing.T) {
	for _, o := range []Options{
		{},
		{Verify: ByFingerprint("")},
		{Verify: ByCA(nil, "n1")},
		{Verify: NodeOfCluster(nil, nil)},
		{Verify: NodeOfCluster(x509.NewCertPool(), nil)},
		{Verify: ByCAIgnoringValidity(nil, "n1")},
	} {
		if _, err := Dial("127.0.0.1", o); err == nil {
			t.Errorf("accepted %+v", o)
		}
	}
}

// An address without a host would reach whatever listens on the local port.
func TestDialRefusesAnAddressWithoutAHost(t *testing.T) {
	for _, endpoint := range []string{"", ":" + Port, "user@", "user@:" + Port, "/node:" + Port} {
		if c, err := Dial(endpoint, Options{Verify: ByFingerprint(strings.Repeat("0", 64))}); err == nil || c != nil || !strings.Contains(err.Error(), "names no host") {
			t.Errorf("Dial(%q) = %v, %v; want a refusal that names no host", endpoint, c, err)
		}
	}
}

// A malformed address is refused as not valid, not as one without a host.
func TestDialRefusesAMalformedAddress(t *testing.T) {
	c, err := Dial("node.example:abc", Options{Verify: ByFingerprint(strings.Repeat("0", 64))})
	if err == nil || c != nil || !strings.Contains(err.Error(), "is not valid") {
		t.Errorf("Dial = %v, %v; want a refusal of the address as not valid", c, err)
	}
}

// Without a server name, the CA would accept the certificate of any node it issued.
func TestCARequiresServerName(t *testing.T) {
	ca, _ := pki.NewCA("chalkos cluster CA", time.Now())
	caCert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	for _, v := range []Verifier{ByCA(pool, ""), ByCAIgnoringValidity(pool, "")} {
		if c, err := Dial("127.0.0.1", Options{Verify: v}); err == nil || c != nil {
			t.Fatalf("Dial = %v, %v; want a refusal before connecting", c, err)
		}
	}
}

func TestNodeOfCluster(t *testing.T) {
	now := time.Now()
	ca, _ := pki.NewClusterCA("lab", now)
	nodeIssuer, _ := pki.NewNodeIssuer(ca, "lab", now)
	otherCA, _ := pki.NewNodeIssuer(ca, "edge", now)
	node, _ := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "cp1"}, now)
	other, _ := pki.IssueNode(otherCA, pki.NodeNames{CommonName: "cp9", DNSNames: []string{"cp9"}}, now)
	caCert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	labCA, _ := pki.ParseCertificate([]byte(nodeIssuer.Certificate))
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	verify := NodeOfCluster(pool, []*x509.Certificate{labCA})
	_, addr := serve(t, node)
	c, err := Dial(addr, Options{Verify: verify})
	if err != nil {
		t.Fatal(err)
	}
	if err := info(c); err != nil {
		t.Errorf("a node of the cluster was refused: %v", err)
	}

	// A node of another cluster has a certificate of a cluster CA of the same name, through its own
	// node issuer.
	_, otherAddr := serve(t, other)
	if c, err = Dial(otherAddr, Options{Verify: verify}); err != nil {
		t.Fatal(err)
	}
	if err := info(c); err == nil || !strings.Contains(err.Error(), "chalkos node issuer edge") {
		t.Errorf("err = %v, want a refusal of a node of cluster edge", err)
	}
	bound := ByCAOfCluster(pool, "cp9", "lab", []*x509.Certificate{labCA}, false)
	if c, err = Dial(otherAddr, Options{Verify: bound}); err != nil {
		t.Fatal(err)
	}
	if err := info(c); err == nil || !strings.Contains(err.Error(), "node cp9 presents a certificate from chalkos node issuer edge") || !strings.Contains(err.Error(), "it is a node of cluster lab, whose node issuer is chalkos node issuer lab") {
		t.Errorf("err = %v, want the cluster's refusal", err)
	}

	// A server certificate the cluster CA issued itself is no node's.
	leaf, _ := pki.IssueLeaf(ca, pki.Leaf{CommonName: "cp1", Server: true}, now)
	_, rootAddr := serve(t, leaf)
	if c, err = Dial(rootAddr, Options{Verify: verify}); err != nil {
		t.Fatal(err)
	}
	if err := info(c); err == nil || !strings.Contains(err.Error(), "not a node certificate") {
		t.Errorf("err = %v, want a refusal of a certificate that is not a node's", err)
	}
}

func TestByCAIgnoringValidityAcceptsAnExpiredNode(t *testing.T) {
	past := time.Now().Add(-2 * pki.LeafValidity)
	ca, _ := pki.NewClusterCA("lab", past)
	nodeIssuer, _ := pki.NewNodeIssuer(ca, "lab", past)
	expired, err := pki.IssueNode(nodeIssuer, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, past)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	other, _ := pki.NewClusterCA("lab", time.Now())
	otherCert, _ := pki.ParseCertificate([]byte(other.Certificate))
	otherPool := x509.NewCertPool()
	otherPool.AddCert(otherCert)
	_, addr := serve(t, expired)
	for _, tc := range []struct {
		name string
		o    Options
		ok   bool
	}{
		{"with dates", Options{Verify: ByCA(pool, "n1")}, false},
		{"without dates", Options{Verify: ByCAIgnoringValidity(pool, "n1")}, true},
		{"without dates for another name", Options{Verify: ByCAIgnoringValidity(pool, "n2")}, false},
		{"without dates by another CA", Options{Verify: ByCAIgnoringValidity(otherPool, "n1")}, false},
	} {
		c, err := Dial(addr, tc.o)
		if err != nil {
			t.Fatal(err)
		}
		if err := info(c); (err == nil) != tc.ok {
			t.Errorf("%s: %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}

// A connection whose dial completes after Close is closed at once: nothing outlives Close.
func TestCloseEndsALateConnection(t *testing.T) {
	self, _ := pki.SelfSigned("chalkd", time.Now())
	h, addr := serve(t, self)
	c, err := Dial(addr, Options{Verify: AnyCertificate()})
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	dialed := make(chan net.Conn, 1)
	c.netDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		close(entered)
		<-release
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err == nil {
			dialed <- conn
		}
		return conn, err
	}
	result := make(chan error, 1)
	go func() { result <- info(c) }()
	<-entered
	c.Close()
	close(release)
	select {
	case err := <-result:
		if err == nil {
			t.Error("a call whose connection was dialled after Close succeeded")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the call did not end")
	}
	if h.calls.Load() != 0 {
		t.Error("a request reached the node after Close")
	}
	conn := <-dialed
	if _, err := conn.Write([]byte{0}); !errors.Is(err, net.ErrClosed) {
		t.Errorf("the connection dialled after Close is still open: %v", err)
	}
}

// failing is a transport whose requests fail with err.
type failing struct{ err error }

func (f failing) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// A request that failed by a TLS alert or a connection the node closed may hide that the node
// refused the client's certificate, so the client connects again to read the alert; any other
// failure keeps its error and connects no second time.
func TestUntrustedProbesOnlyAlertShapedFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		probes bool
	}{
		{"a TLS alert", &net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")}, true},
		{"a connection closed", fmt.Errorf("read: %w", io.EOF), true},
		{"a connection cut short", io.ErrUnexpectedEOF, true},
		{"a connection reset", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, true},
		{"a write to a closed connection", &net.OpError{Op: "write", Err: syscall.EPIPE}, true},
		{"a write to a connection the client closed", &net.OpError{Op: "write", Err: net.ErrClosed}, true},
		{"a timeout", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, false},
		{"a protocol error", errors.New("http2: server sent GOAWAY and closed the connection; LastStreamID=1, ErrCode=PROTOCOL_ERROR"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dials := 0
			c := &Conn{netDial: func(context.Context, string, string) (net.Conn, error) {
				dials++
				return nil, errors.New("connection refused")
			}}
			u := &untrusted{RoundTripper: failing{tc.err}, conn: c, endpoint: "n1:50000", tls: &tls.Config{},
				replace: func(err error, _ bool) error { return fmt.Errorf("replaced: %w", err) }}
			_, err := u.RoundTrip(httptest.NewRequest("POST", "https://n1:50000/", nil))
			if !errors.Is(err, tc.err) || strings.HasPrefix(err.Error(), "replaced") {
				t.Errorf("err = %v, want %v", err, tc.err)
			}
			if probed := dials > 0; probed != tc.probes {
				t.Errorf("probed = %v, want %v", probed, tc.probes)
			}
		})
	}
}

// RefusesCertificate counts the node's unknown certificate authority alert alone: a bad
// certificate alert refuses a certificate of an issuer the node knows.
func TestRefusesCertificateForAnUnknownIssuerAlone(t *testing.T) {
	cert := &tls.Certificate{}
	alert := func(msg string) error { return &net.OpError{Op: "remote error", Err: errors.New(msg)} }
	// Nothing listens on port 1, so the second connection finds no alert to read.
	if !RefusesCertificate(context.Background(), alert("tls: unknown certificate authority"), "127.0.0.1:1", cert) {
		t.Error("an unknown certificate authority alert is not a refusal")
	}
	if RefusesCertificate(context.Background(), alert("tls: bad certificate"), "127.0.0.1:1", cert) {
		t.Error("a bad certificate alert is a refusal for an unknown issuer")
	}
}

// TestAlertShapedConnNotEstablished covers the node's alert closing the connection before the
// first request takes a stream: http2 then returns a sentinel error that wraps nothing.
func TestAlertShapedConnNotEstablished(t *testing.T) {
	err := fmt.Errorf("unavailable: %w", errors.New("http2: client conn could not be established"))
	if !alertShaped(err) {
		t.Errorf("alertShaped(%v) = false, want true", err)
	}
	if alertShaped(errors.New("http2: no cached connection was available")) {
		t.Error("an unrelated http2 error is alert-shaped")
	}
}

// A node that resets the connection under a call, as one that refuses the client's certificate
// after TLS 1.3's handshake may, fails the call as unavailable: connect alone would code it
// canceled, which the caller did not do.
func TestResetConnectionIsUnavailable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			// Reading the ClientHello first makes the close a reset rather than an end of file.
			conn.Read(make([]byte, 1))
			conn.(*net.TCPConn).SetLinger(0)
			conn.Close()
		}
	}()
	c, err := Dial(ln.Addr().String(), Options{Verify: AnyCertificate()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := info(c); connect.CodeOf(err) != connect.CodeUnavailable || !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("a call on a reset connection: %v, want unavailable", err)
	}
}

// unavailable recodes a broken connection alone, and only while the call's context is live.
func TestUnavailable(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	reset := &net.OpError{Op: "write", Err: syscall.ECONNRESET}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want connect.Code
	}{
		{"a connection reset", context.Background(), reset, connect.CodeUnavailable},
		{"a write to a closed connection", context.Background(), &net.OpError{Op: "write", Err: syscall.EPIPE}, connect.CodeUnavailable},
		{"a reset of a canceled call", canceled, reset, 0},
		{"the end of a body", context.Background(), io.EOF, 0},
	} {
		got := unavailable(tc.ctx, tc.err)
		if !errors.Is(got, tc.err) {
			t.Errorf("%s: %v lost %v", tc.name, got, tc.err)
		}
		if ce, ok := errors.AsType[*connect.Error](got); ok != (tc.want != 0) || ok && ce.Code() != tc.want {
			t.Errorf("%s: %v, want code %v", tc.name, got, tc.want)
		}
	}
}
