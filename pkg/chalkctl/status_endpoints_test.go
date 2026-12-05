package chalkctl

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// closedPort is a port of 127.0.0.1 that nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// status --endpoints checks TCP and TLS on every port of every address of the cluster's
// Endpoints, fails when one check fails, and dials the addresses even when the Endpoint names a
// host.
func TestStatusEndpoints(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	open := srv.Listener.Addr().(*net.TCPAddr).Port
	closed := closedPort(t)
	for _, host := range []string{"", "host: api.lab.example.com, "} {
		ta := newTestApp(t)
		writeFile(t, filepath.Join(ta.dir, "cluster.yaml"), fmt.Sprintf(
			"apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: api}\nspec: {%saddresses: [127.0.0.1], ports: [{name: apiserver, port: %d}, {name: chalkd, port: %d}]}\n",
			host, open, closed))
		err := ta.run(context.Background(), []string{"status", "--fleet", ta.fleetFile, "--cluster", "lab", "--endpoints"})
		if err == nil || err.Error() != "1 of 2 endpoint checks failed" {
			t.Errorf("err = %v", err)
		}
		// The table's columns, whose widths follow the ports' numbers.
		want := [][]string{
			{"CLUSTER", "ENDPOINT", "ADDRESS", "PORT", "TCP", "TLS"},
			{"lab", "api", "127.0.0.1", "apiserver", strconv.Itoa(open), "ok", "ok"},
			{"lab", "api", "127.0.0.1", "chalkd", strconv.Itoa(closed), "refused", "-"},
		}
		if got := fieldsOf(ta.stdout.String()); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("stdout:\n%s", ta.stdout)
		}

		ta.stdout.Reset()
		if err := ta.run(context.Background(), []string{"status", "--fleet", ta.fleetFile, "--endpoints", "-o", "json"}); err == nil {
			t.Error("-o json of a failed check succeeded")
		}
		var out struct {
			Endpoints []endpointCheck `json:"endpoints"`
		}
		if err := json.Unmarshal(ta.stdout.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		wantJSON := []endpointCheck{
			{Cluster: "lab", Endpoint: "api", Address: "127.0.0.1", PortName: "apiserver", Port: uint16(open), TCP: "ok", TLS: "ok"},
			{Cluster: "lab", Endpoint: "api", Address: "127.0.0.1", PortName: "chalkd", Port: uint16(closed), TCP: "refused", TLS: "-"},
		}
		if fmt.Sprint(out.Endpoints) != fmt.Sprint(wantJSON) {
			t.Errorf("json = %+v", out.Endpoints)
		}
	}
}

// The handshake names the Endpoint's host, while the check dials its address.
func TestStatusEndpointsSendsTheHost(t *testing.T) {
	names := make(chan string, 1)
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		names <- h.ServerName
		return nil, nil
	}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	ta := newTestApp(t)
	writeFile(t, filepath.Join(ta.dir, "cluster.yaml"), fmt.Sprintf(
		"apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: api}\nspec: {host: api.lab.example.com, addresses: [127.0.0.1], ports: [{name: apiserver, port: %d}]}\n", port))
	if err := ta.run(context.Background(), []string{"status", "--fleet", ta.fleetFile, "--endpoints"}); err != nil {
		t.Fatal(err)
	}
	if got := <-names; got != "api.lab.example.com" {
		t.Errorf("server name %q, want api.lab.example.com", got)
	}
}

// A plain TCP port is reachable but speaks no TLS, which fails the check.
func TestStatusEndpointsWithoutTLS(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	ta := newTestApp(t)
	writeFile(t, filepath.Join(ta.dir, "cluster.yaml"), fmt.Sprintf(
		"apiVersion: chalkos.dev/v1alpha1\nkind: Endpoint\nmetadata: {name: web}\nspec: {addresses: [127.0.0.1], ports: [{name: http, port: %d}]}\n", port))
	if err := ta.run(context.Background(), []string{"status", "--fleet", ta.fleetFile, "--endpoints"}); err == nil {
		t.Error("a port without TLS passed")
	}
	if got := ta.stdout.String(); !strings.Contains(got, "http "+strconv.Itoa(port)) || !strings.Contains(got, "ok   failed: ") {
		t.Errorf("stdout:\n%s", got)
	}
	// --endpoints names no node.
	if err := ta.run(context.Background(), []string{"status", "n1", "--fleet", ta.fleetFile, "--endpoints"}); err == nil || !strings.Contains(err.Error(), "name no node") {
		t.Errorf("a node with --endpoints: %v", err)
	}
}

// fieldsOf is the fields of each line of out.
func fieldsOf(out string) [][]string {
	var rows [][]string
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		rows = append(rows, strings.Fields(line))
	}
	return rows
}
