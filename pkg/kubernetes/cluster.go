// Package kubernetes holds a node's Kubernetes cluster settings and its Kubernetes identity.
package kubernetes

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/trevex/chalkos/pkg/dns"
	"github.com/trevex/chalkos/pkg/kubernetes/nodeip"
)

// Kinds of Kubernetes nodes.
const (
	KindControlPlane = "controlplane"
	KindWorker       = "worker"
)

// RotationTargetCAs is the group of the Kubernetes CAs, as the Kubernetes images declare it and
// chalkctl rotate <cluster>/cas rotates them together.
const RotationTargetCAs = "cas"

// CAsTarget is the rotate argument of the Kubernetes CAs of the cluster: <cluster>/cas, or cas
// alone while the cluster is not known.
func CAsTarget(cluster string) string {
	if cluster == "" {
		return RotationTargetCAs
	}
	return cluster + "/" + RotationTargetCAs
}

// Cluster is the node's Kubernetes cluster. translate.Cluster builds it from the node's
// config and the image's Kubernetes facts (image.json), and nodeconfig writes it to ClusterFile.
type Cluster struct {
	// Kind is the node's kind: KindControlPlane or KindWorker.
	Kind string `json:"kind"`
	// Endpoint is the API server's URL, such as https://10.0.0.10:6443: the host of the Endpoint
	// the Cluster document references, else its first address. Kubeconfigs name it.
	Endpoint string `json:"endpoint"`
	// EndpointAddresses are the addresses of that Endpoint, the first one first. Every dial of
	// the API server's endpoint that must not depend on DNS, such as certificate renewal, uses
	// them, and the API server's certificate holds them.
	EndpointAddresses []netip.Addr `json:"endpointAddresses"`
	// EndpointChalkdPort is the port of that Endpoint named chalkd, through which workers renew
	// their node certificates, such as a balancer's forwarded port; 0 when it declares none.
	EndpointChalkdPort uint16 `json:"endpointChalkdPort,omitempty"`
	// Version is the release of the image's kubelet, such as 1.37.1.
	Version string `json:"version"`
	// APIServerVersion is the Kubernetes version of the API server images.apiServer names, from
	// its tag without the leading v, such as 1.37.2.
	APIServerVersion               string `json:"apiServerVersion"`
	Domain                         string `json:"domain"`
	AllowSchedulingOnControlPlanes bool   `json:"allowSchedulingOnControlPlanes"`
	// IPFamilies are the address families nodes have an address of, the primary one first.
	// Empty means ipv4.
	IPFamilies []nodeip.Family `json:"ipFamilies"`
	// PodCIDRs and ServiceCIDRs are the pod and service ranges of each family, DNSIPs the cluster
	// DNS's service address and NodeCIDRMaskSizes the prefix length of each node's part of the
	// pod range. Only the entries of IPFamilies count.
	PodCIDRs          ByFamily[netip.Prefix] `json:"podCIDRs"`
	ServiceCIDRs      ByFamily[netip.Prefix] `json:"serviceCIDRs"`
	DNSIPs            ByFamily[netip.Addr]   `json:"dnsIPs"`
	NodeCIDRMaskSizes ByFamily[int]          `json:"nodeCIDRMaskSizes"`
	// NodeIP is how nodes without a fixed address pick theirs.
	NodeIP NodeIP `json:"nodeIP"`
	// Flannel is flannel's configuration when it is the pod network; nil otherwise.
	Flannel *Flannel `json:"flannel"`
	// VIP is the virtual IP one healthy control-plane node holds at a time.
	VIP VIP `json:"vip"`
	// ServiceAccount holds the settings of the cluster's service-account tokens.
	ServiceAccount ServiceAccount `json:"serviceAccount"`
	// ExtraArgs are flags of the components by component name, such as kube-apiserver or
	// kubelet: the kubelet's from the node's Node document, the others' from the Cluster document.
	// Their names are letters, digits, _, . and -, starting with a letter or digit, without the
	// leading dashes; the protected flags are refused.
	ExtraArgs map[string]map[string]string `json:"extraArgs"`
	Images    Images                       `json:"images"`
}

// ByFamily holds a value of each address family.
type ByFamily[T any] struct {
	IPv4 T `json:"ipv4"`
	IPv6 T `json:"ipv6"`
}

// Of returns the value of family f.
func (b ByFamily[T]) Of(f nodeip.Family) T {
	if f == nodeip.IPv6 {
		return b.IPv6
	}
	return b.IPv4
}

// NodeIP is how a node picks its address.
type NodeIP struct {
	// ValidSubnets are subnets in CIDR notation to pick the address from; a leading "!" excludes
	// one. Empty picks any address.
	ValidSubnets []string `json:"validSubnets"`
	// Timeout is how many seconds a node waits for its address.
	Timeout int `json:"timeout"`
}

// Flannel is how flannel connects the nodes' pods.
type Flannel struct {
	// MTU is the MTU flannel's VXLAN assumes for the network between the nodes; its VXLAN
	// devices and the pods get 50 less. Zero takes the MTU of the interface holding the node's
	// address.
	MTU int `json:"mtu"`
	// VXLANSourceSubnets are the ranges flannel's VXLAN must come from, at least one of each family
	// and none overlapping the pod or service ranges; empty takes it from any source.
	VXLANSourceSubnets []netip.Prefix `json:"vxlanSourceSubnets"`
}

// ServiceAccount holds the settings of the cluster's service-account tokens.
type ServiceAccount struct {
	// MaxTokenExpirationSeconds is the longest lifetime of a token the API server issues, from
	// MinMaxTokenExpiration to MaxMaxTokenExpiration.
	MaxTokenExpirationSeconds int64 `json:"maxTokenExpirationSeconds"`
}

// The bounds of ServiceAccount.MaxTokenExpirationSeconds, which the API server's
// --service-account-max-token-expiration takes, and its default, which is the Cluster kind's.
const (
	MinMaxTokenExpiration     = time.Hour
	MaxMaxTokenExpiration     = (1 << 32) * time.Second
	DefaultMaxTokenExpiration = time.Hour
)

// MaxTokenExpiration is the longest lifetime of a token the API server issues.
func (s ServiceAccount) MaxTokenExpiration() time.Duration {
	return time.Duration(s.MaxTokenExpirationSeconds) * time.Second
}

// VIP is the cluster's virtual IP.
type VIP struct {
	// Addresses are the virtual addresses, at most one per family; none means no virtual IP.
	Addresses []netip.Addr `json:"addresses"`
	// Mode is how the holder makes them reachable, VIPModeL2 or VIPModeRouted.
	Mode string `json:"mode"`
	// Interface is the interface that carries them on this node, from its Node document; empty
	// means the one with the node's address of their family, which a routed VIP does not allow.
	Interface string `json:"interface"`
}

// The VIP's modes.
const (
	// VIPModeL2 adds the VIPs to an interface and announces them with gratuitous ARP and
	// unsolicited neighbour advertisements.
	VIPModeL2 = "l2"
	// VIPModeRouted adds the VIPs to an interface as host addresses and announces nothing on the
	// link; a routing daemon on the node announces them.
	VIPModeRouted = "routed"
)

// ReadCluster reads and checks a cluster file.
func ReadCluster(path string) (Cluster, error) {
	return readFile(path, parseCluster)
}

// readFile reads the file at path with parse, naming path in parse's errors.
func readFile[T any](path string, parse func([]byte) (T, error)) (T, error) {
	var zero T
	data, err := os.ReadFile(path)
	if err != nil {
		return zero, err
	}
	v, err := parse(data)
	if err != nil {
		return zero, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

// parseCluster parses and checks a cluster file's contents.
func parseCluster(data []byte) (Cluster, error) {
	var c Cluster
	if err := json.Unmarshal(data, &c); err != nil {
		return Cluster{}, fmt.Errorf("parse: %w", err)
	}
	if err := c.Validate(); err != nil {
		return Cluster{}, err
	}
	return c, nil
}

// Validate checks the cluster file.
func (c Cluster) Validate() error {
	if _, err := parseEndpoint(c.Endpoint); err != nil {
		return err
	}
	if len(c.EndpointAddresses) == 0 {
		return errors.New("the endpoint has no addresses")
	}
	for _, ip := range c.EndpointAddresses {
		if !ip.IsValid() || ip.Zone() != "" {
			return fmt.Errorf("the endpoint's address %q is not an address", ip)
		}
	}
	if err := c.validateExtraArgs(); err != nil {
		return err
	}
	if c.Kind != KindControlPlane && c.Kind != KindWorker {
		return fmt.Errorf("unknown kind %q", c.Kind)
	}
	// CoreDNS's Corefile, the service account issuer and the API server's certificate take the
	// domain as written.
	if !dns.IsName(c.Domain) || strings.Contains(c.Domain, "_") {
		return fmt.Errorf("the cluster domain %q is not a lower-case DNS name without a trailing dot", c.Domain)
	}
	if _, err := nodeip.ParseFilter(c.NodeIP.ValidSubnets); err != nil {
		return fmt.Errorf("nodeIP: %w", err)
	}
	if c.NodeIP.Timeout < 0 {
		return fmt.Errorf("nodeIP: the timeout %d is negative", c.NodeIP.Timeout)
	}
	// The API server refuses to start with a cap outside these bounds. The seconds are compared
	// before they become a Duration, which a large value would overflow.
	if s := c.ServiceAccount.MaxTokenExpirationSeconds; s < int64(MinMaxTokenExpiration/time.Second) || s > int64(MaxMaxTokenExpiration/time.Second) {
		return fmt.Errorf("serviceAccount: the maximum token expiration of %d seconds is not between %d and %d, as the API server requires",
			c.ServiceAccount.MaxTokenExpirationSeconds, int64(MinMaxTokenExpiration/time.Second), int64(MaxMaxTokenExpiration/time.Second))
	}
	if err := c.validateFamilies(); err != nil {
		return err
	}
	families := c.Families()
	if err := c.validateFlannel(families); err != nil {
		return err
	}
	for _, f := range families {
		if err := c.validateRanges(f); err != nil {
			return err
		}
	}
	if err := c.validateVXLANSources(families); err != nil {
		return err
	}
	if err := c.validateVIP(families); err != nil {
		return err
	}
	return c.validateImages()
}

// validateFamilies refuses unknown families and families listed twice.
func (c Cluster) validateFamilies() error {
	for i, f := range c.IPFamilies {
		if _, err := nodeip.ParseFamily(string(f)); err != nil {
			return fmt.Errorf("ipFamilies: %w", err)
		}
		if slices.Contains(c.IPFamilies[:i], f) {
			return fmt.Errorf("ipFamilies: %s is listed twice", f)
		}
	}
	return nil
}

// validateFlannel checks flannel's MTU: pods get 50 less, which must leave them their family's
// minimum MTU, IPv6's 1280 when IPv6 is in use and IPv4's 576 otherwise.
func (c Cluster) validateFlannel(families []nodeip.Family) error {
	if c.Flannel == nil || c.Flannel.MTU == 0 {
		return nil
	}
	name, minimum := "IPv4", 576
	if slices.Contains(families, nodeip.IPv6) {
		name, minimum = "IPv6", 1280
	}
	if c.Flannel.MTU < minimum+50 {
		return fmt.Errorf("flannel: the MTU %d is below the minimum of %d: pods get 50 less, and %s needs an MTU of at least %d", c.Flannel.MTU, minimum+50, name, minimum)
	}
	return nil
}

// validateVIP checks the virtual addresses: at most one of each of the cluster's families, a
// known mode, and the endpoint's first address among them.
func (c Cluster) validateVIP(families []nodeip.Family) error {
	for _, ip := range c.VIP.Addresses {
		if !ip.IsValid() {
			return errors.New("vip: an address is empty")
		}
		if ip.Zone() != "" {
			return fmt.Errorf("vip: %q is not an address", ip)
		}
	}
	vips := c.VIPAddresses()
	if len(vips) == 0 {
		return nil
	}
	if c.VIP.Mode != VIPModeL2 && c.VIP.Mode != VIPModeRouted {
		return fmt.Errorf("vip: unknown mode %q", c.VIP.Mode)
	}
	if err := onePerFamily("vip", vips, families); err != nil {
		return err
	}
	if ip := c.EndpointAddresses[0].Unmap(); !slices.Contains(vips, ip) {
		return fmt.Errorf("vip: the endpoint %s is none of the virtual addresses", ip)
	}
	return nil
}

// Families returns the address families of the cluster's nodes, the primary one first.
func (c Cluster) Families() []nodeip.Family {
	if len(c.IPFamilies) == 0 {
		return []nodeip.Family{nodeip.IPv4}
	}
	return slices.Clone(c.IPFamilies)
}

// Primary returns the primary address family, the first of IPFamilies. Every value that exists
// for one family only, such as the kubernetes service's address, follows it.
func (c Cluster) Primary() nodeip.Family {
	return c.Families()[0]
}

// Loopback returns the primary family's loopback address. The control plane's own connections on
// a node use it:
//   - etcd's local listeners and the API server's connection to etcd;
//   - the connections of the controller-manager, the scheduler and chalkd to the API server.
func (c Cluster) Loopback() netip.Addr {
	if c.Primary() == nodeip.IPv6 {
		return netip.IPv6Loopback()
	}
	return netip.AddrFrom4([4]byte{127, 0, 0, 1})
}

// LocalAPIServer is where components on a control-plane node reach their own API server.
func (c Cluster) LocalAPIServer() string {
	return httpsURL(c.Loopback(), APIServerPort)
}

// LocalEtcd is where the API server and chalkd on a control-plane node reach its etcd member.
func (c Cluster) LocalEtcd() string {
	return EtcdClientURL(c.Loopback())
}

// VIPAddresses returns the virtual addresses, IPv4-mapped ones in their IPv4 form.
func (c Cluster) VIPAddresses() []netip.Addr {
	var vips []netip.Addr
	for _, ip := range c.VIP.Addresses {
		vips = append(vips, ip.Unmap())
	}
	return vips
}

// parseEndpoint reads an endpoint, an https URL with a host.
func parseEndpoint(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, fmt.Errorf("endpoint %q is not an https URL", endpoint)
	}
	return u, nil
}

// EndpointHost returns the host of the endpoint's URL, its DNS name or its first address. It is
// empty for an endpoint Validate refuses.
func (c Cluster) EndpointHost() string {
	u, err := parseEndpoint(c.Endpoint)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// APIServerServiceIP returns the first address of the primary family's service range, which
// the kubernetes service gets: the API server creates it in that family alone.
func (c Cluster) APIServerServiceIP() netip.Addr {
	return c.ServiceCIDRs.Of(c.Primary()).Masked().Addr().Next()
}

// EndpointAddressList returns the endpoint's addresses, IPv4-mapped ones in their IPv4 form.
func (c Cluster) EndpointAddressList() []netip.Addr {
	out := make([]netip.Addr, len(c.EndpointAddresses))
	for i, ip := range c.EndpointAddresses {
		out[i] = ip.Unmap()
	}
	return out
}

// EndpointName returns the endpoint's DNS name, empty when its URL names an address.
func (c Cluster) EndpointName() string {
	host := c.EndpointHost()
	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	return host
}

// EndpointDialURL is the endpoint's URL with its first address in place of its host: where
// chalkd dials the API server at the endpoint, so the join needs no DNS. The API server's
// certificate holds every address of the endpoint. It is the URL itself without addresses.
func (c Cluster) EndpointDialURL() string {
	u, err := parseEndpoint(c.Endpoint)
	if err != nil || len(c.EndpointAddresses) == 0 {
		return c.Endpoint
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return "https://" + net.JoinHostPort(c.EndpointAddresses[0].Unmap().String(), port)
}
