package chalkctl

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

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/config"
)

// endpointTimeout bounds each step of an endpoint check: the TCP connection and the TLS
// handshake.
const endpointTimeout = 5 * time.Second

// endpointCheck is the check of one port at one address of an Endpoint, as status --endpoints
// prints it and -o json lists it.
type endpointCheck struct {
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

func (e endpointCheck) ok() bool { return e.TCP == "ok" && e.TLS == "ok" }

// statusEndpoints checks every port of every address of each Endpoint of the clusters: a TCP
// connection, then a TLS handshake that verifies nothing, as a check of reachability. It dials
// the addresses alone, never an Endpoint's host, so the check needs no DNS. It fails when any
// check fails.
func (a *app) statusEndpoints(ctx context.Context, f statusFlags) error {
	var checks []endpointCheck
	err := a.perCluster(ctx, &f.node.ClusterFlags, nil, true, func([]string) error {
		c, err := a.loadCluster(ctx, f.node.ClusterFlags)
		if err != nil {
			return err
		}
		if err := c.RequireNodes("status --endpoints"); err != nil {
			return err
		}
		endpoints, err := clusterEndpoints(c)
		if err != nil {
			return err
		}
		checks = append(checks, checkEndpoints(ctx, c.name, endpoints)...)
		return nil
	})
	if err != nil {
		return err
	}
	if f.output.JSON() {
		out := struct {
			Endpoints []endpointCheck `json:"endpoints"`
		}{Endpoints: append([]endpointCheck{}, checks...)}
		if err := flavor.WriteJSON(a.stdout, out); err != nil {
			return err
		}
	} else {
		w := a.table()
		fmt.Fprintln(w, "CLUSTER\tENDPOINT\tADDRESS\tPORT\tTCP\tTLS")
		for _, e := range checks {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s %d\t%s\t%s\n", e.Cluster, e.Endpoint, e.Address, e.PortName, e.Port, e.TCP, e.TLS)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	failed := 0
	for _, e := range checks {
		if !e.ok() {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d endpoint checks failed", failed, len(checks))
	}
	return nil
}

// namedEndpoint is an Endpoint document's name and spec.
type namedEndpoint struct {
	name string
	config.Endpoint
}

// clusterEndpoints reads the Endpoint documents of the cluster's first node, in the order of
// their names: every node of a cluster holds the same ones.
func clusterEndpoints(c *cluster) ([]namedEndpoint, error) {
	names := c.NodeNames()
	if len(names) == 0 {
		return nil, fmt.Errorf("the cluster %s has no nodes, whose config holds its Endpoint documents", c.name)
	}
	docs, err := c.Documents(names[0])
	if err != nil {
		return nil, err
	}
	var out []namedEndpoint
	for _, d := range config.Documents(docs).Of(config.CoreAPI, "Endpoint") {
		var e config.Endpoint
		if err := d.DecodeSpec(&e); err != nil {
			return nil, err
		}
		out = append(out, namedEndpoint{name: d.Name, Endpoint: e})
	}
	slices.SortFunc(out, func(a, b namedEndpoint) int { return cmp.Compare(a.name, b.name) })
	return out, nil
}

// checkEndpoints checks every port of every address of the endpoints side by side, and returns
// the checks in the order of the endpoints, their addresses and their ports.
func checkEndpoints(ctx context.Context, clusterName string, endpoints []namedEndpoint) []endpointCheck {
	var checks []endpointCheck
	for _, e := range endpoints {
		for _, addr := range e.Addresses {
			for _, p := range e.Ports {
				checks = append(checks, endpointCheck{Cluster: clusterName, Endpoint: e.name, Address: addr.Unmap().String(), PortName: p.Name, Port: p.Port, host: e.Host})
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
