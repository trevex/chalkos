package config

import (
	"net/netip"
	"testing"
)

// URL names the endpoint's host when it has one, else its first address, at the port the
// reference names.
func TestEndpointURL(t *testing.T) {
	addrs := []netip.Addr{netip.MustParseAddr("192.168.1.10")}
	ports := []Port{{"apiserver", 6443}}
	for _, tc := range []struct {
		name     string
		endpoint Endpoint
		ref      EndpointRef
		want     string
		err      string
	}{
		{"an address", Endpoint{Addresses: addrs, Ports: ports}, EndpointRef{"api", "apiserver"}, "https://192.168.1.10:6443", ""},
		{"a host", Endpoint{Host: "api.lab.example.com", Addresses: addrs, Ports: ports}, EndpointRef{"api", "apiserver"}, "https://api.lab.example.com:6443", ""},
		{"IPv6", Endpoint{Addresses: []netip.Addr{netip.MustParseAddr("fd00::10")}, Ports: ports}, EndpointRef{"api", "apiserver"}, "https://[fd00::10]:6443", ""},
		{"no port named", Endpoint{Addresses: addrs, Ports: ports}, EndpointRef{Name: "api"}, "", "names no port of Endpoint api"},
		{"no such port", Endpoint{Addresses: addrs, Ports: ports}, EndpointRef{"api", "chalkd"}, "", `Endpoint "api" has no port "chalkd"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.endpoint.URL(tc.ref)
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("URL = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// An Endpoint document decodes with and without its host.
func TestEndpointDecodesHost(t *testing.T) {
	docs := parseAll(t, endpointOf("named", "{host: api.lab.example.com, addresses: [192.168.1.10], ports: [{name: apiserver, port: 6443}]}")+
		endpointOf("bare", "{addresses: [192.168.1.10]}"))
	named, err := docs.Endpoint("named")
	if err != nil || named.Host != "api.lab.example.com" || len(named.Ports) != 1 || named.Ports[0] != (Port{"apiserver", 6443}) {
		t.Errorf("named = %+v, %v", named, err)
	}
	bare, err := docs.Endpoint("bare")
	if err != nil || bare.Host != "" || bare.Addresses[0] != netip.MustParseAddr("192.168.1.10") {
		t.Errorf("bare = %+v, %v", bare, err)
	}
	if _, err := docs.Endpoint("none"); err == nil || err.Error() != `Endpoint "none" does not exist` {
		t.Errorf("missing: %v", err)
	}
}
