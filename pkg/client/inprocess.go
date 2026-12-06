package client

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
)

// InProcess is a client of the node API, and of every service h serves, that calls h in this
// process: requests and responses pass through pipes, so a test in a synctest bubble waits on no
// socket. It carries fences, and bounds unary calls by CallTimeout, as a network client does.
func InProcess(h http.Handler) *Conn { return InProcessReaching(h, nil) }

// InProcessReaching is InProcess whose every request first asks reach whether the node can be
// reached, as a network client dials it: an error of reach fails the request unsent, as a refused
// connection does, and the next request asks again. A nil reach always reaches the node.
func InProcessReaching(h http.Handler, reach func() error) *Conn {
	c := &Conn{callTimeout: CallTimeout}
	c.connect(&http.Client{Transport: handlerTransport{h, reach}}, "http://chalkd")
	return c
}

// handlerTransport serves each request with its handler in a goroutine, the request's body
// streaming in and the response's out through a pipe, so client and server streams work. reach,
// when set, is asked before each request.
type handlerTransport struct {
	h     http.Handler
	reach func() error
}

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.reach != nil {
		if err := t.reach(); err != nil {
			return nil, Unsent(err)
		}
	}
	// The handler's request ends with the client's, or once the client closed the response's
	// body, as a server's does when its client goes away.
	hctx, hcancel := context.WithCancel(req.Context())
	orig := req
	req = req.WithContext(hctx)
	pr, pw := io.Pipe()
	w := &pipeWriter{header: http.Header{}, body: pw, ready: make(chan struct{})}
	go func() {
		// A handler that writes nothing answers 200 with an empty body, as net/http's server does.
		// The trailers are complete before the client reads the body's end, which is the request's
		// end when that came first: a handler that returns for it ends the body as its stop does.
		defer func() {
			w.writeHeader(http.StatusOK)
			w.finish()
			pw.CloseWithError(req.Context().Err())
		}()
		t.h.ServeHTTP(w, req)
	}()
	select {
	case <-w.ready:
	case <-orig.Context().Done():
		hcancel()
		pr.CloseWithError(orig.Context().Err())
		return nil, orig.Context().Err()
	}
	// The request's end ends a read of the body that waits on the handler, until the body is
	// closed.
	stop := context.AfterFunc(req.Context(), func() { pw.CloseWithError(req.Context().Err()) })
	resp := &http.Response{
		Status: http.StatusText(w.status), StatusCode: w.status, Header: w.sent, Body: pipeBody{pr, stop, hcancel}, Request: orig,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Trailer: w.trailer, ContentLength: -1,
	}
	return resp, nil
}

// pipeBody is a response's body, which stops closing the pipe at the request's end once closed,
// and ends the handler's request.
type pipeBody struct {
	*io.PipeReader
	stop   func() bool
	cancel context.CancelFunc
}

func (b pipeBody) Close() error {
	b.stop()
	b.cancel()
	return b.PipeReader.Close()
}

// pipeWriter is the handler's http.ResponseWriter: the header is copied once written, as a
// server sends it, and the body goes into the pipe.
type pipeWriter struct {
	header http.Header
	body   *io.PipeWriter
	once   sync.Once
	ready  chan struct{}
	status int
	// sent is the header as written; trailer the response's trailers, which the handler sets in
	// header under http.TrailerPrefix or names in a Trailer header, filled at its end.
	sent, trailer http.Header
}

func (w *pipeWriter) Header() http.Header { return w.header }

func (w *pipeWriter) WriteHeader(status int) { w.writeHeader(status) }

func (w *pipeWriter) writeHeader(status int) {
	w.once.Do(func() {
		w.status = status
		w.sent = w.header.Clone()
		w.trailer = http.Header{}
		for _, names := range w.sent.Values("Trailer") {
			for name := range strings.SplitSeq(names, ",") {
				w.trailer[http.CanonicalHeaderKey(strings.TrimSpace(name))] = nil
			}
		}
		close(w.ready)
	})
}

func (w *pipeWriter) Write(p []byte) (int, error) {
	w.writeHeader(http.StatusOK)
	return w.body.Write(p)
}

// Flush sends the header, as net/http's server does: every write reaches the reader through the
// pipe at once.
func (w *pipeWriter) Flush() { w.writeHeader(http.StatusOK) }

// finish copies the trailers the handler set into the response's, before the body ends.
func (w *pipeWriter) finish() {
	for key, values := range w.header {
		switch {
		case strings.HasPrefix(key, http.TrailerPrefix):
			w.trailer[http.CanonicalHeaderKey(strings.TrimPrefix(key, http.TrailerPrefix))] = values
		case w.trailer != nil:
			if _, declared := w.trailer[key]; declared {
				w.trailer[key] = values
			}
		}
	}
}
