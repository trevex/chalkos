package ociimage

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"

	"github.com/chalkos-dev/chalkos/pkg/config"
)

// retryBackoff is how often, and after how long, a source's fetch is retried after a temporary
// error or a 429 or 5xx answer, before the source is passed over: go-containerregistry's default.
var retryBackoff = remote.Backoff{Duration: time.Second, Factor: 3, Jitter: 0.1, Steps: 3}

// Source is where a Pull fetches an image from, and how.
type Source struct {
	// Endpoint is the URL of a mirror's endpoint, http:// or https://, with a path if the registry
	// API is not at /v2: a path with a v2 segment is the API's root as written, as containerd's
	// override_path takes it, and any other path is a prefix, with the API at <path>/v2.
	// config.EndpointRoot reads it. Empty is the registry the reference names.
	Endpoint string
	// Auth authenticates to the source; authn.Anonymous pulls without credentials.
	Auth authn.Authenticator
	// Insecure allows plain HTTP: to the registry the reference names, which is otherwise reached
	// over HTTPS alone, and to an http:// endpoint, which needs it.
	Insecure bool
	// RootCAs verify the source's certificate; nil is the system's roots.
	RootCAs *x509.CertPool
	// Certificate is presented when the source asks for a client certificate; nil presents none.
	Certificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
}

// source is a Source ready to fetch from: the reference on its host, its puller, and the options
// the puller was made with, which a push takes too.
type source struct {
	name   string
	ref    name.Reference
	puller *remote.Puller
	opts   []remote.Option
}

// newSource is s ready to fetch the image ref names: on an endpoint, the same repository and
// tag or digest on the endpoint's host, below its API root.
func newSource(ref name.Reference, s Source) (source, error) {
	host, root, override := ref.Context().RegistryStr(), "/v2", false
	https := !s.Insecure
	label := "the registry " + host
	if s.Endpoint != "" {
		u, err := url.Parse(s.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return source{}, fmt.Errorf("the mirror %q is no http:// or https:// URL", s.Endpoint)
		}
		if u.Scheme == "http" && !s.Insecure {
			return source{}, fmt.Errorf("the mirror %s is plain HTTP; set insecure: true in the Registry of %s to allow it", s.Endpoint, u.Host)
		}
		host, https, label = u.Host, u.Scheme == "https", "the mirror "+s.Endpoint
		root, override = config.EndpointRoot(u.Path)
	}
	opts := []name.Option{name.StrictValidation}
	if !https {
		opts = append(opts, name.Insecure)
	}
	sep := ":"
	if _, ok := ref.(name.Digest); ok {
		sep = "@"
	}
	d, err := name.ParseReference(host+"/"+ref.Context().RepositoryStr()+sep+ref.Identifier(), opts...)
	if err != nil {
		return source{}, fmt.Errorf("%s: %w", label, err)
	}
	t := remote.DefaultTransport
	if s.RootCAs != nil || s.Certificate != nil {
		// A transport of its own, which keeps the default's HTTP/2 and timeouts; a source without
		// either keeps the shared one and its connections.
		tr := remote.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: s.RootCAs, GetClientCertificate: s.Certificate}
		t = tr
	}
	if root != "/v2" {
		t = rooted{next: t, host: host, root: root, override: override}
	}
	if https {
		t = httpsOnly{next: t}
	}
	ropts := []remote.Option{remote.WithAuth(s.Auth), remote.WithTransport(t), remote.WithRetryBackoff(retryBackoff)}
	pl, err := remote.NewPuller(ropts...)
	if err != nil {
		return source{}, err
	}
	return source{name: label, ref: d, puller: pl, opts: ropts}, nil
}

// rooted moves each request to host's registry API from /v2 to root, as a mirror endpoint with a
// path serves the API. The API version check, /v2 and /v2/, moves too when root ends in /v2, and
// stays at the host's own /v2/ when root names a namespace of repositories (override), where a
// registry has no version check. Other requests, such as to a token service, pass as they are.
type rooted struct {
	next       http.RoundTripper
	host, root string
	override   bool
}

func (t rooted) RoundTrip(r *http.Request) (*http.Response, error) {
	p := r.URL.Path
	check := p == "/v2" || p == "/v2/"
	if strings.EqualFold(r.URL.Host, t.host) && (check && !t.override || !check && strings.HasPrefix(p, "/v2/")) {
		r = r.Clone(r.Context())
		r.URL.Path, r.URL.RawPath = t.root+strings.TrimPrefix(p, "/v2"), ""
	}
	return t.next.RoundTrip(r)
}

// passable reports whether err says a source cannot serve the image, so a fetch tries the next
// source: it could not be reached, the connection failed before a response, or it answered 401,
// 403, 404, 429 or a 5xx status, as containerd passes over a host.
func passable(err error) bool {
	if te, ok := errors.AsType[*transport.Error](err); ok {
		c := te.StatusCode
		return c == http.StatusUnauthorized || c == http.StatusForbidden || c == http.StatusNotFound ||
			c == http.StatusTooManyRequests || c >= http.StatusInternalServerError
	}
	// The HTTP client wraps the errors of a request that got no response in a url.Error: a
	// connection closed before or during the TLS handshake, a timeout, or a plain HTTP answer to
	// HTTPS. A body cut short is no url.Error and fails the pull.
	if ue, ok := errors.AsType[*url.Error](err); ok && (ue.Timeout() || errors.Is(ue.Err, io.EOF) || errors.Is(ue.Err, io.ErrUnexpectedEOF)) {
		return true
	}
	var op *net.OpError
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var alert tls.AlertError
	return errors.As(err, &op) || errors.As(err, &dns) || errors.As(err, &cert) || errors.As(err, &alert) ||
		errors.Is(err, http.ErrSchemeMismatch)
}

// after is err, the error of the source a fetch ended at, naming the sources passed over before
// it and why.
func after(err error, passed []string) error {
	if len(passed) == 0 {
		return err
	}
	return fmt.Errorf("%w, after %s", err, strings.Join(passed, "; "))
}

// passedOver is how after names a source passed over: its name and its error, cut to 512 bytes,
// as a source may answer with any text.
func passedOver(s source, err error) string {
	msg := err.Error()
	if len(msg) > 512 {
		msg = strings.ToValidUTF8(msg[:512], "") + "…"
	}
	return s.name + ": " + msg
}

// httpsOnly refuses every request but one over HTTPS, as go-containerregistry falls back to plain
// HTTP for a loopback or private registry host, and follows redirects to any scheme.
type httpsOnly struct{ next http.RoundTripper }

func (t httpsOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		return nil, fmt.Errorf("plain HTTP to %s is refused: set insecure: true in the Registry of the host to allow it", r.URL.Host)
	}
	return t.next.RoundTrip(r)
}
