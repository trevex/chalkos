package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
)

// Endpoint is a core Endpoint document's spec: a named address with ports, which fields of other
// kinds reference with an endpointRef.
type Endpoint struct {
	// Host is the endpoint's DNS name, empty when the endpoint is named by its addresses. URLs
	// name it; every dial uses the addresses.
	Host      string       `json:"host,omitempty"`
	Addresses []netip.Addr `json:"addresses"`
	Ports     []Port       `json:"ports,omitempty"`
}

// Port is a named port of an Endpoint.
type Port struct {
	Name string `json:"name"`
	Port uint16 `json:"port"`
}

// EndpointRef is the value of an endpointRef field: an Endpoint's name and, optionally, the name
// of one of its ports.
type EndpointRef struct {
	Name string `json:"name"`
	Port string `json:"port,omitempty"`
}

// Endpoint is the Endpoint document of the name among docs.
func (docs Documents) Endpoint(name string) (Endpoint, error) {
	for _, d := range docs.Of(CoreAPI, "Endpoint") {
		if d.Name != name {
			continue
		}
		var e Endpoint
		if err := d.DecodeSpec(&e); err != nil {
			return Endpoint{}, err
		}
		if len(e.Addresses) == 0 {
			return Endpoint{}, fmt.Errorf("Endpoint %s has no addresses", name)
		}
		return e, nil
	}
	return Endpoint{}, fmt.Errorf("Endpoint %q does not exist", name)
}

// Port returns the number of the port of the name, and whether the endpoint has it.
func (e Endpoint) Port(name string) (uint16, bool) {
	for _, p := range e.Ports {
		if p.Name == name {
			return p.Port, true
		}
	}
	return 0, false
}

// URL is the https URL of the endpoint at the port ref names: its host, else its first address.
func (e Endpoint) URL(ref EndpointRef) (string, error) {
	if ref.Port == "" {
		return "", fmt.Errorf("names no port of Endpoint %s", ref.Name)
	}
	port, ok := e.Port(ref.Port)
	if !ok {
		return "", fmt.Errorf("Endpoint %q has no port %q", ref.Name, ref.Port)
	}
	host := e.Host
	if host == "" {
		if len(e.Addresses) == 0 {
			return "", errors.New("the endpoint has no addresses")
		}
		host = e.Addresses[0].Unmap().String()
	}
	return "https://" + net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}
