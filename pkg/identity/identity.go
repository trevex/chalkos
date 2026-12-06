// Package identity holds a node's identity: the form its config translates to, which the node
// applies at boot from identity.json in its config slot. A flavor keeps no part of it: its
// services read its own kinds. It imports only the storage section of chalkos, so every package on
// the node may use it.
package identity

import (
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// Identity is the node's identity without secrets, as the node applies it.
type Identity struct {
	Hostname string `json:"hostname"`
	// Platform is the platform the node's image is built for, which its config is translated for.
	Platform string         `json:"platform"`
	Network  map[string]any `json:"network"`
	// Storage is how the node partitions, encrypts and mounts its disks.
	Storage storage.Section `json:"storage"`
}

// StaticAddresses returns the addresses of the node's networkd networks, in network name order,
// without prefix lengths.
func (id Identity) StaticAddresses() []string {
	var addrs []string
	for _, a := range id.staticAddresses() {
		addr, _, _ := strings.Cut(a, "/")
		addrs = append(addrs, addr)
	}
	return addrs
}

// StaticPrefixes returns the addresses of the node's networkd networks with their prefix lengths,
// in network name order; an address without one, or one that does not parse, is left out.
func (id Identity) StaticPrefixes() []netip.Prefix {
	var prefixes []netip.Prefix
	for _, a := range id.staticAddresses() {
		if p, err := netip.ParsePrefix(a); err == nil {
			prefixes = append(prefixes, p)
		}
	}
	return prefixes
}

// staticAddresses returns the Address= values of the node's networkd networks as written, in
// network name order.
func (id Identity) staticAddresses() []string {
	networks, _ := id.Network["networks"].(map[string]any)
	var addrs []string
	for _, name := range slices.Sorted(maps.Keys(networks)) {
		network, _ := networks[name].(map[string]any)
		list, _ := network["address"].([]any)
		for _, a := range list {
			if s, ok := a.(string); ok {
				addrs = append(addrs, s)
			}
		}
	}
	return addrs
}

// NetworkAddresses returns the [Network] Address= values of a Network document's spec, of each
// section in order: networkd's documents give a section, or a value, as one or a list of them.
// They are the only addresses that count as the node's static ones.
func NetworkAddresses(spec map[string]any) []any {
	addrs := []any{}
	for _, n := range oneOrMany(spec["network"]) {
		if m, ok := n.(map[string]any); ok && m["address"] != nil {
			addrs = append(addrs, oneOrMany(m["address"])...)
		}
	}
	return addrs
}

// oneOrMany is v as a list.
func oneOrMany(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}
	return []any{v}
}
