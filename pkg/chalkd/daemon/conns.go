package daemon

import (
	"cmp"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"slices"
	"sync"

	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// conns tracks the API server's open connections with their peer certificates, so a newer trust
// that refuses a peer closes its streams and idle connections, which per-request checks never see
// again.
type conns struct {
	mu sync.Mutex
	m  map[net.Conn]*x509.Certificate
}

// state is the http.Server's ConnState: it records a connection once a request arrives on it,
// when its TLS handshake has given the peer's certificate, and forgets it when it closes or is
// hijacked.
func (c *conns) state(conn net.Conn, s http.ConnState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch s {
	case http.StateActive:
		tc, ok := conn.(*tls.Conn)
		if !ok {
			return
		}
		if peers := tc.ConnectionState().PeerCertificates; len(peers) > 0 {
			if c.m == nil {
				c.m = map[net.Conn]*x509.Certificate{}
			}
			c.m[conn] = peers[0]
		}
	case http.StateClosed, http.StateHijacked:
		delete(c.m, conn)
	}
}

// closeRefused closes every tracked connection whose peer check refuses, logs why for each peer,
// and names the peers with how many connections each lost, as "cp2 (2 connections)".
func (c *conns) closeRefused(check func(*x509.Certificate) error) []string {
	type refused struct {
		n   int
		err error
	}
	c.mu.Lock()
	var closing []net.Conn
	peers := map[string]*refused{}
	for conn, cert := range c.m {
		err := check(cert)
		if err == nil {
			continue
		}
		closing = append(closing, conn)
		name := cert.Subject.CommonName
		peers[name] = cmp.Or(peers[name], &refused{err: err})
		peers[name].n++
		delete(c.m, conn)
	}
	c.mu.Unlock()
	// Close takes the connection's locks, which its server goroutine may hold while it calls
	// state; c.mu is free by now.
	for _, conn := range closing {
		conn.Close()
	}
	var closed []string
	for _, name := range slices.Sorted(maps.Keys(peers)) {
		p := peers[name]
		log.Printf("closed %s authenticated as %s: %v", strs.Count(p.n, "connection"), name, p.err)
		closed = append(closed, fmt.Sprintf("%s (%s)", name, strs.Count(p.n, "connection")))
	}
	return closed
}
