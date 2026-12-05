package translate

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/nodeip"
)

// Cluster builds and checks the cluster from the Node, Cluster and, on a flannel image, Flannel
// documents, which carry their schema defaults. It keeps only the values of the cluster's
// families; errors name the failing document.
func Cluster(docs config.Documents, img kubernetes.Image) (kubernetes.Cluster, error) {
	nodeDoc, ok := docs.Single(API, "Node")
	if !ok {
		return kubernetes.Cluster{}, errors.New("no Node: the config of a node whose image runs Kubernetes holds one Node document")
	}
	var node nodeSpec
	if err := nodeDoc.DecodeSpec(&node); err != nil {
		return kubernetes.Cluster{}, err
	}
	kdoc, ok := docs.Single(API, "Cluster")
	if !ok {
		return kubernetes.Cluster{}, errors.New("no Cluster: the config of a node whose image runs Kubernetes holds one Cluster document")
	}
	var k clusterSpec
	if err := kdoc.DecodeSpec(&k); err != nil {
		return kubernetes.Cluster{}, err
	}
	endpoint, err := k.endpoint(docs)
	if err != nil {
		return kubernetes.Cluster{}, fmt.Errorf("%s: %w", kdoc, err)
	}
	c := kubernetes.Cluster{
		Kind:                           node.Type,
		Endpoint:                       endpoint.url,
		EndpointAddresses:              endpoint.addresses,
		EndpointChalkdPort:             endpoint.chalkdPort,
		Version:                        img.Version,
		Images:                         k.Images.images(),
		Domain:                         k.Domain,
		AllowSchedulingOnControlPlanes: k.AllowSchedulingOnControlPlanes,
		NodeIP:                         k.NodeIP,
		VIP:                            kubernetes.VIP{Mode: k.VIP.Mode, Interface: deref(node.VIP.Interface)},
		ServiceAccount:                 k.ServiceAccount,
		ExtraArgs:                      maps.Clone(k.ExtraArgs),
	}
	// A reference without a version tag is refused by the schema and by Validate, which names it.
	if v, err := c.Images.APIServerVersion(); err == nil {
		c.APIServerVersion = v.Release()
	}
	// The kubelet's flags are the node's own, which the Node document names.
	if err := kubernetes.ValidateFlags("kubelet", node.KubeletExtraArgs); err != nil {
		return kubernetes.Cluster{}, fmt.Errorf("%s: kubeletExtraArgs: %w", nodeDoc, err)
	}
	if c.ExtraArgs == nil {
		c.ExtraArgs = map[string]map[string]string{}
	}
	c.ExtraArgs["kubelet"] = node.KubeletExtraArgs
	// Only control planes hold the VIP, so an interface for it on a worker is a mistake.
	if node.Type == kubernetes.KindWorker && node.VIP.Interface != nil {
		return kubernetes.Cluster{}, fmt.Errorf("%s: vip.interface: only control planes hold the VIP; leave it null on a worker", nodeDoc)
	}
	k.setFamilies(&c)
	c.VIP.Addresses = endpoint.vips
	// On a flannel image the cluster runs flannel, with its defaults unless a Flannel document
	// gives its settings, and the Cluster document names its image.
	if img.CNI == kubernetes.CNIFlannel {
		c.Flannel = &kubernetes.Flannel{VXLANSourceSubnets: []netip.Prefix{}}
	}
	if err := c.Validate(); err != nil {
		return kubernetes.Cluster{}, fmt.Errorf("%s: %w", kdoc, err)
	}
	if d, ok := docs.Single(API, "Flannel"); ok && c.Flannel != nil {
		var f flannelSpec
		if err := d.DecodeSpec(&f); err != nil {
			return kubernetes.Cluster{}, err
		}
		if f.MTU != nil {
			c.Flannel.MTU = *f.MTU
		}
		c.Flannel.VXLANSourceSubnets = f.VXLANSourceSubnets
		// The cluster with flannel's defaults is valid by now, so what fails is the Flannel
		// document's MTU or VXLAN sources, checked against the Cluster document's families and
		// ranges.
		if err := c.Validate(); err != nil {
			return kubernetes.Cluster{}, fmt.Errorf("%s: %w", d, err)
		}
	}
	return c, nil
}

// setFamilies sets the cluster's families and the ranges and DNS addresses of these families from
// the spec. A cluster file holds the per-family values of the families in use alone, so
// the values of the other families stay unset; Cluster.Validate checks those in use.
func (k clusterSpec) setFamilies(c *kubernetes.Cluster) {
	c.IPFamilies = k.IPFamilies
	for _, f := range c.Families() {
		service := k.ServiceCIDRs.Of(f)
		dns := dnsIP(k.DNSIPs.Of(f), service)
		if f == nodeip.IPv4 {
			c.PodCIDRs.IPv4, c.ServiceCIDRs.IPv4, c.DNSIPs.IPv4 = k.PodCIDRs.IPv4, service, dns
			c.NodeCIDRMaskSizes.IPv4 = k.NodeCIDRMaskSizes.IPv4
		} else {
			c.PodCIDRs.IPv6, c.ServiceCIDRs.IPv6, c.DNSIPs.IPv6 = k.PodCIDRs.IPv6, service, dns
			c.NodeCIDRMaskSizes.IPv6 = k.NodeCIDRMaskSizes.IPv6
		}
	}
}

// resolvedEndpoint is what the Endpoints a Cluster references give: the API server's URL, the
// addresses of its Endpoint and the VIP's addresses, none without a VIP.
type resolvedEndpoint struct {
	// chalkdPort is the port the Endpoint declares as chalkd; 0 when it declares none.
	chalkdPort uint16
	url        string
	addresses  []netip.Addr
	vips       []netip.Addr
}

// endpoint resolves the Cluster's endpoint and VIP references against the Endpoint documents
// among docs.
func (k clusterSpec) endpoint(docs config.Documents) (resolvedEndpoint, error) {
	ref := k.Endpoint.EndpointRef
	e, err := docs.Endpoint(ref.Name)
	if err != nil {
		return resolvedEndpoint{}, fmt.Errorf("spec.endpoint: %w", err)
	}
	if ref.Port == "" {
		return resolvedEndpoint{}, fmt.Errorf("spec.endpoint names no port of Endpoint %s; name the API server's port", ref.Name)
	}
	url, err := e.URL(ref)
	if err != nil {
		return resolvedEndpoint{}, fmt.Errorf("spec.endpoint: %w", err)
	}
	r := resolvedEndpoint{url: url, addresses: e.Addresses}
	r.chalkdPort, _ = e.Port("chalkd")
	if v := k.VIP.EndpointRef; v != nil {
		vip, err := docs.Endpoint(v.Name)
		if err != nil {
			return resolvedEndpoint{}, fmt.Errorf("spec.vip: %w", err)
		}
		r.vips = vip.Addresses
	}
	return r, nil
}

// dnsIP is the DNS address given, or the 10th address of the service range, which kubeadm gives
// the cluster DNS.
func dnsIP(given *netip.Addr, service netip.Prefix) netip.Addr {
	if given != nil {
		return *given
	}
	a := service.Masked().Addr()
	for range 10 {
		a = a.Next()
	}
	return a
}

// SandboxImage returns the pod sandbox's image the Cluster document names; "" without a Cluster
// document, as before a node's first config.
func SandboxImage(docs config.Documents) (string, error) {
	d, ok := docs.Single(API, "Cluster")
	if !ok {
		return "", nil
	}
	var k clusterSpec
	if err := d.DecodeSpec(&k); err != nil {
		return "", err
	}
	return k.Images.Pause, nil
}

// MaxTokenExpiration returns the longest lifetime of a service-account token the Cluster document
// allows; the Cluster kind's default without a Cluster document or without the field, as in an
// fleet documents' document, which carries no schema defaults. Several Cluster documents are
// refused, as none of them is the cluster's.
func MaxTokenExpiration(docs config.Documents) (time.Duration, error) {
	clusters := docs.Of(API, "Cluster")
	switch len(clusters) {
	case 0:
		return kubernetes.DefaultMaxTokenExpiration, nil
	case 1:
	default:
		return 0, fmt.Errorf("%d Cluster documents: a node's config holds one", len(clusters))
	}
	var k clusterSpec
	if err := clusters[0].DecodeSpec(&k); err != nil {
		return 0, err
	}
	if k.ServiceAccount.MaxTokenExpirationSeconds == 0 {
		return kubernetes.DefaultMaxTokenExpiration, nil
	}
	return k.ServiceAccount.MaxTokenExpiration(), nil
}

// AddonObjects returns the objects of the Addon documents, in the order of the documents' names
// and each document's own order: the objects the control planes apply after chalkos's. It refuses
// an object whose apiVersion is not written as Kubernetes writes it, such as /v1 for v1, so an
// object reaches the API server in the spelling redaction and readers expect.
func AddonObjects(docs config.Documents) ([]map[string]any, error) {
	addons := docs.Of(API, "Addon")
	slices.SortStableFunc(addons, func(a, b config.Document) int { return cmp.Compare(a.Name, b.Name) })
	var out []map[string]any
	for _, d := range addons {
		var spec addonSpec
		if err := d.DecodeSpec(&spec); err != nil {
			return nil, err
		}
		for i, o := range spec.Objects {
			apiVersion, _ := o["apiVersion"].(string)
			gv, err := schema.ParseGroupVersion(apiVersion)
			if err != nil {
				return nil, fmt.Errorf("%s: objects[%d].apiVersion: %w", d, i, err)
			}
			if gv.String() != apiVersion {
				return nil, fmt.Errorf("%s: objects[%d].apiVersion: write %q as %q", d, i, apiVersion, gv.String())
			}
		}
		out = append(out, spec.Objects...)
	}
	return out, nil
}
