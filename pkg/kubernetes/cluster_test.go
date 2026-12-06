package kubernetes

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/kubernetes/nodeip"
)

const clusterJSON = `{
  "kind": "controlplane",
  "endpoint": "https://10.0.0.10:6443",
  "endpointAddresses": ["10.0.0.10"],
  "version": "1.37.1",
  "apiServerVersion": "1.37.1",
  "podCIDRs": {"ipv4": "10.244.0.0/16", "ipv6": "fd00:10:244::/56"},
  "serviceCIDRs": {"ipv4": "10.96.0.0/12", "ipv6": "fd00:10:96::/112"},
  "dnsIPs": {"ipv4": "10.96.0.10", "ipv6": "fd00:10:96::a"},
  "nodeCIDRMaskSizes": {"ipv4": 24, "ipv6": 64},
  "domain": "cluster.local",
  "allowSchedulingOnControlPlanes": false,
  "serviceAccount": {"maxTokenExpirationSeconds": 3600},
  "nodeIP": {"validSubnets": ["10.0.0.0/8", "!10.0.0.10/32"], "timeout": 300},
  "extraArgs": {"kube-apiserver": {"v": "2"}},
  "images": {"etcd": "registry.k8s.io/etcd:3.7.0-0", "kubeAPIServer": "registry.k8s.io/kube-apiserver:v1.37.1",
    "kubeControllerManager": "registry.k8s.io/kube-controller-manager:v1.37.1", "kubeScheduler": "registry.k8s.io/kube-scheduler:v1.37.1",
    "kubeProxy": "registry.k8s.io/kube-proxy:v1.37.1", "coredns": "registry.k8s.io/coredns/coredns:v1.14.6",
    "pause": "registry.k8s.io/pause:3.10.2"}
}`

// flannelImage is the image of a cluster with flannel.
const flannelImage = "ghcr.io/flannel-io/flannel:v0.28.9"

// mustAddrs parses the addresses.
func mustAddrs(list ...string) []netip.Addr {
	var out []netip.Addr
	for _, s := range list {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

// mustPrefixes parses the ranges.
func mustPrefixes(list ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadCluster(t *testing.T) {
	c, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != KindControlPlane || c.ExtraArgs["kube-apiserver"]["v"] != "2" || c.Images.Etcd != "registry.k8s.io/etcd:3.7.0-0" || c.NodeIP.Timeout != 300 {
		t.Errorf("cluster = %+v", c)
	}
	if host := c.EndpointHost(); host != "10.0.0.10" {
		t.Errorf("EndpointHost() = %q", host)
	}
	if ip := c.APIServerServiceIP(); ip != netip.MustParseAddr("10.96.0.1") {
		t.Errorf("APIServerServiceIP() = %v", ip)
	}
}

func TestClusterRanges(t *testing.T) {
	c, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		families       []nodeip.Family
		primary        nodeip.Family
		pods, services string
		apiServerSvcIP string
		localEtcd      string
	}{
		{[]nodeip.Family{"ipv4"}, nodeip.IPv4, "10.244.0.0/16", "10.96.0.0/12", "10.96.0.1", "https://127.0.0.1:2379"},
		{[]nodeip.Family{"ipv4", "ipv6"}, nodeip.IPv4, "10.244.0.0/16 fd00:10:244::/56", "10.96.0.0/12 fd00:10:96::/112", "10.96.0.1", "https://127.0.0.1:2379"},
		{[]nodeip.Family{"ipv6", "ipv4"}, nodeip.IPv6, "fd00:10:244::/56 10.244.0.0/16", "fd00:10:96::/112 10.96.0.0/12", "fd00:10:96::1", "https://[::1]:2379"},
		{[]nodeip.Family{"ipv6"}, nodeip.IPv6, "fd00:10:244::/56", "fd00:10:96::/112", "fd00:10:96::1", "https://[::1]:2379"},
	} {
		c := c
		c.IPFamilies = tc.families
		if err := c.Validate(); err != nil {
			t.Errorf("%v: %v", tc.families, err)
		}
		if got := c.Primary(); got != tc.primary {
			t.Errorf("%v: Primary() = %s", tc.families, got)
		}
		if pods := c.PodCIDRList(); fmt.Sprint(pods) != "["+tc.pods+"]" {
			t.Errorf("%v: PodCIDRList() = %v", tc.families, pods)
		}
		if services := c.ServiceCIDRList(); fmt.Sprint(services) != "["+tc.services+"]" {
			t.Errorf("%v: ServiceCIDRList() = %v", tc.families, services)
		}
		if ip := c.APIServerServiceIP(); ip != netip.MustParseAddr(tc.apiServerSvcIP) {
			t.Errorf("%v: APIServerServiceIP() = %v", tc.families, ip)
		}
		if got := c.LocalEtcd(); got != tc.localEtcd {
			t.Errorf("%v: LocalEtcd() = %s", tc.families, got)
		}
		if got, want := c.LocalAPIServer(), strings.TrimSuffix(tc.localEtcd, "2379")+"6443"; got != want {
			t.Errorf("%v: LocalAPIServer() = %s, want %s", tc.families, got, want)
		}
	}

	// The checks of kubeadm, per family, naming the option and the value.
	for _, tc := range []struct {
		family string
		edit   func(c *Cluster)
		want   string
	}{
		{"ipv4", func(c *Cluster) { c.PodCIDRs.IPv4 = netip.Prefix{} }, "podCIDRs.ipv4 is not set"},
		{"ipv4", func(c *Cluster) { c.PodCIDRs.IPv4 = netip.MustParsePrefix("fd00:10:244::/56") }, "podCIDRs.ipv4 fd00:10:244::/56 is not an ipv4 range"},
		{"ipv6", func(c *Cluster) { c.ServiceCIDRs.IPv6 = netip.MustParsePrefix("10.96.0.0/12") }, "serviceCIDRs.ipv6 10.96.0.0/12 is not an ipv6 range"},
		{"ipv6", func(c *Cluster) { c.PodCIDRs.IPv6 = netip.MustParsePrefix("::ffff:10.244.0.0/112") }, "podCIDRs.ipv6 ::ffff:10.244.0.0/112 is an IPv4-mapped IPv6 range"},
		{"ipv4", func(c *Cluster) { c.ServiceCIDRs.IPv4 = netip.MustParsePrefix("10.96.0.1/12") }, "serviceCIDRs.ipv4 10.96.0.1/12 has host bits set; write 10.96.0.0/12"},
		{"ipv4", func(c *Cluster) { c.ServiceCIDRs.IPv4 = netip.MustParsePrefix("10.244.128.0/20") }, "podCIDRs.ipv4 10.244.0.0/16 and serviceCIDRs.ipv4 10.244.128.0/20 overlap"},
		{"ipv6", func(c *Cluster) { c.PodCIDRs.IPv6 = netip.MustParsePrefix("fd00:10::/32") }, "podCIDRs.ipv6 fd00:10::/32 and serviceCIDRs.ipv6 fd00:10:96::/112 overlap"},
		{"ipv4", func(c *Cluster) { c.ServiceCIDRs.IPv4 = netip.MustParsePrefix("10.96.0.0/11") }, "serviceCIDRs.ipv4 10.96.0.0/11 holds more than 2^20 addresses; use a prefix of /12 or longer"},
		{"ipv6", func(c *Cluster) { c.ServiceCIDRs.IPv6 = netip.MustParsePrefix("fd00:10:96::/107") }, "serviceCIDRs.ipv6 fd00:10:96::/107 holds more than 2^20 addresses; use a prefix of /108 or longer"},
		{"ipv4", func(c *Cluster) { c.NodeCIDRMaskSizes.IPv4 = 16 }, "nodeCIDRMaskSizes.ipv4 16 must be longer than the prefix of podCIDRs.ipv4 10.244.0.0/16, by at most 16 bits"},
		{"ipv4", func(c *Cluster) { c.NodeCIDRMaskSizes.IPv4 = 33 }, "nodeCIDRMaskSizes.ipv4 33 is longer than an ipv4 address"},
		{"ipv4", func(c *Cluster) {
			c.PodCIDRs.IPv4 = netip.MustParsePrefix("10.244.0.0/20")
			c.NodeCIDRMaskSizes.IPv4 = 33
		}, "nodeCIDRMaskSizes.ipv4 33 is longer than an ipv4 address"},
		{"ipv6", func(c *Cluster) {
			c.PodCIDRs.IPv6 = netip.MustParsePrefix("fd00:10:244::/120")
			c.NodeCIDRMaskSizes.IPv6 = 129
		}, "nodeCIDRMaskSizes.ipv6 129 is longer than an ipv6 address"},
		{"ipv6", func(c *Cluster) { c.NodeCIDRMaskSizes.IPv6 = 73 }, "nodeCIDRMaskSizes.ipv6 73 must be longer than the prefix of podCIDRs.ipv6 fd00:10:244::/56, by at most 16 bits"},
		{"ipv6", func(c *Cluster) { c.NodeCIDRMaskSizes.IPv6 = 0 }, "nodeCIDRMaskSizes.ipv6 0 must be longer"},
		{"ipv4", func(c *Cluster) { c.DNSIPs.IPv4 = netip.Addr{} }, "dnsIPs.ipv4 is not set"},
		{"ipv6", func(c *Cluster) { c.DNSIPs.IPv6 = netip.MustParseAddr("fd00:10:96::a%eth0") }, `dnsIPs.ipv6 "fd00:10:96::a%eth0" is not an address in serviceCIDRs.ipv6 fd00:10:96::/112`},
		{"ipv4", func(c *Cluster) { c.DNSIPs.IPv4 = netip.MustParseAddr("10.112.0.10") }, `dnsIPs.ipv4 "10.112.0.10" is not an address in serviceCIDRs.ipv4 10.96.0.0/12`},
		{"ipv6", func(c *Cluster) { c.DNSIPs.IPv6 = netip.MustParseAddr("10.96.0.10") }, `dnsIPs.ipv6 "10.96.0.10" is not an address in serviceCIDRs.ipv6 fd00:10:96::/112`},
		{"ipv4", func(c *Cluster) { c.DNSIPs.IPv4 = netip.MustParseAddr("10.96.0.1") }, "dnsIPs.ipv4 10.96.0.1 is the network address of serviceCIDRs.ipv4 10.96.0.0/12 or the kubernetes service's address"},
		{"ipv6", func(c *Cluster) { c.DNSIPs.IPv6 = netip.MustParseAddr("fd00:10:96::") }, "dnsIPs.ipv6 fd00:10:96:: is the network address"},
	} {
		bad := c
		bad.IPFamilies = []nodeip.Family{"ipv4", "ipv6"}
		tc.edit(&bad)
		if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Validate() = %v, want %q", err, tc.want)
		}
		// Only the entries of the cluster's families count.
		other := map[string]nodeip.Family{"ipv4": "ipv6", "ipv6": "ipv4"}[tc.family]
		bad.IPFamilies = []nodeip.Family{other}
		if err := bad.Validate(); err != nil {
			t.Errorf("an %s cluster refused the %s entries: %v", other, tc.family, err)
		}
	}
}

func TestClusterValidate(t *testing.T) {
	valid, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(c *Cluster){
		"kind":     func(c *Cluster) { c.Kind = "etcd" },
		"endpoint": func(c *Cluster) { c.Endpoint = "http://10.0.0.10:6443" },
		"domain":   func(c *Cluster) { c.Domain = "" },
		// CoreDNS's Corefile, the issuer and the certificate take the domain as written.
		"upper-case domain":          func(c *Cluster) { c.Domain = "Cluster.local" },
		"domain with the root's dot": func(c *Cluster) { c.Domain = "cluster.local." },
		"domain with a space":        func(c *Cluster) { c.Domain = "a b" },
		"domain with a brace":        func(c *Cluster) { c.Domain = "a}" },
		"domain with an underscore":  func(c *Cluster) { c.Domain = "a_b.local" },
		"validSubnets":               func(c *Cluster) { c.NodeIP.ValidSubnets = []string{"10.0.0.0"} },
		"timeout":                    func(c *Cluster) { c.NodeIP.Timeout = -1 },
		// The API server takes a cap from an hour to 2^32 seconds.
		"token cap below an hour": func(c *Cluster) { c.ServiceAccount.MaxTokenExpirationSeconds = 3599 },
		"token cap above 2^32 s":  func(c *Cluster) { c.ServiceAccount.MaxTokenExpirationSeconds = 1<<32 + 1 },
		// It wraps to about an hour as a Duration.
		"token cap overflowing a Duration": func(c *Cluster) { c.ServiceAccount.MaxTokenExpirationSeconds = 18446747674 },
		"extend-token-expiration": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {"service-account-extend-token-expiration": "true"}}
		},
		"max-token-expiration": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {"service-account-max-token-expiration": "48h"}}
		},
		"flannel MTU": func(c *Cluster) { c.Flannel, c.Images.Flannel = &Flannel{MTU: -1}, flannelImage },
		// Pods get 50 less than flannel's MTU, which must leave them IPv4's minimum of 576, or
		// IPv6's of 1280 with IPv6 in use (clusterJSON lists no families, so IPv4 alone).
		"flannel MTU below IPv4's minimum": func(c *Cluster) { c.Flannel, c.Images.Flannel = &Flannel{MTU: 625}, flannelImage },
		"flannel MTU below IPv6's minimum": func(c *Cluster) {
			c.IPFamilies = []nodeip.Family{"ipv4", "ipv6"}
			c.Flannel, c.Images.Flannel = &Flannel{MTU: 1329}, flannelImage
		},
		// The kubelet's flags reach it through an environment variable that ExecStart splits at
		// whitespace.
		"kubelet flag with a space": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kubelet": {"eviction-hard": "a=b c=d"}}
		},
		"kubelet flag with a newline": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kubelet": {"v": "2\nX=1"}}
		},
		// systemd's environment files drop backslashes.
		"kubelet flag with a backslash": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kubelet": {"eviction-hard": `a=b\c`}}
		},
		// These flags decide who may do what; chalkos sets them.
		"authorization-mode": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {"authorization-mode": "AlwaysAllow"}}
		},
		"anonymous-auth": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {"anonymous-auth": "true"}}
		},
		"authentication-config": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {"authentication-config": "/tmp/a.json"}}
		},
		"enable-bootstrap-token-auth": func(c *Cluster) {
			c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {"enable-bootstrap-token-auth": "true"}}
		},
	} {
		c := valid
		edit(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The kubelet's extra flags come after chalkos's own, so they would override where it finds its
// configuration, credentials and credential provider, the node's name, addresses, provider ID,
// labels and taints, and who may use its API. The components take _ for - anywhere in a name, so
// the names are refused in either spelling; one flag of each list stands for the others.
func TestClusterValidateRefusesProtectedFlags(t *testing.T) {
	valid, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	// withUnderscores adds the first flag again with _ for every -.
	withUnderscores := func(flags ...string) []string {
		return append(slices.Clone(flags), strings.ReplaceAll(flags[0], "-", "_"))
	}
	// Written out rather than read from protectedKubeletFlags, so a flag dropped from it fails
	// here.
	for _, name := range withUnderscores(
		"anonymous-auth", "authentication-token-webhook", "authorization-mode", "bootstrap-kubeconfig",
		"cert-dir", "client-ca-file", "config", "config-dir", "hostname-override",
		"image-credential-provider-bin-dir", "image-credential-provider-config", "kubeconfig", "node-ip",
		"node-labels", "pod-manifest-path", "provider-id", "read-only-port", "register-with-taints",
		"rotate-certificates", "tls-cert-file", "tls-private-key-file",
	) {
		c := valid
		c.ExtraArgs = map[string]map[string]string{"kubelet": {"v": "2", name: "x"}}
		err := c.Validate()
		if want := "extraArgs: kubelet --" + name + " is set by chalkos and cannot be overridden"; err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: err = %v, want %s", name, err, want)
		}
	}
	for _, name := range []string{"cluster-signing-cert-file", "cluster_signing_key_file", "cluster-signing-kubelet-serving-cert-file"} {
		c := valid
		c.ExtraArgs = map[string]map[string]string{"kube-controller-manager": {name: "x"}}
		if want := "extraArgs: kube-controller-manager --" + name + " is set by chalkos and cannot be overridden"; c.Validate() == nil || !strings.HasPrefix(c.Validate().Error(), want) {
			t.Errorf("%s: err = %v, want %s", name, c.Validate(), want)
		}
	}
	duration := valid
	duration.ExtraArgs = map[string]map[string]string{"kube-controller-manager": {"cluster-signing-duration": "24h"}}
	if err := duration.Validate(); err != nil {
		t.Errorf("cluster-signing-duration: %v", err)
	}
	// The API server's flags chalkos sets, and anonymous-auth, which it leaves out on purpose.
	for _, name := range []string{
		"anonymous-auth", "authentication-config", "authorization-mode", "enable-bootstrap-token-auth", "enable_bootstrap-token_auth",
		"client-ca-file", "client_ca_file", "requestheader-client-ca-file", "requestheader-allowed-names",
		"kubelet-certificate-authority", "service-account-key-file", "encryption-provider-config", "allow-privileged",
	} {
		c := valid
		c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {name: "x"}}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "kube-apiserver --"+name+" is set by chalkos") {
			t.Errorf("kube-apiserver %s: err = %v", name, err)
		}
	}
	// The kubelet's flags reach it through an environment variable that ExecStart splits at
	// whitespace and then strips quotes from, from an environment file that drops backslashes.
	for name, value := range map[string]string{
		"space": "a=b c=d", "tab": "2\t", "newline": "2\nX=1", "carriage return": "2\r", "control character": "2\x1b",
		"backslash": `a=b\c`, "single quote": `a='b'`, "double quote": `a="b"`,
	} {
		c := valid
		c.ExtraArgs = map[string]map[string]string{"kubelet": {"eviction-hard": value}}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "cannot hold whitespace, quotes, control characters or backslashes") {
			t.Errorf("kubelet flag with a %s: err = %v", name, err)
		}
	}
	c := valid
	c.ExtraArgs = map[string]map[string]string{"kubelet": {"node_labels": "a=b"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "in the Node document's labels and taints") {
		t.Errorf("node_labels: err = %v, want the labels' document named", err)
	}
	c.ExtraArgs = map[string]map[string]string{"kubelet": {"provider-id": "x"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "in the Node document's providerID") {
		t.Errorf("provider-id: err = %v, want the provider ID's document named", err)
	}
	// Flags reach the components as --name=value: a name with its dashes, an = or whitespace would
	// set another flag than it names, such as a protected one. The check is the same for every
	// component.
	for _, name := range []string{"--v", "-v", "", "register-with-taints=dedicated", "kubeconfig=/var/lib/x", "v 2", "v\t", ".v"} {
		c := valid
		c.ExtraArgs = map[string]map[string]string{"kubelet": {name: "2"}}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "a flag's name is letters, digits") {
			t.Errorf("%q: err = %v", name, err)
		}
	}
	// The API server refuses to start with flags that conflict with chalkos's own. Written out
	// rather than read from the list of conflicting flags, so a flag dropped from it fails here.
	for want, flags := range map[string][]string{
		"chalkos configures authentication through --authentication-config": {
			"oidc-issuer-url", "oidc-client-id", "oidc-ca-file", "oidc-username-claim", "oidc-username-prefix",
			"oidc-groups-claim", "oidc-groups-prefix", "oidc-signing-algs", "oidc-required-claim",
		},
		"chalkos sets --authorization-mode=Node,RBAC":                                  {"authorization-config", "authorization-policy-file", "authorization-webhook-config-file"},
		"chalkos sets --enable-admission-plugins":                                      {"admission-control"},
		"chalkos signs service account tokens with --service-account-signing-key-file": {"service-account-signing-endpoint"},
	} {
		for _, name := range withUnderscores(flags...) {
			c := valid
			c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {name: "x"}}
			err := c.Validate()
			if prefix := "extraArgs: kube-apiserver --" + name + " conflicts with "; err == nil || !strings.HasPrefix(err.Error(), prefix) || !strings.Contains(err.Error(), want) {
				t.Errorf("kube-apiserver %s: err = %v, want %s…%s", name, err, prefix, want)
			}
		}
	}
	c = valid
	c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {"oidc-issuer-url": "https://id.example.com"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "chalkos sets no other authenticator") || !strings.Contains(err.Error(), "RBAC") {
		t.Errorf("oidc-issuer-url: err = %v, want the missing authenticator and RBAC named", err)
	}
	// NodeRestriction keeps kubelets to their own Node, and the retired names' policy needs
	// ValidatingAdmissionPolicy.
	for _, list := range []string{"NodeRestriction", "PodSecurity, NodeRestriction", "ValidatingAdmissionPolicy"} {
		for _, name := range []string{"disable-admission-plugins", "disable_admission_plugins"} {
			c := valid
			c.ExtraArgs = map[string]map[string]string{"kube-apiserver": {name: list}}
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "which chalkos needs") {
				t.Errorf("%s=%s: err = %v", name, list, err)
			}
		}
	}
	// Other flags, the overridable ones, and the protected flags of other components, are the
	// cluster's.
	c = valid
	c.ExtraArgs = map[string]map[string]string{
		"kubelet":        {"v": "2", "max-pods": "50", "max_open_files": "100"},
		"kube-scheduler": {"config": "/x"},
		"kube-apiserver": {
			"v": "2", "audit-log-maxage": "30", "feature-gates": "A=true", "enable-admission-plugins": "PodSecurity",
			"disable-admission-plugins": "DefaultStorageClass", "profiling": "true", "tls-min-version": "VersionTLS13",
			"kubelet-preferred-address-types": "InternalIP",
		},
	}
	if err := c.Validate(); err != nil {
		t.Errorf("accepted flags refused: %v", err)
	}
}

func TestClusterValidateFlannelMinimums(t *testing.T) {
	c, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	c.Flannel, c.Images.Flannel = &Flannel{MTU: 626}, flannelImage
	if err := c.Validate(); err != nil {
		t.Errorf("IPv4's minimum: %v", err)
	}
	c.IPFamilies = []nodeip.Family{"ipv4", "ipv6"}
	c.Flannel, c.Images.Flannel = &Flannel{MTU: 1330}, flannelImage
	if err := c.Validate(); err != nil {
		t.Errorf("IPv6's minimum: %v", err)
	}
}

func TestClusterFamiliesAndVIP(t *testing.T) {
	valid, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	if families := valid.Families(); len(families) != 1 || families[0] != nodeip.IPv4 {
		t.Errorf("Families() = %v, want ipv4 alone", families)
	}
	dual := valid
	dual.IPFamilies = []nodeip.Family{"ipv6", "ipv4"}
	dual.VIP = VIP{Addresses: mustAddrs("10.0.0.10", "fd00::10"), Mode: "l2"}
	if err := dual.Validate(); err != nil {
		t.Fatalf("dual stack with a VIP per family: %v", err)
	}
	if families := dual.Families(); len(families) != 2 || families[0] != nodeip.IPv6 {
		t.Errorf("Families() = %v, want ipv6 first", families)
	}
	named := valid
	named.Endpoint = "https://api.example.com:6443"
	named.VIP = VIP{Addresses: mustAddrs("10.0.0.10"), Mode: "l2"}
	if err := named.Validate(); err != nil {
		t.Errorf("a host name endpoint with a VIP: %v", err)
	}
	// With a host name, the endpoint's first address must still be a VIP.
	named.VIP = VIP{Addresses: mustAddrs("10.0.0.20"), Mode: "l2"}
	if err := named.Validate(); err == nil || err.Error() != "vip: the endpoint 10.0.0.10 is none of the virtual addresses" {
		t.Errorf("a host name endpoint whose address is no VIP: %v", err)
	}
	routed := valid
	routed.VIP = VIP{Addresses: mustAddrs("10.0.0.10"), Mode: VIPModeRouted, Interface: "node0"}
	if err := routed.Validate(); err != nil {
		t.Errorf("a routed VIP: %v", err)
	}
	empty := valid
	empty.VIP = VIP{Addresses: []netip.Addr{{}}, Mode: "l2"}
	if err := empty.Validate(); err == nil || err.Error() != "vip: an address is empty" {
		t.Errorf("an empty VIP: %v", err)
	}
	for name, edit := range map[string]func(c *Cluster){
		"unknown family":         func(c *Cluster) { c.IPFamilies = []nodeip.Family{"ipv5"} },
		"family twice":           func(c *Cluster) { c.IPFamilies = []nodeip.Family{"ipv4", "ipv4"} },
		"VIP not an address":     func(c *Cluster) { c.VIP = VIP{Addresses: []netip.Addr{{}}, Mode: "l2"} },
		"VIP with a zone":        func(c *Cluster) { c.VIP = VIP{Addresses: mustAddrs("fd00::10%eth0"), Mode: "l2"} },
		"VIP of another family":  func(c *Cluster) { c.VIP = VIP{Addresses: mustAddrs("10.0.0.10", "fd00::10"), Mode: "l2"} },
		"two VIPs of one family": func(c *Cluster) { c.VIP = VIP{Addresses: mustAddrs("10.0.0.10", "10.0.0.20"), Mode: "l2"} },
		"endpoint not a VIP":     func(c *Cluster) { c.VIP = VIP{Addresses: mustAddrs("10.0.0.20"), Mode: "l2"} },
		"unknown mode":           func(c *Cluster) { c.VIP = VIP{Addresses: mustAddrs("10.0.0.10"), Mode: "bgp"} },
		"no endpoint addresses":  func(c *Cluster) { c.EndpointAddresses = nil },
	} {
		c := valid
		edit(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNodeIPSelectorEndpointLast(t *testing.T) {
	c, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	n, err := ParseNode([]byte(`{"layers": {"kubernetes": {"nodeName": "cp1", "validSubnets": []}}}`))
	if err != nil {
		t.Fatal(err)
	}
	pick := func(c Cluster, list ...string) string {
		t.Helper()
		sel, err := c.NodeIPSelector(n)
		if err != nil {
			t.Fatal(err)
		}
		var addrs []nodeip.Address
		for _, ip := range list {
			addrs = append(addrs, nodeip.Address{Interface: "eth0", IP: netip.MustParseAddr(ip)})
		}
		picked, err := sel.Select(addrs)
		if err != nil {
			return err.Error()
		}
		return picked[0].IP.String()
	}
	// The endpoint 10.0.0.10 is a virtual address that sorts before the node's own one.
	if got := pick(c, "10.0.0.10", "10.0.0.11"); got != "10.0.0.11" {
		t.Errorf("node address and VIP: picked %s, want 10.0.0.11", got)
	}
	// A single control plane whose endpoint is its own address.
	if got := pick(c, "10.0.0.10"); got != "10.0.0.10" {
		t.Errorf("only the endpoint's address: picked %s, want 10.0.0.10", got)
	}
	v6 := c
	v6.IPFamilies = []nodeip.Family{"ipv6"}
	v6.Endpoint = "https://[fd00::10]:6443"
	v6.EndpointAddresses = mustAddrs("fd00::10")
	if got := pick(v6, "fd00::10", "fd00::11"); got != "fd00::11" {
		t.Errorf("IPv6 endpoint: picked %s, want fd00::11", got)
	}
	// An endpoint named by a host name sorts its addresses last all the same; the name is never
	// resolved.
	named := c
	named.Endpoint = "https://api.example.com:6443"
	if sel, err := named.NodeIPSelector(n); err != nil || fmt.Sprint(sel.Last) != "[10.0.0.10]" {
		t.Errorf("host name endpoint: selector %+v, %v", sel, err)
	}
	if got := pick(named, "10.0.0.10", "10.0.0.11"); got != "10.0.0.11" {
		t.Errorf("host name endpoint: picked %s, want 10.0.0.11", got)
	}
}

func TestReadNode(t *testing.T) {
	n, err := ReadNode(writeFile(t, `{
	  "hostname": "cp1-host",
	  "network": {"networks": {"10-lan": {"address": ["10.0.0.11/24", "10.0.1.11/24"]}}},
	  "layers": {"kubernetes": {"nodeName": "cp1", "nodeIPs": ["10.0.0.11"],
	    "labels": {"zone": "a"}, "taints": [{"key": "dedicated", "value": "db", "effect": "NoSchedule"}]}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if n.Name != "cp1" || n.Hostname != "cp1-host" || !slices.Equal(n.FixedIPs, mustAddrs("10.0.0.11")) || n.Labels["zone"] != "a" || len(n.Taints) != 1 {
		t.Errorf("node = %+v", n)
	}
	// The certificates name the addresses the node picked and its static addresses.
	n.IPs = mustAddrs("10.0.0.11", "fd00::11")
	var ips []string
	for _, ip := range n.CertificateIPs() {
		ips = append(ips, ip.String())
	}
	if strings.Join(ips, ",") != "10.0.0.11,fd00::11,10.0.1.11" {
		t.Errorf("CertificateIPs() = %v", ips)
	}

	if _, err := ReadNode(writeFile(t, `{"hostname": "n1", "kubernetes": null}`)); err == nil {
		t.Error("read a node without a Kubernetes identity")
	}
	if _, err := ReadNode(writeFile(t, `{"layers": {"kubernetes": {"nodeName": "n1", "nodeIPs": ["nope"]}}}`)); err == nil {
		t.Error("read a node with an invalid address")
	}
	if _, err := ReadNode(writeFile(t, `{"layers": {"kubernetes": {"nodeName": "n1", "validSubnets": ["eth0"]}}}`)); err == nil {
		t.Error("read a node with an invalid subnet")
	}
}

func TestNodeIPSelector(t *testing.T) {
	c, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	node := func(identity string) Node {
		t.Helper()
		n, err := ParseNode([]byte(identity))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	addrs := []nodeip.Address{
		{Interface: "eth0", IP: netip.MustParseAddr("10.0.0.10")},
		{Interface: "eth0", IP: netip.MustParseAddr("10.0.0.11")},
		{Interface: "eth1", IP: netip.MustParseAddr("192.168.100.12")},
		{Interface: "eth2", IP: netip.MustParseAddr("10.244.0.5")},
	}
	// The VIPs sort last like the endpoint's address.
	withVIP := c
	withVIP.VIP = VIP{Addresses: mustAddrs("10.0.0.10"), Mode: "l2"}
	if sel, err := withVIP.NodeIPSelector(node(`{"layers": {"kubernetes": {"nodeName": "n1"}}}`)); err != nil || len(sel.Last) != 2 {
		t.Errorf("Last = %v, %v, want the endpoint's address and the VIP", sel.Last, err)
	}
	// A dual-stack node picks one address of each family.
	dual := c
	dual.IPFamilies = []nodeip.Family{"ipv4", "ipv6"}
	sel, err := dual.NodeIPSelector(node(`{"layers": {"kubernetes": {"nodeName": "n1", "nodeIPs": ["192.168.100.12"], "validSubnets": ["fd00::/64"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := sel.String(); got != "ipv4 by nodeIP 192.168.100.12, ipv6 by validSubnets fd00::/64" {
		t.Errorf("dual stack: selector %s", got)
	}
	// The pod and service ranges of every family are never picked.
	if got := fmt.Sprint(sel.Reserved); got != "[10.244.0.0/16 fd00:10:244::/56 10.96.0.0/12 fd00:10:96::/112]" {
		t.Errorf("dual stack: reserved ranges %s", got)
	}
	if got, err := sel.Select(append(addrs, nodeip.Address{Interface: "eth1", IP: netip.MustParseAddr("fd00::12")})); err != nil || len(got) != 2 || got[1].IP != netip.MustParseAddr("fd00::12") {
		t.Errorf("dual stack: Select() = %v, %v", got, err)
	}
	// With flannel a dual-stack node's addresses are on one interface: eth1 holds both, though
	// eth0's address sorts first.
	flannel := dual
	flannel.Flannel = &Flannel{}
	sel, err = flannel.NodeIPSelector(node(`{"layers": {"kubernetes": {"nodeName": "n1", "validSubnets": []}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := sel.Select(append(addrs, nodeip.Address{Interface: "eth1", IP: netip.MustParseAddr("fd00::12")})); err != nil || len(got) != 2 || got[0].Interface != "eth1" || got[1].Interface != "eth1" {
		t.Errorf("flannel: Select() = %v, %v, want both on eth1", got, err)
	}
	if sel, _ := dual.NodeIPSelector(node(`{"layers": {"kubernetes": {"nodeName": "n1"}}}`)); sel.SameInterface {
		t.Error("the selector of a cluster without flannel keeps the addresses on one interface")
	}
	// A fixed address of a family the cluster does not have is refused.
	if _, err := c.NodeIPSelector(node(`{"layers": {"kubernetes": {"nodeName": "n1", "nodeIPs": ["fd00::12"]}}}`)); err == nil {
		t.Error("accepted an ipv6 nodeIP in an ipv4 cluster")
	}

	for name, tc := range map[string]struct {
		node     Node
		selector string
		want     string
	}{
		"cluster's subnets": {node(`{"layers": {"kubernetes": {"nodeName": "n1"}}}`), "ipv4 by validSubnets 10.0.0.0/8, !10.0.0.10/32", "10.0.0.11"},
		"node's subnets":    {node(`{"layers": {"kubernetes": {"nodeName": "n1", "validSubnets": ["192.168.100.0/24"]}}}`), "ipv4 by validSubnets 192.168.100.0/24", "192.168.100.12"},
		"default filter":    {node(`{"layers": {"kubernetes": {"nodeName": "n1", "validSubnets": []}}}`), "ipv4 by the default filter", "10.0.0.11"},
		"fixed":             {node(`{"layers": {"kubernetes": {"nodeName": "n1", "nodeIPs": ["192.168.100.12"]}}}`), "ipv4 by nodeIP 192.168.100.12", "192.168.100.12"},
		// The pod range never holds the node's address.
		"pod range": {node(`{"layers": {"kubernetes": {"nodeName": "n1", "validSubnets": ["10.244.0.0/16"]}}}`), "ipv4 by validSubnets 10.244.0.0/16", ""},
	} {
		sel, err := c.NodeIPSelector(tc.node)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if sel.String() != tc.selector {
			t.Errorf("%s: selector %s, want %s", name, sel, tc.selector)
		}
		got, err := sel.Select(addrs)
		if tc.want == "" {
			if err == nil {
				t.Errorf("%s: picked %v", name, got)
			}
			continue
		}
		if err != nil || len(got) != 1 || got[0].IP != netip.MustParseAddr(tc.want) {
			t.Errorf("%s: Select() = %v, %v, want %s", name, got, err, tc.want)
		}
	}
}

// The ranges VXLAN must come from are flannel's, networks of the cluster's families, at least one
// of each; without flannel there are none.
func TestVXLANSources(t *testing.T) {
	c, err := ReadCluster(writeFile(t, clusterJSON))
	if err != nil {
		t.Fatal(err)
	}
	c.IPFamilies = []nodeip.Family{"ipv4", "ipv6"}
	c.Flannel = &Flannel{VXLANSourceSubnets: mustPrefixes("10.0.0.0/10", "fd00::/48", "192.168.0.0/16")}
	c.Images.Flannel = flannelImage
	if sources := c.VXLANSources(); fmt.Sprint(sources) != "[10.0.0.0/10 fd00::/48 192.168.0.0/16]" {
		t.Errorf("VXLANSources() = %v", sources)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v", err)
	}
	for name, f := range map[string]*Flannel{"without ranges": {}, "without flannel": nil} {
		c := c
		c.Flannel = f
		if sources := c.VXLANSources(); sources != nil {
			t.Errorf("%s: VXLANSources() = %v", name, sources)
		}
	}
	for subnets, want := range map[string]string{
		"10.0.0.1/8 fd00::/48": "vxlanSourceSubnets.ipv4 10.0.0.1/8 has host bits set; write 10.0.0.0/8",
		"::ffff:10.0.0.0/104":  "vxlanSourceSubnets.ipv4 ::ffff:10.0.0.0/104 is an IPv4-mapped IPv6 range",
		"10.0.0.0/8":           "vxlanSourceSubnets: no ipv6 range, so no node would take ipv6 VXLAN",
		"fd00::/48":            "vxlanSourceSubnets: no ipv4 range, so no node would take ipv4 VXLAN",
		// Ranges pods could pass the source check from.
		"10.0.0.0/8 fd00::/48":                   "vxlanSourceSubnets: 10.0.0.0/8 overlaps podCIDRs.ipv4 10.244.0.0/16",
		"10.244.1.0/24 fd00::/48":                "vxlanSourceSubnets: 10.244.1.0/24 overlaps podCIDRs.ipv4 10.244.0.0/16",
		"192.168.0.0/16 10.100.0.0/16 fd00::/48": "vxlanSourceSubnets: 10.100.0.0/16 overlaps serviceCIDRs.ipv4 10.96.0.0/12",
		"192.168.0.0/16 fd00:10::/32":            "vxlanSourceSubnets: fd00:10::/32 overlaps podCIDRs.ipv6 fd00:10:244::/56",
		"192.168.0.0/16 fd00:10:96::/120":        "vxlanSourceSubnets: fd00:10:96::/120 overlaps serviceCIDRs.ipv6 fd00:10:96::/112",
	} {
		bad := c
		bad.Flannel = &Flannel{VXLANSourceSubnets: mustPrefixes(strings.Fields(subnets)...)}
		if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: Validate() = %v, want %q", subnets, err, want)
		}
	}
	empty := c
	empty.Flannel = &Flannel{VXLANSourceSubnets: []netip.Prefix{{}, netip.MustParsePrefix("fd00::/48")}}
	if err := empty.Validate(); err == nil || err.Error() != "vxlanSourceSubnets: a range is empty" {
		t.Errorf("an empty range: %v", err)
	}
	ipv4 := c
	ipv4.IPFamilies = []nodeip.Family{"ipv4"}
	ipv4.Flannel = &Flannel{VXLANSourceSubnets: mustPrefixes("10.0.0.0/8", "fd00::/48")}
	if err := ipv4.Validate(); err == nil || !strings.Contains(err.Error(), "vxlanSourceSubnets: fd00::/48 is an ipv6 range, but the cluster's families are [ipv4]") {
		t.Errorf("a range of another family: %v", err)
	}
}

// A cluster file as chalkd writes it reads back into the same bytes: the typed families, ranges
// and addresses keep every value as written.
func TestClusterFileRoundTrip(t *testing.T) {
	path := filepath.Join("translate", "testdata", "homelab-w1-cluster.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c Cluster
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	again, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if string(again)+"\n" != string(data) {
		t.Errorf("%s reads back as\n%s", path, again)
	}
}

func TestParseNodeProviderID(t *testing.T) {
	n, err := ParseNode([]byte(`{"layers": {"kubernetes": {"nodeName": "w1", "providerID": "kubevirt://w1"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if n.ProviderID != "kubevirt://w1" {
		t.Errorf("provider ID = %q, want kubevirt://w1", n.ProviderID)
	}
}

// chalkd dials the endpoint at its first address, whatever host its URL names.
func TestEndpointDialURL(t *testing.T) {
	for endpoint, want := range map[string]string{
		"https://k8s.example.com:6443": "https://10.0.0.10:6443",
		"https://10.0.0.10:6443":       "https://10.0.0.10:6443",
	} {
		c := Cluster{Endpoint: endpoint, EndpointAddresses: mustAddrs("10.0.0.10")}
		if got := c.EndpointDialURL(); got != want {
			t.Errorf("%s: EndpointDialURL = %s, want %s", endpoint, got, want)
		}
	}
	v6 := Cluster{Endpoint: "https://k8s.example.com:6443", EndpointAddresses: mustAddrs("fd00::10")}
	if got := v6.EndpointDialURL(); got != "https://[fd00::10]:6443" {
		t.Errorf("IPv6: %s", got)
	}
}

func TestCAsTarget(t *testing.T) {
	if got := CAsTarget("lab"); got != "lab/cas" {
		t.Errorf("CAsTarget(lab) = %q", got)
	}
	if got := CAsTarget(""); got != "cas" {
		t.Errorf("CAsTarget() = %q", got)
	}
}
