package bringup

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
)

// endpointTimeout bounds each step of an endpoint check: the TCP connection and the TLS
// handshake.
const endpointTimeout = 5 * time.Second

// Endpoint is an Endpoint document's name and spec.
type Endpoint struct {
	Name string
	config.Endpoint
}

// EndpointCheck is the check of one port at one address of an Endpoint, as chalkctl status
// --endpoints prints it and -o json lists it.
type EndpointCheck struct {
	Cluster  string `json:"cluster"`
	Endpoint string `json:"endpoint"`
	Address  string `json:"address"`
	PortName string `json:"portName"`
	Port     uint16 `json:"port"`
	// TCP is ok, refused, timeout or the error of the connection.
	TCP string `json:"tcp"`
	// TLS is ok or the error of the handshake; - when no connection was made.
	TLS string `json:"tls"`
	// host is the Endpoint's host, which the handshake names; empty without one.
	host string
}

// OK reports whether the port answered both TCP and TLS.
func (e EndpointCheck) OK() bool { return e.TCP == "ok" && e.TLS == "ok" }

// ClusterEndpoints reads the Endpoint documents of the cluster's first node, in the order of
// their names: every node of a cluster holds the same ones.
func ClusterEndpoints(c *deliver.Cluster) ([]Endpoint, error) {
	names := c.NodeNames()
	if len(names) == 0 {
		return nil, fmt.Errorf("the cluster %s has no nodes, whose config holds its Endpoint documents", c.Name())
	}
	docs, err := c.Documents(names[0])
	if err != nil {
		return nil, err
	}
	var out []Endpoint
	for _, d := range config.Documents(docs).Of(config.CoreAPI, "Endpoint") {
		var e config.Endpoint
		if err := d.DecodeSpec(&e); err != nil {
			return nil, err
		}
		out = append(out, Endpoint{Name: d.Name, Endpoint: e})
	}
	slices.SortFunc(out, func(a, b Endpoint) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// CheckEndpoints checks every port of every address of the endpoints side by side: a TCP
// connection, then a TLS handshake that verifies nothing, as a check of reachability. It dials the
// addresses alone, never an Endpoint's host, so the check needs no DNS. It returns the checks in
// the order of the endpoints, their addresses and their ports.
func CheckEndpoints(ctx context.Context, cluster string, endpoints []Endpoint) []EndpointCheck {
	var checks []EndpointCheck
	for _, e := range endpoints {
		for _, addr := range e.Addresses {
			for _, p := range e.Ports {
				checks = append(checks, EndpointCheck{Cluster: cluster, Endpoint: e.Name, Address: addr.Unmap().String(), PortName: p.Name, Port: p.Port, host: e.Host})
			}
		}
	}
	var wg sync.WaitGroup
	for i := range checks {
		wg.Go(func() {
			c := &checks[i]
			c.TCP, c.TLS = checkPort(ctx, netip.MustParseAddr(c.Address), c.Port, c.host)
		})
	}
	wg.Wait()
	return checks
}

// checkPort connects to the port at addr and runs a TLS handshake that verifies no certificate and
// names host, when given, as its server name, for a listener that picks its certificate by it.
// A server that asks for a client certificate, as chalkd and the API server do, spoke TLS, so the
// handshake counts as ok whether or not the server then ends it for lack of one.
func checkPort(ctx context.Context, addr netip.Addr, port uint16, host string) (tcp, handshake string) {
	dialCtx, cancel := context.WithTimeout(ctx, endpointTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(dialCtx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(int(port))))
	if err != nil {
		return dialFailure(err), "-"
	}
	defer conn.Close()
	asked := false
	tc := tls.Client(conn, &tls.Config{
		// The check is one of reachability, not of identity.
		InsecureSkipVerify: true, //nolint:gosec
		ServerName:         host,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			asked = true
			return &tls.Certificate{}, nil
		},
	})
	hsCtx, cancel := context.WithTimeout(ctx, endpointTimeout)
	defer cancel()
	if err := tc.HandshakeContext(hsCtx); err != nil && !asked {
		return "ok", "failed: " + err.Error()
	}
	return "ok", "ok"
}

// dialFailure says why a connection failed: refused, timeout or the error.
func dialFailure(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	default:
		return err.Error()
	}
}
