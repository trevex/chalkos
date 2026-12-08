package bringup_test

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/sdk/bringup"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
)

// ClusterEndpoints reads the Endpoint documents of the cluster's first node.
func TestClusterEndpoints(t *testing.T) {
	got, err := bringup.ClusterEndpoints(delivertest.Cluster(t, "n1", "n2"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "api" || len(got[0].Ports) != 2 || got[0].Addresses[0] != netip.MustParseAddr("10.0.0.10") {
		t.Errorf("endpoints = %+v", got)
	}
	if _, err := bringup.ClusterEndpoints(deliver.NewCluster(nil, nil, nil, nil)); err == nil || !strings.Contains(err.Error(), "has no nodes, whose config holds its Endpoint documents") {
		t.Errorf("a cluster without nodes: %v", err)
	}
}

// CheckEndpoints checks each port of each address: a TLS listener answers, a closed port is
// refused.
func TestCheckEndpoints(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	open := srv.Listener.Addr().(*net.TCPAddr).Port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	e := bringup.Endpoint{Name: "api", Endpoint: config.Endpoint{
		Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
		Ports:     []config.Port{{Name: "apiserver", Port: uint16(open)}, {Name: "chalkd", Port: uint16(closed)}},
	}}
	got := bringup.CheckEndpoints(t.Context(), "lab", []bringup.Endpoint{e})
	want := []bringup.EndpointCheck{
		{Cluster: "lab", Endpoint: "api", Address: "127.0.0.1", PortName: "apiserver", Port: uint16(open), TCP: "ok", TLS: "ok"},
		{Cluster: "lab", Endpoint: "api", Address: "127.0.0.1", PortName: "chalkd", Port: uint16(closed), TCP: "refused", TLS: "-"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("checks = %+v, want %+v", got, want)
	}
	if !got[0].OK() || got[1].OK() {
		t.Errorf("OK = %v, %v", got[0].OK(), got[1].OK())
	}
}
