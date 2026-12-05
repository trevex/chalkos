package pki

import (
	"crypto/x509"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/kubetest"
	"github.com/trevex/chalkos/pkg/kubernetes/nodeip"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/pki/pkitest"
)

func testCluster() kubernetes.Cluster {
	return kubetest.Cluster(kubernetes.KindControlPlane, func(c *kubernetes.Cluster) { c.Endpoint = "https://api.lab.example:6443" })
}

var testNode = kubernetes.Node{Name: "cp1", IPs: []netip.Addr{netip.MustParseAddr("10.0.0.11")}, Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.11"), netip.MustParseAddr("10.0.1.11")}}

func leaf(t *testing.T, files map[string][]byte, name string) *x509.Certificate {
	t.Helper()
	cert, err := pki.ParseCertificate(files[name])
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return cert
}

func ips(cert *x509.Certificate) []string {
	var out []string
	for _, ip := range cert.IPAddresses {
		out = append(out, ip.String())
	}
	return out
}

func TestControlPlaneCertificates(t *testing.T) {
	k := secrets(t)
	files, err := ControlPlane(controlPlaneSecrets(t, k, pkitest.NodeCA(t, now)), testCluster(), testNode, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		file   string
		ca     pki.CertKey
		cn     string
		usages []x509.ExtKeyUsage
	}{
		{FileAPIServer, k.CA, "kube-apiserver", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}},
		{FileAPIServerKubeletClient, k.CA, APIServerKubeletClientUser, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
		{FileAPIServerEtcdClient, k.EtcdCA, APIServerEtcdClientUser, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
		{FileFrontProxyClient, k.FrontProxyCA, FrontProxyClientUser, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
		{FileEtcdServer, k.EtcdCA, "cp1", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}},
		{FileEtcdPeer, k.EtcdCA, "cp1", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}},
	} {
		cert := leaf(t, files, tc.file)
		if cert.Subject.CommonName != tc.cn || !slices.Equal(cert.ExtKeyUsage, tc.usages) {
			t.Errorf("%s: CN %q, usages %v", tc.file, cert.Subject.CommonName, cert.ExtKeyUsage)
		}
		if cert.KeyUsage != x509.KeyUsageDigitalSignature {
			t.Errorf("%s: key usage %v", tc.file, cert.KeyUsage)
		}
		if slices.Contains(cert.Subject.Organization, MastersGroup) {
			t.Errorf("%s: in %s", tc.file, MastersGroup)
		}
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots(t, tc.ca), CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
			t.Errorf("%s: not issued by its CA: %v", tc.file, err)
		}
		if cert.NotAfter.Sub(now) != pki.LeafValidity {
			t.Errorf("%s: valid until %v", tc.file, cert.NotAfter)
		}
		key := tc.file[:len(tc.file)-len(".crt")] + ".key"
		if _, _, err := (pki.CertKey{Certificate: string(files[tc.file]), Key: string(files[key])}).Parse(); err != nil {
			t.Errorf("%s: %v", key, err)
		}
	}

	api := leaf(t, files, FileAPIServer)
	wantNames := []string{"localhost", "kubernetes", "kubernetes.default", "kubernetes.default.svc", "kubernetes.default.svc.cluster.local", "cp1", "api.lab.example"}
	if !slices.Equal(api.DNSNames, wantNames) {
		t.Errorf("API server names %v, want %v", api.DNSNames, wantNames)
	}
	// The endpoint's host name and its address, so clients that connect by address verify the
	// certificate too.
	if got := strings.Join(ips(api), ","); got != "10.96.0.1,127.0.0.1,::1,10.0.0.11,10.0.1.11,10.0.0.10" {
		t.Errorf("API server addresses %s", got)
	}
	etcd := leaf(t, files, FileEtcdServer)
	if got := strings.Join(ips(etcd), ","); got != "127.0.0.1,::1,10.0.0.11,10.0.1.11" || !slices.Equal(etcd.DNSNames, []string{"localhost", "cp1"}) {
		t.Errorf("etcd names %v, addresses %s", etcd.DNSNames, got)
	}

	// In a cluster whose primary family is IPv6 the kubernetes service's address and the local
	// API server are IPv6 ones.
	v6 := testCluster()
	v6.IPFamilies = []nodeip.Family{"ipv6", "ipv4"}
	v6files, err := ControlPlane(controlPlaneSecrets(t, k, pkitest.NodeCA(t, now)), v6, kubetest.Node("cp1", "fd00::11", "10.0.0.11"), now)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ips(leaf(t, v6files, FileAPIServer)), ","); got != "fd00:10:96::1,127.0.0.1,::1,fd00::11,10.0.0.11,10.0.0.10" {
		t.Errorf("API server addresses with IPv6 primary %s", got)
	}
	// The kubeconfig holds a key, so a failure names the server alone.
	var kc struct {
		Clusters []struct {
			Cluster struct {
				Server string `json:"server"`
			} `json:"cluster"`
		} `json:"clusters"`
	}
	if err := json.Unmarshal(v6files[FileSchedulerConfig], &kc); err != nil || kc.Clusters[0].Cluster.Server != "https://[::1]:6443" {
		t.Errorf("scheduler kubeconfig with IPv6 primary: server %v, %v", kc.Clusters, err)
	}

	if string(files[FileCA]) != k.CA.Certificate || string(files[FileCAKey]) != k.CA.Key ||
		string(files[FileEtcdCA]) != k.EtcdCA.Certificate || string(files[FileFrontProxyCA]) != k.FrontProxyCA.Certificate {
		t.Error("the CA files differ from the share")
	}
	if string(files[FileKubeletServingCA]) != k.KubeletServingCA.Certificate || string(files[FileKubeletServingCASigning]) != k.KubeletServingCA.Certificate ||
		string(files[FileKubeletServingCAKey]) != k.KubeletServingCA.Key {
		t.Error("the kubelet serving CA files differ from the share")
	}
	if string(files[FileServiceAccountKey]) != k.ServiceAccountKey || !strings.Contains(string(files[FileServiceAccountPub]), "PUBLIC KEY") {
		t.Error("the service account key files are wrong")
	}

	var enc struct {
		Kind      string `json:"kind"`
		Resources []struct {
			Resources []string `json:"resources"`
			Providers []struct {
				Secretbox *struct {
					Keys []struct {
						Secret []byte `json:"secret"`
					} `json:"keys"`
				} `json:"secretbox"`
				Identity *struct{} `json:"identity"`
			} `json:"providers"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(files[FileEncryptionConfig], &enc); err != nil {
		t.Fatal(err)
	}
	// The configuration holds the encryption key, so failures describe it rather than print it.
	if enc.Kind != "EncryptionConfiguration" || len(enc.Resources) != 1 || !slices.Equal(enc.Resources[0].Resources, []string{"secrets"}) {
		t.Errorf("encryption configuration: kind %q, %d resource entries, want secrets alone", enc.Kind, len(enc.Resources))
	} else if p := enc.Resources[0].Providers; len(p) != 2 || p[0].Secretbox == nil || p[0].Identity != nil || p[1].Identity == nil || p[1].Secretbox != nil {
		t.Errorf("encryption configuration: %d providers, want secretbox then the identity fallback", len(p))
	} else if len(p[0].Secretbox.Keys) != 1 || string(p[0].Secretbox.Keys[0].Secret) != string(k.EncryptionKey) {
		t.Error("encryption configuration: secretbox does not hold the share's encryption key")
	}

	for file, user := range map[string]string{FileControllerManagerConfig: ControllerManagerUser, FileSchedulerConfig: SchedulerUser} {
		var kc struct {
			Clusters []struct {
				Cluster struct {
					Server string `json:"server"`
				} `json:"cluster"`
			} `json:"clusters"`
			Users []struct {
				User struct {
					CertData []byte `json:"client-certificate-data"`
				} `json:"user"`
			} `json:"users"`
		}
		if err := json.Unmarshal(files[file], &kc); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		cert, err := pki.ParseCertificate(kc.Users[0].User.CertData)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if kc.Clusters[0].Cluster.Server != "https://127.0.0.1:6443" || cert.Subject.CommonName != user {
			t.Errorf("%s: server %s, user %s", file, kc.Clusters[0].Cluster.Server, cert.Subject.CommonName)
		}
		clientOf(t, file, cert, k.CA)
		if slices.Contains(cert.Subject.Organization, MastersGroup) {
			t.Errorf("%s: in %s", file, MastersGroup)
		}
	}

	chalkd, err := IssueChalkd(controlPlaneSecrets(t, k, pkitest.NodeCA(t, now)), time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	chalkdCert, _, err := chalkd.Parse()
	if err != nil {
		t.Fatal(err)
	}
	clientOf(t, "chalkd", chalkdCert, k.CA)
	if !slices.Equal(chalkdCert.Subject.Organization, []string{MastersGroup}) {
		t.Errorf("chalkd: groups %v, want %s", chalkdCert.Subject.Organization, MastersGroup)
	}

	admin, err := IssueAdmin(k.CA, "admin", time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	adminCert, _, err := admin.Parse()
	if err != nil {
		t.Fatal(err)
	}
	clientOf(t, "admin", adminCert, k.CA)
	if !slices.Equal(adminCert.Subject.Organization, []string{ClusterAdminGroup}) {
		t.Errorf("admin: groups %v, want %s", adminCert.Subject.Organization, ClusterAdminGroup)
	}
}

// clientOf checks that cert is a client certificate issued by ca.
func clientOf(t *testing.T, name string, cert *x509.Certificate, ca pki.CertKey) {
	t.Helper()
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots(t, ca), CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Errorf("%s: not a client certificate of the Kubernetes CA: %v", name, err)
	}
}

func TestControlPlaneWithAddressEndpoint(t *testing.T) {
	c := testCluster()
	c.Endpoint = "https://10.0.0.10:6443"
	files, err := ControlPlane(controlPlaneSecrets(t, secrets(t), pkitest.NodeCA(t, now)), c, testNode, now)
	if err != nil {
		t.Fatal(err)
	}
	api := leaf(t, files, FileAPIServer)
	if !slices.Contains(ips(api), "10.0.0.10") || slices.Contains(api.DNSNames, "10.0.0.10") {
		t.Errorf("API server names %v, addresses %v", api.DNSNames, ips(api))
	}
}

// A client reaching the API server through any of the VIPs verifies its certificate.
func TestControlPlaneWithDualStackVIPs(t *testing.T) {
	c := testCluster()
	c.Endpoint = "https://10.0.0.10:6443"
	c.VIP = kubernetes.VIP{Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.10"), netip.MustParseAddr("fd00::10")}, Mode: "l2"}
	files, err := ControlPlane(controlPlaneSecrets(t, secrets(t), pkitest.NodeCA(t, now)), c, testNode, now)
	if err != nil {
		t.Fatal(err)
	}
	api := leaf(t, files, FileAPIServer)
	for _, addr := range c.VIP.Addresses {
		vip := addr.String()
		if err := api.VerifyHostname(vip); err != nil {
			t.Errorf("API server certificate for %s: %v", vip, err)
		}
		n := 0
		for _, ip := range ips(api) {
			if ip == vip {
				n++
			}
		}
		if n != 1 {
			t.Errorf("API server addresses %v name %s %d times, want once", ips(api), vip, n)
		}
	}
}

func TestControlPlaneNeedsControlPlaneSecrets(t *testing.T) {
	k := secrets(t)
	w, err := workerSecrets(t, k, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ControlPlane(w, testCluster(), testNode, now); err == nil {
		t.Error("issued control-plane certificates from a worker share")
	}
	if _, err := IssueChalkd(w, time.Hour, now); err == nil {
		t.Error("issued chalkd's certificate from a worker share")
	}
	ck, err := IssueChalkd(controlPlaneSecrets(t, k, pkitest.NodeCA(t, now)), time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, _ := ck.Parse()
	if cert.Subject.CommonName != ChalkdUser || strings.Join(cert.Subject.Organization, ",") != MastersGroup {
		t.Errorf("chalkd certificate subject %v", cert.Subject)
	}
	// It is in system:masters, so it lives no longer than asked.
	if !cert.NotAfter.Equal(now.Add(time.Hour)) {
		t.Errorf("chalkd certificate expires %v, want %v", cert.NotAfter, now.Add(time.Hour))
	}
}

func TestIssueEtcdClient(t *testing.T) {
	k := secrets(t)
	w, err := workerSecrets(t, k, "w1", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := IssueEtcdClient(w, time.Hour, now); err == nil {
		t.Error("issued an etcd client certificate from a worker share")
	}
	if _, err := IssueEtcdClient(controlPlaneSecrets(t, k, pkitest.NodeCA(t, now)), 0, now); err == nil {
		t.Error("issued an etcd client certificate without a validity")
	}
	ck, err := IssueEtcdClient(controlPlaneSecrets(t, k, pkitest.NodeCA(t, now)), time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := ck.Parse()
	if err != nil {
		t.Fatal(err)
	}
	clientOf(t, "etcd client", cert, k.EtcdCA)
	if cert.Subject.CommonName != ChalkdUser || !cert.NotAfter.Equal(now.Add(time.Hour)) {
		t.Errorf("etcd client certificate %v, expires %v", cert.Subject, cert.NotAfter)
	}
}

func TestControlPlaneLeaves(t *testing.T) {
	files, err := ControlPlane(controlPlaneSecrets(t, secrets(t), pkitest.NodeCA(t, now)), testCluster(), testNode, now)
	if err != nil {
		t.Fatal(err)
	}
	leaves, err := ControlPlaneLeaves(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(leaves) != len(Leaves)+len(Kubeconfigs) {
		t.Errorf("%d leaves", len(leaves))
	}
	for name, user := range map[string]string{FileSchedulerConfig: SchedulerUser, FileControllerManagerConfig: ControllerManagerUser, FileAPIServer: "kube-apiserver"} {
		if got := leaves[name].Subject.CommonName; got != user {
			t.Errorf("%s holds a certificate for %q, want %q", name, got, user)
		}
	}
	delete(files, FileEtcdPeer)
	if _, err := ControlPlaneLeaves(files); err == nil {
		t.Error("a missing certificate went unnoticed")
	}
}

// TestConfigFilesBytes pins the authentication and encryption configurations byte for byte: the
// API server restarts when either file changes. Anonymous requests reach only the health
// endpoints, which the kubelet probes without credentials.
func TestConfigFilesBytes(t *testing.T) {
	auth, err := authenticationConfig()
	if err != nil {
		t.Fatal(err)
	}
	wantAuth := `{
  "anonymous": {
    "conditions": [
      {
        "path": "/livez"
      },
      {
        "path": "/readyz"
      },
      {
        "path": "/healthz"
      }
    ],
    "enabled": true
  },
  "apiVersion": "apiserver.config.k8s.io/v1",
  "kind": "AuthenticationConfiguration"
}`
	if string(auth) != wantAuth {
		t.Errorf("authentication configuration =\n%s\nwant\n%s", auth, wantAuth)
	}
	enc, err := encryptionConfig([]clustersecrets.EncryptionKey{
		{Name: "k1", Key: make([]byte, clustersecrets.EncryptionKeySize)},
		{Name: "k0", Key: []byte("0123456789abcdef0123456789abcdef")},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantEnc := `{
  "apiVersion": "apiserver.config.k8s.io/v1",
  "kind": "EncryptionConfiguration",
  "resources": [
    {
      "providers": [
        {
          "secretbox": {
            "keys": [
              {
                "name": "k1",
                "secret": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
              },
              {
                "name": "k0",
                "secret": "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
              }
            ]
          }
        },
        {
          "identity": {}
        }
      ],
      "resources": [
        "secrets"
      ]
    }
  ]
}`
	if string(enc) != wantEnc {
		t.Errorf("encryption configuration =\n%s\nwant\n%s", enc, wantEnc)
	}
}

// TestKubeletServingTrustedByTheAPIServerAlone checks that a kubelet serving certificate of the
// kubelet serving CA verifies against the bundle the API server checks kubelets with, and not
// against the Kubernetes CAs that kubeconfigs and pods trust, even for the API server's names.
func TestKubeletServingTrustedByTheAPIServerAlone(t *testing.T) {
	k := secrets(t)
	files, err := ControlPlane(controlPlaneSecrets(t, k, pkitest.NodeCA(t, now)), testCluster(), testNode, now)
	if err != nil {
		t.Fatal(err)
	}
	serving, err := pki.IssueLeaf(k.KubeletServingCA, pki.Leaf{CommonName: NodeUserPrefix + "w1", Organization: []string{NodesGroup},
		DNSNames: []string{"w1", "kubernetes.default.svc"}, Server: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := serving.Parse()
	if err != nil {
		t.Fatal(err)
	}
	pool := func(file string) *x509.CertPool {
		p := x509.NewCertPool()
		if !p.AppendCertsFromPEM(files[file]) {
			t.Fatalf("%s holds no certificate", file)
		}
		return p
	}
	verify := func(file, name string) error {
		_, err := cert.Verify(x509.VerifyOptions{Roots: pool(file), DNSName: name, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
		return err
	}
	if err := verify(FileKubeletServingCA, "w1"); err != nil {
		t.Errorf("the API server's kubelet CA refuses the kubelet's serving certificate: %v", err)
	}
	for _, name := range []string{"w1", "kubernetes.default.svc"} {
		if err := verify(FileCA, name); err == nil {
			t.Errorf("the Kubernetes CAs accept a kubelet's serving certificate for %s", name)
		}
	}
}
