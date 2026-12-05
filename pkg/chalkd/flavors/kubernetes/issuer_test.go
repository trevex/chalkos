package kubernetes

import (
	"net/netip"
	"testing"

	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/kubetest"
)

// A worker renews through chalkd at the endpoint's first address, also when the endpoint has a
// host name, which renewal never resolves.
func TestRenewalDialsAnEndpointAddress(t *testing.T) {
	for _, endpoint := range []string{"https://192.168.1.10:6443", "https://k8s.example.com:6443"} {
		c := kubetest.Cluster(k8s.KindWorker, func(c *k8s.Cluster) {
			c.Endpoint = endpoint
			c.EndpointAddresses = []netip.Addr{netip.MustParseAddr("192.168.1.10")}
		})
		if got := renewalAddress(c); got != "192.168.1.10:50000" {
			t.Errorf("endpoint %s: renewal dials %s, want 192.168.1.10:50000", endpoint, got)
		}
		// An Endpoint that declares chalkd elsewhere, such as a balancer's forwarded port.
		c.EndpointChalkdPort = 30500
		if got := renewalAddress(c); got != "192.168.1.10:30500" {
			t.Errorf("endpoint %s with chalkd at 30500: renewal dials %s", endpoint, got)
		}
	}
}
