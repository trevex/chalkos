// Package identity holds a node's identity: the form its config translates to, which the node
// applies at boot from identity.json in its config slot. Each flavor keeps an opaque part below
// Flavors. It imports only the storage section of chalkos, so every package on the node may use it.
package identity

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/trevex/chalkos/pkg/storage"
)

// Identity is the node's identity without secrets, as the node applies it.
type Identity struct {
	Hostname string `json:"hostname"`
	// Platform is the platform the node's image is built for, which its config is translated for.
	Platform string         `json:"platform"`
	Network  map[string]any `json:"network"`
	// Storage is how the node partitions, encrypts and mounts its disks.
	Storage storage.Section `json:"storage"`
	// Flavors are the parts of the identity the image's flavors add, by flavor name; a flavor that
	// adds nothing has no entry. The JSON key stays layers, the key of the identities nodes
	// already keep in their config slots.
	Flavors map[string]json.RawMessage `json:"layers"`
}

// SetFlavor stores v as the part of the flavor called name, replacing what the flavor had. It
// refuses a v that encodes as null, such as a nil pointer: a flavor without a part has no entry.
func (id *Identity) SetFlavor(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("the identity's %s part: %w", name, err)
	}
	if string(data) == "null" {
		return fmt.Errorf("the identity's %s part is null; a flavor without a part sets none", name)
	}
	if id.Flavors == nil {
		id.Flavors = map[string]json.RawMessage{}
	}
	id.Flavors[name] = data
	return nil
}

// Flavor decodes the part of the flavor called name into v and tells whether the identity has
// one; v stays as it is when it has none.
func (id Identity) Flavor(name string, v any) (bool, error) {
	data, ok := id.Flavors[name]
	if !ok {
		return false, nil
	}
	if err := json.Unmarshal(data, v); err != nil {
		return true, fmt.Errorf("the identity's %s part: %w", name, err)
	}
	return true, nil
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
